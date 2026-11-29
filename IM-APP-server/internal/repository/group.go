package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im-app-server/internal/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	groupPublicIDPrefix    = "qun_"
	groupPublicIDSuffixLen = 14
	// 新建群写入 groups.max_members 的默认值，也是没发布系统限制时的平台上限。
	defaultGroupMemberCap = 2000
)

type GroupRepo struct {
	DB                   *pgxpool.Pool
	LegacyChatEnabled    bool
	GroupMemberHardLimit int
	// 非 0 时覆盖管理后台发布的群成员上限，见 config.Config 上同名字段的说明
	GroupMemberMax         int
	DefaultGroupMaxMembers int
}

type publishedGroupLimits struct {
	MaxGroupMembers        int `json:"maxGroupMembers"`
	DefaultGroupMaxMembers int `json:"defaultGroupMaxMembers"`
}

func (r *GroupRepo) hardGroupLimit() int {
	if r.GroupMemberHardLimit < 3 {
		return 4000
	}
	return r.GroupMemberHardLimit
}

func (r *GroupRepo) publishedGroupLimits(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) publishedGroupLimits {
	limits := publishedGroupLimits{MaxGroupMembers: defaultGroupMemberCap, DefaultGroupMaxMembers: defaultGroupMemberCap}
	var raw string
	err := q.QueryRow(ctx, `SELECT data_json FROM app_config_versions
		WHERE status='published' ORDER BY version DESC, id DESC LIMIT 1`).Scan(&raw)
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &limits)
	}
	// 环境变量覆盖：管理后台没部署时用它把上限钉住。设了就以它为准，
	// 后面的 clamp 仍然生效（不能超过技术硬上限）。
	if r.GroupMemberMax > 0 {
		limits.MaxGroupMembers = r.GroupMemberMax
	}
	if r.DefaultGroupMaxMembers > 0 {
		limits.DefaultGroupMaxMembers = r.DefaultGroupMaxMembers
	}
	hard := r.hardGroupLimit()
	if limits.MaxGroupMembers < 3 || limits.MaxGroupMembers > hard {
		limits.MaxGroupMembers = hard
	}
	if limits.DefaultGroupMaxMembers < 3 {
		limits.DefaultGroupMaxMembers = defaultGroupMemberCap
		if limits.DefaultGroupMaxMembers > limits.MaxGroupMembers {
			limits.DefaultGroupMaxMembers = limits.MaxGroupMembers
		}
	}
	if limits.DefaultGroupMaxMembers > limits.MaxGroupMembers {
		limits.DefaultGroupMaxMembers = limits.MaxGroupMembers
	}
	return limits
}

func (r *GroupRepo) effectiveGroupLimit(ctx context.Context, tx pgx.Tx, configured int) int {
	limits := r.publishedGroupLimits(ctx, tx)
	effective := configured
	if effective < 3 {
		effective = limits.DefaultGroupMaxMembers
	}
	if effective > limits.MaxGroupMembers {
		effective = limits.MaxGroupMembers
	}
	if effective > r.hardGroupLimit() {
		effective = r.hardGroupLimit()
	}
	return effective
}

func (r *GroupRepo) UpdateMemberLimitByAdmin(ctx context.Context, groupID, adminID string, newLimit int, reason string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var oldLimit, memberCount int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max_members,2000),
		(SELECT COUNT(*) FROM group_members WHERE group_id=g.id)
		FROM groups g WHERE id=$1::uuid FOR UPDATE`, groupID).Scan(&oldLimit, &memberCount); err != nil {
		return err
	}
	limits := r.publishedGroupLimits(ctx, tx)
	if newLimit < 3 || newLimit > limits.MaxGroupMembers || newLimit > r.hardGroupLimit() {
		return ErrInvalidGroupOperation
	}
	if _, err := tx.Exec(ctx, `UPDATE groups SET max_members=$2 WHERE id=$1::uuid`, groupID, newLimit); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO group_member_limit_logs(
		group_id,old_limit,new_limit,member_count_snapshot,platform_limit_snapshot,operator_type,operator_id,reason)
		VALUES($1::uuid,$2,$3,$4,$5,'admin',$6::uuid,$7)`,
		groupID, oldLimit, newLimit, memberCount, limits.MaxGroupMembers, adminID, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// InternalIDByPublicID resolves the short numeric ID used by clients to the
// UUID used by database relations and the existing OpenIM mapping.
func (r *GroupRepo) InternalIDByPublicID(ctx context.Context, publicID string) (string, error) {
	internalID, _, err := r.LookupGroupIDs(ctx, publicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrGroupNotFound
	}
	return internalID, err
}

// LookupGroupIDs 接受群号（qun_xxx / 遗留数字）、内部 UUID 或 OpenIM 无连字符群 ID。
func (r *GroupRepo) LookupGroupIDs(ctx context.Context, id string) (internalID, publicID string, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", "", pgx.ErrNoRows
	}
	err = r.DB.QueryRow(ctx, `
		SELECT id::text, public_id FROM groups WHERE lower(public_id)=lower($1)`, id,
	).Scan(&internalID, &publicID)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return internalID, publicID, err
	}
	normalized := strings.ToLower(strings.ReplaceAll(id, "-", ""))
	if len(normalized) != 32 {
		return "", "", pgx.ErrNoRows
	}
	err = r.DB.QueryRow(ctx, `
		SELECT id::text, public_id FROM groups WHERE replace(id::text,'-','')=$1`, normalized,
	).Scan(&internalID, &publicID)
	return internalID, publicID, err
}

func randomGroupPublicID() (string, error) {
	out := make([]byte, groupPublicIDSuffixLen)
	for i := 0; i < groupPublicIDSuffixLen; i++ {
		c, err := randomChar(publicIDAlphanums)
		if err != nil {
			return "", err
		}
		out[i] = c
	}
	return groupPublicIDPrefix + string(out), nil
}

// NextGroupPublicID 分配未被占用的 qun_ + 14 位随机群号。
func (r *GroupRepo) NextGroupPublicID(ctx context.Context) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		id, err := randomGroupPublicID()
		if err != nil {
			return "", err
		}
		var taken bool
		if err := r.DB.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM groups WHERE lower(public_id)=lower($1))`, id).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return id, nil
		}
	}
	return "", errors.New("failed to allocate a unique group public id")
}

func (r *GroupRepo) GroupPublicIDTaken(ctx context.Context, publicID, excludeInternalID string) (bool, error) {
	var taken bool
	err := r.DB.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM groups
			WHERE lower(public_id)=lower($1) AND ($2='' OR id<>$2::uuid)
		)`, publicID, excludeInternalID).Scan(&taken)
	return taken, err
}

func (r *GroupRepo) GroupPublicIDChangeUsed(ctx context.Context, internalID string) (bool, error) {
	var used bool
	err := r.DB.QueryRow(ctx, `
		SELECT COALESCE(public_id_changed_at IS NOT NULL, false)
		FROM groups WHERE id=$1::uuid`, internalID).Scan(&used)
	return used, err
}

// UpdateGroupPublicID 群主改群号并标记已改过；并发二次提交 RowsAffected=0。
func (r *GroupRepo) UpdateGroupPublicID(ctx context.Context, internalID, publicID string) error {
	tag, err := r.DB.Exec(ctx, `
		UPDATE groups SET public_id=$2, public_id_changed_at=NOW()
		WHERE id=$1::uuid AND public_id_changed_at IS NULL`, internalID, publicID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrPublicIDTaken
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPublicIDChangeUsed
	}
	return nil
}

// PublicIDByInternalID is the inverse of InternalIDByPublicID: given the
// database group UUID (which also doubles as the OpenIM group ID source),
// return the public ID clients use in URLs.
func (r *GroupRepo) PublicIDByInternalID(ctx context.Context, internalID string) (string, error) {
	var publicID string
	err := r.DB.QueryRow(ctx, `
		SELECT public_id FROM groups WHERE id=$1::uuid`, internalID,
	).Scan(&publicID)
	if err != nil {
		return "", ErrIMTargetNotFound
	}
	return publicID, nil
}

func (r *GroupRepo) Create(ctx context.Context, ownerID, name string, memberIDs []string) (models.GroupInfo, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.GroupInfo{}, err
	}
	defer tx.Rollback(ctx)
	limits := r.publishedGroupLimits(ctx, tx)
	uniqueCount := 1
	seenForLimit := map[string]bool{ownerID: true}
	for _, id := range memberIDs {
		if !seenForLimit[id] {
			seenForLimit[id] = true
			uniqueCount++
		}
	}
	if uniqueCount > limits.DefaultGroupMaxMembers {
		return models.GroupInfo{}, ErrGroupFull
	}
	var validMembers int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM users
		WHERE id::text = ANY($1::text[]) AND COALESCE(status,'active')='active'
		  AND EXISTS(SELECT 1 FROM friendships f WHERE f.user_id=$2::uuid AND f.friend_id=users.id)`, memberIDs, ownerID).Scan(&validMembers); err != nil {
		return models.GroupInfo{}, err
	}
	if validMembers != len(memberIDs) {
		return models.GroupInfo{}, ErrInvalidGroupOperation
	}
	defaults, err := LoadPrivacyDefaults(ctx, tx)
	if err != nil {
		return models.GroupInfo{}, err
	}
	directIDs := make([]string, 0, len(memberIDs))
	verifyIDs := make([]string, 0, len(memberIDs))
	for _, memberID := range memberIDs {
		needApproval, err := groupInviteRequiresApproval(ctx, tx, memberID, defaults.RequireGroupApproval)
		if err != nil {
			return models.GroupInfo{}, err
		}
		if needApproval {
			verifyIDs = append(verifyIDs, memberID)
		} else {
			directIDs = append(directIDs, memberID)
		}
	}

	var convID string
	if r.LegacyChatEnabled {
		err = tx.QueryRow(ctx, `
			INSERT INTO conversations(type, title, avatar)
			VALUES('group', $1, '')
			RETURNING id::text`, name).Scan(&convID)
		if err != nil {
			return models.GroupInfo{}, err
		}
	}

	publicID, err := r.NextGroupPublicID(ctx)
	if err != nil {
		return models.GroupInfo{}, err
	}
	var groupID string
	err = tx.QueryRow(ctx, `
		INSERT INTO groups(name, avatar, owner_id, conversation_id, allow_member_add_friend, max_members, public_id)
		VALUES($1, '', $2::uuid, NULLIF($3,'')::uuid, false, $4, $5)
		RETURNING id::text`, name, ownerID, convID, limits.DefaultGroupMaxMembers, publicID).Scan(&groupID)
	if err != nil {
		return models.GroupInfo{}, err
	}

	// 待确认用户不能写入成员表，也不能同步成 OpenIM 群成员。
	allMembers := append([]string{ownerID}, directIDs...)
	seen := map[string]bool{}
	for _, uid := range allMembers {
		if seen[uid] {
			continue
		}
		seen[uid] = true
		role := "member"
		if uid == ownerID {
			role = "owner"
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO group_members(group_id, user_id, role) VALUES($1::uuid, $2::uuid, $3)
			ON CONFLICT DO NOTHING`, groupID, uid, role)
		if err != nil {
			return models.GroupInfo{}, err
		}
		if r.LegacyChatEnabled {
			_, err = tx.Exec(ctx, `
				INSERT INTO conversation_members(conversation_id, user_id, unread_count)
				VALUES($1::uuid, $2::uuid, 0)
				ON CONFLICT DO NOTHING`, convID, uid)
			if err != nil {
				return models.GroupInfo{}, err
			}
		}
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupCreated, map[string]any{
		"memberIds": allMembers,
	}); err != nil {
		return models.GroupInfo{}, err
	}
	for _, inviteeID := range verifyIDs {
		if _, err := enqueueGroupInvitation(ctx, tx, groupID, ownerID, inviteeID); err != nil {
			return models.GroupInfo{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return models.GroupInfo{}, err
	}
	return r.GetByID(ctx, groupID, ownerID)
}

// GetDissolvedInfo 已解散群的轻量资料（不校验请求者成员身份，仅用于通讯录只读展示）
func (r *GroupRepo) GetDissolvedInfo(ctx context.Context, groupID string) (models.DissolvedGroupInfo, error) {
	var g models.DissolvedGroupInfo
	err := r.DB.QueryRow(ctx, `
		SELECT public_id, name, COALESCE(avatar,''), status
		FROM groups WHERE id=$1::uuid AND status='dismissed'`, groupID).Scan(
		&g.ID, &g.Name, &g.Avatar, &g.Status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return models.DissolvedGroupInfo{}, ErrGroupNotFound
		}
		return models.DissolvedGroupInfo{}, err
	}
	return g, nil
}

func (r *GroupRepo) GetByID(ctx context.Context, groupID, uid string) (models.GroupInfo, error) {
	var g models.GroupInfo
	var allow bool
	err := r.DB.QueryRow(ctx, `
		SELECT g.public_id, g.name, COALESCE(g.avatar,''), g.owner_id::text, COALESCE(owner.nickname,''),
			(SELECT COUNT(*) FROM group_members gm WHERE gm.group_id=g.id),
			COALESCE(g.max_members,2000),
			COALESCE(g.announcement,''), COALESCE(g.announcement_images, '{}'),
			COALESCE(g.allow_member_add_friend, true),
			COALESCE(g.conversation_id::text,''),
			gm.role, COALESCE(gm.nickname,''), COALESCE(g.join_mode,'open'), COALESCE(g.all_muted, false),
			CASE WHEN gm.muted_until > NOW() THEN gm.muted_until ELSE NULL END,
		COALESCE((SELECT remark FROM group_remarks gr WHERE gr.user_id=$2::uuid AND gr.group_id=g.id),''),
		COALESCE(g.public_id_changed_at IS NOT NULL, false)
		FROM groups g
		JOIN group_members gm ON gm.group_id=g.id AND gm.user_id=$2::uuid
		LEFT JOIN users owner ON owner.id=g.owner_id
		WHERE g.id=$1::uuid AND COALESCE(g.status,'active')='active'`, groupID, uid).Scan(
		&g.ID, &g.Name, &g.Avatar, &g.OwnerID, &g.OwnerName, &g.MemberCount, &g.MaxMembers,
		&g.Announcement, &g.AnnouncementImages, &allow, &g.ConversationID, &g.MyRole, &g.MyNickname,
		&g.JoinMode, &g.AllMuted, &g.MutedUntil, &g.Remark, &g.PublicIDChangeUsed)
	g.AllowMemberAddFriend = allow
	if g.AnnouncementImages == nil {
		g.AnnouncementImages = []string{}
	}
	if err == nil {
		isMuted := g.MutedUntil != nil
		canChat := true
		switch {
		case isMuted:
			canChat = false
			g.DenyReason = "member_muted"
		case g.AllMuted && g.MyRole != "owner" && g.MyRole != "admin":
			canChat = false
			g.DenyReason = "group_muted"
		}
		g.IsMuted = &isMuted
		g.CanChat = &canChat
		canManage := g.MyRole == "owner" || g.MyRole == "admin"
		g.Permissions = &models.GroupPermissions{
			CanEditProfile: canManage, CanEditAnnouncement: canManage,
			CanViewQRCode: true, CanManageMembers: canManage,
			CanEditMyNickname: true, CanReport: true,
		}
	}
	return g, err
}

// memberRoleRank 与 ListMembers ORDER BY 一致：owner < admin < member。
func memberRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return 0
	case "admin":
		return 1
	default:
		return 2
	}
}

// parseMemberListCursor 支持 "rank:userId"；旧客户端只传 userId 时按 member 档兜底。
func parseMemberListCursor(cursor string) (rank int, userID string, ok bool) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 0, "", false
	}
	if i := strings.IndexByte(cursor, ':'); i >= 0 {
		r, err := strconv.Atoi(cursor[:i])
		id := strings.TrimSpace(cursor[i+1:])
		if err != nil || id == "" || r < 0 || r > 2 {
			return 0, "", false
		}
		return r, id, true
	}
	return 2, cursor, true
}

func (r *GroupRepo) ListMembers(ctx context.Context, groupID, uid, cursor string, limit int) (models.GroupMemberPage, error) {
	page := models.GroupMemberPage{Items: make([]models.GroupMember, 0)}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var exists bool
	_ = r.DB.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM group_members gm JOIN groups g ON g.id=gm.group_id
			WHERE gm.group_id=$1 AND gm.user_id=$2 AND g.status='active')`,
		groupID, uid).Scan(&exists)
	if !exists {
		return page, ErrForbidden
	}
	const roleOrder = `CASE gm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END`
	query := `
		SELECT u.id::text, COALESCE(u.nickname,''), COALESCE(gm.nickname,''),
			CASE WHEN COALESCE(gm.nickname,'')='' THEN COALESCE(u.nickname,'') ELSE gm.nickname END,
			COALESCE(u.avatar,''), gm.role,
			CASE WHEN gm.muted_until > NOW() THEN gm.muted_until ELSE NULL END,
			gm.joined_at
		FROM group_members gm
		JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id=$1::uuid AND COALESCE(u.status,'active')='active'`
	args := []interface{}{groupID}
	argIdx := 2
	// 排序是 (roleRank, id)，游标必须同序，否则翻页会反复捞出群主/管理员
	if rank, userID, ok := parseMemberListCursor(cursor); ok {
		query += fmt.Sprintf(
			` AND ((%s) > $%d OR ((%s) = $%d AND u.id::text > $%d))`,
			roleOrder, argIdx, roleOrder, argIdx, argIdx+1,
		)
		args = append(args, rank, userID)
		argIdx += 2
	}
	query += fmt.Sprintf(` ORDER BY %s, u.id::text ASC LIMIT $%d`, roleOrder, argIdx)
	args = append(args, limit+1)
	rows, err := r.DB.Query(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	items := make([]models.GroupMember, 0, limit+1)
	for rows.Next() {
		var m models.GroupMember
		var joinedAt time.Time
		if err := rows.Scan(&m.ID, &m.Nickname, &m.GroupNickname, &m.DisplayName, &m.Avatar, &m.Role, &m.MutedUntil, &joinedAt); err != nil {
			return page, err
		}
		m.IsMuted = m.MutedUntil != nil
		if !joinedAt.IsZero() {
			m.JoinedAt = joinedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(items) > limit {
		page.HasMore = true
		page.Items = items[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor = fmt.Sprintf("%d:%s", memberRoleRank(last.Role), last.ID)
	} else {
		page.Items = items
	}
	// GetMemberRemarks(uid, groupID)：参数顺序不可颠倒，否则查不到成员备注
	if rm, rerr := r.GetMemberRemarks(ctx, uid, groupID); rerr == nil {
		for i := range page.Items {
			if r2, ok := rm[page.Items[i].ID]; ok {
				page.Items[i].MemberRemark = r2
			}
		}
	}
	return page, nil
}

func (r *GroupRepo) Join(ctx context.Context, groupID, uid string) (models.GroupInfo, error) {
	return r.addMember(ctx, groupID, uid, true, "join")
}

func (r *GroupRepo) addMember(ctx context.Context, groupID, uid string, enforceJoinMode bool, reason string) (models.GroupInfo, error) {
	return r.addMemberWithOperator(ctx, groupID, uid, "", enforceJoinMode, reason)
}

// addMemberWithOperator 写入业务群成员并入队 OpenIM 同步。
// operatorID 非空且 reason=invite 时，同步侧以该操作者邀请入群（绕过本人 JoinGroup 审核）。
func (r *GroupRepo) addMemberWithOperator(
	ctx context.Context, groupID, uid, operatorID string, enforceJoinMode bool, reason string,
) (models.GroupInfo, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.GroupInfo{}, err
	}
	defer tx.Rollback(ctx)
	if err := r.addMemberTx(ctx, tx, groupID, uid, operatorID, enforceJoinMode, reason); err != nil {
		return models.GroupInfo{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.GroupInfo{}, err
	}
	return r.GetByID(ctx, groupID, uid)
}

// addMemberTx performs the membership write inside an existing transaction.
// Callers that also mutate related state must use this helper so both changes commit atomically.
func (r *GroupRepo) addMemberTx(
	ctx context.Context, tx pgx.Tx, groupID, uid, operatorID string, enforceJoinMode bool, reason string,
) error {
	var convID, joinMode, ownerID string
	var configuredMax int
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(conversation_id::text,''), join_mode, COALESCE(max_members,2000), owner_id::text
		FROM groups WHERE id=$1 AND status='active' FOR UPDATE`, groupID).Scan(&convID, &joinMode, &configuredMax, &ownerID)
	if err != nil {
		return err
	}
	var alreadyMember bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1 AND user_id=$2)`, groupID, uid).Scan(&alreadyMember); err != nil {
		return err
	}
	if alreadyMember {
		if reason == "" {
			reason = "join"
		}
		payload := map[string]string{"userId": uid, "reason": reason}
		if reason == "invite" {
			op := strings.TrimSpace(operatorID)
			if op == "" {
				op = ownerID
			}
			if op != "" {
				payload["operatorId"] = op
			}
		}
		return EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberJoined, payload)
	}
	if enforceJoinMode && joinMode == "approval" {
		return ErrApprovalRequired
	}
	// 单群配置、已发布平台配置、环境技术硬上限取最小值。
	var curCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM group_members WHERE group_id=$1`, groupID).Scan(&curCount); err != nil {
		return err
	}
	if curCount >= r.effectiveGroupLimit(ctx, tx, configuredMax) {
		return ErrGroupFull
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO group_members(group_id, user_id, role) VALUES($1,$2,'member')
		ON CONFLICT DO NOTHING`, groupID, uid)
	if err != nil {
		return err
	}
	if r.LegacyChatEnabled && convID != "" {
		_, err = tx.Exec(ctx, `
			INSERT INTO conversation_members(conversation_id, user_id, unread_count)
			VALUES($1::uuid, $2::uuid, 0) ON CONFLICT DO NOTHING`, convID, uid)
		if err != nil {
			return err
		}
	}
	if reason == "" {
		reason = "join"
	}
	payload := map[string]string{
		"userId": uid,
		"reason": reason,
	}
	if reason == "invite" {
		op := strings.TrimSpace(operatorID)
		if op == "" {
			op = ownerID
		}
		if op != "" {
			payload["operatorId"] = op
		}
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberJoined, payload); err != nil {
		return err
	}
	return nil
}

// enqueueOwnerInviteMember 业务库已有成员时补齐 OpenIM 成员关系（扫码 enter / 自愈）。
func (r *GroupRepo) enqueueOwnerInviteMember(ctx context.Context, groupID, uid string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var ownerID string
	if err := tx.QueryRow(ctx, `
		SELECT owner_id::text FROM groups WHERE id=$1::uuid AND status='active'`, groupID).Scan(&ownerID); err != nil {
		return err
	}
	var isMember bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)`,
		groupID, uid).Scan(&isMember); err != nil {
		return err
	}
	if !isMember {
		return ErrForbidden
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberJoined, map[string]string{
		"userId":     uid,
		"reason":     "invite",
		"operatorId": ownerID,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *GroupRepo) UpdateSettings(
	ctx context.Context,
	groupID, uid string,
	name, avatarURL, announcement *string,
	announcementImages *[]string,
	allow *bool, joinMode *string, allMuted *bool,
) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var role, currentName, currentAvatar, currentAnnouncement, currentJoinMode string
	var currentAllow, currentAllMuted bool
	var currentImages []string
	err = tx.QueryRow(ctx, `
		SELECT gm.role, g.name, g.avatar, g.announcement, COALESCE(g.announcement_images, '{}'),
		       g.allow_member_add_friend, g.join_mode, g.all_muted
		FROM group_members gm JOIN groups g ON g.id=gm.group_id
		WHERE gm.group_id=$1 AND gm.user_id=$2 AND g.status='active'
		FOR UPDATE OF g`, groupID, uid).Scan(
		&role, &currentName, &currentAvatar, &currentAnnouncement, &currentImages,
		&currentAllow, &currentJoinMode, &currentAllMuted,
	)
	if err != nil || (role != "owner" && role != "admin") {
		return ErrForbidden
	}
	// Suppress no-op writes before creating outbox work. Besides reducing load,
	// this is required for correctness because OpenIM treats a present field as
	// a change and emits a notification without comparing the old value.
	if name != nil && *name == currentName {
		name = nil
	}
	if avatarURL != nil && *avatarURL == currentAvatar {
		avatarURL = nil
	}
	if announcement != nil && *announcement == currentAnnouncement {
		if announcementImages != nil && sameStringSlice(*announcementImages, currentImages) {
			announcement = nil
			announcementImages = nil
		}
	}
	if allow != nil && *allow == currentAllow {
		allow = nil
	}
	if joinMode != nil && *joinMode == currentJoinMode {
		joinMode = nil
	}
	if allMuted != nil && *allMuted == currentAllMuted {
		allMuted = nil
	}
	if name == nil && avatarURL == nil && announcement == nil && announcementImages == nil && allow == nil && joinMode == nil && allMuted == nil {
		return tx.Commit(ctx)
	}
	var imagesArg any
	if announcementImages != nil {
		imgs := *announcementImages
		if imgs == nil {
			imgs = []string{}
		}
		imagesArg = imgs
	}
	_, err = tx.Exec(ctx, `
		UPDATE groups SET
			name = COALESCE($2, name),
			avatar = COALESCE($3, avatar),
			announcement = COALESCE($4, announcement),
			announcement_images = COALESCE($5, announcement_images),
			allow_member_add_friend = COALESCE($6, allow_member_add_friend),
			join_mode = COALESCE($7, join_mode),
			all_muted = COALESCE($8, all_muted),
			updated_at = NOW()
		WHERE id=$1`, groupID, name, avatarURL, announcement, imagesArg, allow, joinMode, allMuted)
	if err != nil {
		return err
	}
	// 公告变更写入历史，每个群只保留最近 10 条
	if announcement != nil || announcementImages != nil {
		content := currentAnnouncement
		if announcement != nil {
			content = *announcement
		}
		images := currentImages
		if announcementImages != nil {
			images = *announcementImages
		}
		if images == nil {
			images = []string{}
		}
		// 已有完全相同的一条就不再插，避免连点或原样发布把同一条公告复制进列表
		var dupID string
		_ = tx.QueryRow(ctx, `
			SELECT id::text FROM group_announcement_history
			WHERE group_id=$1::uuid AND content=$2 AND images=$3
			LIMIT 1`, groupID, content, images).Scan(&dupID)
		if dupID == "" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO group_announcement_history(group_id, content, images, publisher_id)
				VALUES($1::uuid, $2, $3, $4::uuid)`, groupID, content, images, uid); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				DELETE FROM group_announcement_history
				WHERE group_id=$1::uuid AND id NOT IN (
					SELECT id FROM group_announcement_history
					WHERE group_id=$1::uuid
					ORDER BY created_at DESC
					LIMIT 10
				)`, groupID); err != nil {
				return err
			}
		}
	}
	if r.LegacyChatEnabled && (name != nil || avatarURL != nil) {
		if _, err := tx.Exec(ctx, `
			UPDATE conversations c SET title=COALESCE($2,c.title), avatar=COALESCE($3,c.avatar)
			FROM groups g WHERE g.id=$1 AND c.id=g.conversation_id`, groupID, name, avatarURL); err != nil {
			return err
		}
	}
	if name != nil || avatarURL != nil || announcement != nil || allow != nil {
		if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupUpdated, IMGroupUpdatePayload{
			Name:                 name,
			Avatar:               avatarURL,
			Announcement:         announcement,
			AllowMemberAddFriend: allow,
		}); err != nil {
			return err
		}
	}
	// 全员禁言在 OpenIM 侧是独立能力，改这个字段单独同步，避免和资料更新叠出多条通知
	if allMuted != nil {
		if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMute, map[string]any{
			"muted": *allMuted,
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

/** 当前群公告图片（用于校验 keep URLs） */
func (r *GroupRepo) AnnouncementImagesOf(ctx context.Context, groupID string) ([]string, error) {
	var images []string
	err := r.DB.QueryRow(ctx, `
		SELECT COALESCE(announcement_images, '{}') FROM groups WHERE id=$1::uuid`, groupID).Scan(&images)
	if err != nil {
		return nil, err
	}
	if images == nil {
		return []string{}, nil
	}
	return images, nil
}

func (r *GroupRepo) Leave(ctx context.Context, groupID, uid string) error {
	return r.removeMembership(ctx, groupID, uid, "quit", uid, false)
}

// removeMembership 移出成员。purgeMessages 为 true 时（「移除该成员并删除消息」）
// 在同一个事务里记一条 group_message_purges，让所有客户端把该成员的历史消息隐藏掉 ——
// 只靠前端本地删的话，只有执行操作的管理员看不到，别的成员照旧能看见。
func (r *GroupRepo) removeMembership(ctx context.Context, groupID, memberID, reason, operatorID string, purgeMessages bool) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var convID string
	var role string
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(g.conversation_id::text,''), gm.role
		FROM groups g JOIN group_members gm ON gm.group_id=g.id
		WHERE g.id=$1 AND gm.user_id=$2`, groupID, memberID).Scan(&convID, &role)
	if err != nil {
		return err
	}
	if role == "owner" {
		return ErrForbidden
	}
	_, err = tx.Exec(ctx, `DELETE FROM group_members WHERE group_id=$1 AND user_id=$2`, groupID, memberID)
	if err != nil {
		return err
	}
	if r.LegacyChatEnabled && convID != "" {
		if _, err := tx.Exec(ctx, `DELETE FROM conversation_members WHERE conversation_id=$1 AND user_id=$2`, convID, memberID); err != nil {
			return err
		}
	}
	if purgeMessages {
		// 重复清理时把水位往后推：该成员被重新拉进群、又发了消息、再被「移除并删除」，
		// 第二次要把重新入群后那段也盖住。DO NOTHING 会漏掉后一段。
		if _, err := tx.Exec(ctx, `
			INSERT INTO group_message_purges (group_id, user_id) VALUES ($1::uuid, $2::uuid)
			ON CONFLICT (group_id, user_id) DO UPDATE SET purged_at = NOW()`, groupID, memberID); err != nil {
			return err
		}
	}
	if reason == "" {
		reason = "quit"
	}
	payload := map[string]string{"userId": memberID, "reason": reason}
	if operatorID != "" {
		payload["operatorId"] = operatorID
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberLeft, payload); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *GroupRepo) GetSyncState(ctx context.Context, groupID string) (models.IMGroupSyncState, error) {
	var state models.IMGroupSyncState
	err := r.DB.QueryRow(ctx, `
		SELECT id::text, name, COALESCE(avatar,''), owner_id::text, COALESCE(announcement,''),
			COALESCE(allow_member_add_friend, true), COALESCE(status,'active'), COALESCE(all_muted, false)
		FROM groups WHERE id=$1::uuid`, groupID).Scan(
		&state.ID, &state.Name, &state.Avatar, &state.OwnerID, &state.Announcement,
		&state.AllowMemberAddFriend, &state.Status, &state.AllMuted)
	if err != nil {
		return state, err
	}
	rows, err := r.DB.Query(ctx, `
		SELECT u.id::text, COALESCE(u.nickname,''), COALESCE(gm.nickname,''), COALESCE(u.avatar,''),
			COALESCE(u.status,'active'), gm.role, gm.muted_until
		FROM group_members gm JOIN users u ON u.id=gm.user_id
		WHERE gm.group_id=$1::uuid
		ORDER BY CASE gm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END`, groupID)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var member models.IMGroupSyncMember
		if err := rows.Scan(&member.ID, &member.Nickname, &member.GroupNickname, &member.Avatar, &member.Status, &member.Role, &member.MutedUntil); err != nil {
			return state, err
		}
		state.Members = append(state.Members, member)
	}
	return state, rows.Err()
}

func (r *GroupRepo) UpdateMemberRole(ctx context.Context, groupID, operatorID, memberID, role string) error {
	if role != "admin" && role != "member" {
		return ErrInvalidGroupOperation
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var operatorRole, currentRole string
	err = tx.QueryRow(ctx, `
		SELECT operator.role, target.role
		FROM groups g
		JOIN group_members operator ON operator.group_id=g.id AND operator.user_id=$2::uuid
		JOIN group_members target ON target.group_id=g.id AND target.user_id=$3::uuid
		WHERE g.id=$1::uuid AND g.status='active'`, groupID, operatorID, memberID).Scan(&operatorRole, &currentRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	if operatorRole != "owner" || currentRole == "owner" || operatorID == memberID {
		return ErrForbidden
	}
	if currentRole == role {
		return tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `UPDATE group_members SET role=$3 WHERE group_id=$1 AND user_id=$2`, groupID, memberID, role); err != nil {
		return err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberRole, map[string]any{
		"userId": memberID, "role": role,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *GroupRepo) UpdateMemberMute(ctx context.Context, groupID, operatorID, memberID string, mutedSeconds int64) (*time.Time, error) {
	if mutedSeconds < 0 || mutedSeconds > 30*24*60*60 {
		return nil, ErrInvalidGroupOperation
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var operatorRole, targetRole string
	var currentMutedUntil *time.Time
	err = tx.QueryRow(ctx, `
		SELECT operator.role, target.role, target.muted_until
		FROM groups g
		JOIN group_members operator ON operator.group_id=g.id AND operator.user_id=$2::uuid
		JOIN group_members target ON target.group_id=g.id AND target.user_id=$3::uuid
		WHERE g.id=$1::uuid AND g.status='active'
		FOR UPDATE OF target`, groupID, operatorID, memberID).Scan(&operatorRole, &targetRole, &currentMutedUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	if operatorID == memberID || operatorRole == "member" || targetRole == "owner" ||
		(operatorRole == "admin" && targetRole != "member") {
		return nil, ErrForbidden
	}
	if mutedSeconds == 0 && (currentMutedUntil == nil || !currentMutedUntil.After(time.Now())) {
		if currentMutedUntil != nil {
			if _, err := tx.Exec(ctx, `UPDATE group_members SET muted_until=NULL WHERE group_id=$1 AND user_id=$2`, groupID, memberID); err != nil {
				return nil, err
			}
		}
		return nil, tx.Commit(ctx)
	}
	var mutedUntil *time.Time
	if err := tx.QueryRow(ctx, `
		UPDATE group_members SET muted_until=
			CASE WHEN $3::bigint=0 THEN NULL ELSE NOW() + ($3 * INTERVAL '1 second') END
		WHERE group_id=$1 AND user_id=$2
		RETURNING muted_until`, groupID, memberID, mutedSeconds).Scan(&mutedUntil); err != nil {
		return nil, err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberMute, map[string]any{
		"userId": memberID, "mutedSeconds": mutedSeconds,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return mutedUntil, nil
}

func (r *GroupRepo) MessageRecallRoles(ctx context.Context, groupID, operatorID, senderID string) (operatorRole, senderRole string, err error) {
	err = r.DB.QueryRow(ctx, `
		SELECT operator.role,
			COALESCE((SELECT target.role FROM group_members target
				WHERE target.group_id=g.id AND target.user_id=$3::uuid), 'member')
		FROM groups g
		JOIN group_members operator ON operator.group_id=g.id AND operator.user_id=$2::uuid
		JOIN users u ON u.id=operator.user_id AND COALESCE(u.status,'active')='active'
		WHERE g.id=$1::uuid AND COALESCE(g.status,'active')='active'`,
		groupID, operatorID, senderID).Scan(&operatorRole, &senderRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrForbidden
	}
	return operatorRole, senderRole, err
}

func (r *GroupRepo) UpdateGroupMute(ctx context.Context, groupID, operatorID string, muted bool) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var role string
	err = tx.QueryRow(ctx, `
		SELECT gm.role FROM groups g JOIN group_members gm ON gm.group_id=g.id
		WHERE g.id=$1 AND gm.user_id=$2 AND g.status='active'`, groupID, operatorID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != "owner" && role != "admin") {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE groups SET all_muted=$2, updated_at=NOW() WHERE id=$1`, groupID, muted); err != nil {
		return err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMute, map[string]any{"muted": muted}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateGroupMuteByAdmin 管理端全员禁言/解除：使用 UUID 直接定位，跳过群成员角色校验，同步 OpenIM
func (r *GroupRepo) UpdateGroupMuteByAdmin(ctx context.Context, groupID, adminID string, muted bool) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE groups SET all_muted=$2, updated_at=NOW()
		WHERE id=$1::uuid AND status='active'`, groupID, muted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidGroupOperation
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMute, map[string]any{"muted": muted}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateSettingsByAdmin 管理端群设置（目前仅 allow_member_add_friend）：跳过群成员角色校验，同步 OpenIM
func (r *GroupRepo) UpdateSettingsByAdmin(ctx context.Context, groupID, adminID string, allow *bool) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE groups SET allow_member_add_friend=COALESCE($2, allow_member_add_friend), updated_at=NOW()
		WHERE id=$1::uuid AND status='active'`, groupID, allow)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidGroupOperation
	}
	if allow != nil {
		if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupUpdated, IMGroupUpdatePayload{
			AllowMemberAddFriend: allow,
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// RemoveDissolvedMembership 成员从通讯录隐藏已解散群：仅把 group_members 软标记为已退群，
// 保留记录使管理后台成员数不变（admin 用 COUNT(*) 统计，见 IM-APP-admin/internal/repository/group.go）。
func (r *GroupRepo) RemoveDissolvedMembership(ctx context.Context, groupID, uid string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM groups WHERE id=$1::uuid`, groupID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGroupNotFound
		}
		return err
	}
	if status != "dismissed" {
		return ErrInvalidGroupOperation
	}
	if _, err := tx.Exec(ctx, `
		UPDATE group_members SET status='left', left_at=NOW()
		WHERE group_id=$1::uuid AND user_id=$2::uuid`, groupID, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *GroupRepo) Dismiss(ctx context.Context, groupID, operatorID string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE groups g SET status='dismissed', updated_at=NOW(),
		       dissolved_at=NOW(), dissolved_by_admin_id=$2::uuid
		FROM group_members gm
		WHERE g.id=$1 AND gm.group_id=g.id AND gm.user_id=$2
			AND gm.role='owner' AND g.status='active'`, groupID, operatorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrForbidden
	}
	// 用户端群主解散：写群状态变更审计（from 必为 active，归一化后为 normal）。
	// 与 admin 004 的 group_status_logs 同结构；管理端解散由 admin 侧 LogGroupDissolve 负责，此处不重复。
	if _, err := tx.Exec(ctx, `
		INSERT INTO group_status_logs(group_id, from_status, to_status, reason, operator_id)
		VALUES($1::uuid, 'normal', 'dismissed', '群主解散', $2::uuid)`, groupID, operatorID); err != nil {
		return err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupDismissed, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DismissByAdmin 管理端解散群（运营操作，无 owner 校验；同步 OpenIM）
func (r *GroupRepo) DismissByAdmin(ctx context.Context, groupID, adminID, reason string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE groups SET status='dismissed', updated_at=NOW(),
		       dissolved_at=NOW(), dissolved_by_admin_id=$2::uuid,
		       dissolve_reason=$3
		WHERE id=$1::uuid AND status<>'dismissed'`, groupID, adminID, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalidGroupOperation
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupDismissed, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ErrForbidden 无权访问
var ErrForbidden = errors.New("forbidden")

var ErrInvalidGroupOperation = errors.New("invalid group operation")

// ErrInvitationUsed 同一张入群邀请已经使用过。被移出后不能靠这张卡再进，需要群主重新邀请。
var ErrInvitationUsed = errors.New("invitation already used")

var ErrApprovalRequired = errors.New("group approval required")

var ErrAlreadyGroupMember = errors.New("already a group member")

var ErrJoinRequestFailed = errors.New("join request failed")

var ErrJoinRequestNotFound = errors.New("join request not found")

var ErrJoinRequestHandled = errors.New("join request already handled")

var ErrGroupFull = errors.New("group member limit reached")

var ErrGroupNotFound = errors.New("group not found")

// ErrAnnouncementLimit 群公告已满 10 条
var ErrAnnouncementLimit = errors.New("announcement limit")

func (r *GroupRepo) EnsureQRCode(ctx context.Context, groupID, uid string) (models.GroupQRCodeResult, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.GroupQRCodeResult{}, err
	}
	defer tx.Rollback(ctx)
	// 同一群并发首次打开二维码页时只生成一个有效 token。
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, groupID); err != nil {
		return models.GroupQRCodeResult{}, err
	}
	var active bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM group_members gm JOIN groups g ON g.id=gm.group_id
			WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid AND g.status='active')`,
		groupID, uid).Scan(&active)
	if err != nil {
		return models.GroupQRCodeResult{}, err
	}
	if !active {
		return models.GroupQRCodeResult{}, ErrForbidden
	}
	var token string
	var expiresAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT token, expires_at FROM group_qrcodes
		WHERE group_id=$1::uuid AND revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > NOW())
		ORDER BY created_at DESC LIMIT 1`, groupID).Scan(&token, &expiresAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return models.GroupQRCodeResult{}, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		token = uuid.NewString()
		exp := time.Now().Add(365 * 24 * time.Hour)
		expiresAt = &exp
		if _, err := tx.Exec(ctx, `
			INSERT INTO group_qrcodes(group_id, token, expires_at) VALUES($1::uuid,$2,$3)`,
			groupID, token, exp); err != nil {
			return models.GroupQRCodeResult{}, err
		}
	}
	payload, _ := json.Marshal(map[string]string{"type": "group", "token": token})
	expStr := ""
	if expiresAt != nil {
		expStr = expiresAt.UTC().Format(time.RFC3339)
	}
	if err := tx.Commit(ctx); err != nil {
		return models.GroupQRCodeResult{}, err
	}
	return models.GroupQRCodeResult{
		GroupID:   groupID,
		Payload:   string(payload),
		ExpiresAt: expStr,
	}, nil
}

func (r *GroupRepo) ResolveQRCode(ctx context.Context, uid, token string) (models.GroupQRCodeResolveResult, error) {
	var groupID, joinMode string
	err := r.DB.QueryRow(ctx, `
		SELECT q.group_id::text, g.join_mode
		FROM group_qrcodes q JOIN groups g ON g.id=q.group_id
		WHERE q.token=$1 AND q.revoked_at IS NULL
		  AND (q.expires_at IS NULL OR q.expires_at > NOW())
		  AND g.status='active'`, token).Scan(&groupID, &joinMode)
	if err != nil {
		return models.GroupQRCodeResolveResult{}, err
	}
	g, err := r.GetByIDPublic(ctx, groupID)
	if err != nil {
		return models.GroupQRCodeResolveResult{}, err
	}
	var joined bool
	_ = r.DB.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)`,
		groupID, uid).Scan(&joined)
	// 公开群扫码可直接加入；私密群（approval）只能提交申请，不能靠二维码绕过审核。
	nextAction := "join"
	if joined {
		nextAction = "enter"
	} else if joinMode == "approval" {
		nextAction = "apply"
	}
	return models.GroupQRCodeResolveResult{
		Group: g, Joined: joined, JoinMode: joinMode, NextAction: nextAction,
	}, nil
}

func (r *GroupRepo) JoinByQRCode(ctx context.Context, uid, token, remark string) (models.JoinGroupByQRCodeResult, error) {
	resolved, err := r.ResolveQRCode(ctx, uid, token)
	if err != nil {
		return models.JoinGroupByQRCodeResult{}, err
	}
	groupID, err := r.InternalIDByPublicID(ctx, resolved.Group.ID)
	if err != nil {
		return models.JoinGroupByQRCodeResult{}, err
	}
	if resolved.Joined {
		group, err := r.GetByID(ctx, groupID, uid)
		if err != nil {
			return models.JoinGroupByQRCodeResult{}, err
		}
		// 业务库已在群但 OpenIM 可能缺失（历史扫码走 JoinGroup 失败），补齐同步。
		_ = r.enqueueOwnerInviteMember(ctx, groupID, uid)
		return models.JoinGroupByQRCodeResult{Action: "enter", Group: group}, nil
	}
	if resolved.JoinMode == "approval" {
		remark = strings.TrimSpace(remark)
		if remark == "" {
			remark = "扫码申请入群"
		}
		item, err := r.CreateJoinRequest(ctx, groupID, uid, remark)
		if errors.Is(err, ErrAlreadyGroupMember) {
			group, gerr := r.GetByID(ctx, groupID, uid)
			if gerr != nil {
				return models.JoinGroupByQRCodeResult{}, gerr
			}
			return models.JoinGroupByQRCodeResult{Action: "enter", Group: group}, nil
		}
		if err != nil {
			return models.JoinGroupByQRCodeResult{}, err
		}
		return models.JoinGroupByQRCodeResult{
			Action: "pending_approval", Group: resolved.Group, RequestID: item.ID,
		}, nil
	}
	group, err := r.addMemberWithOperator(ctx, groupID, uid, "", false, "invite")
	if err != nil {
		return models.JoinGroupByQRCodeResult{}, err
	}
	return models.JoinGroupByQRCodeResult{Action: "joined", Group: group}, nil
}

func (r *GroupRepo) GetByIDPublic(ctx context.Context, groupID string) (models.GroupInfo, error) {
	var g models.GroupInfo
	var allow bool
	err := r.DB.QueryRow(ctx, `
		SELECT g.public_id, g.name, COALESCE(g.avatar,''), g.owner_id::text,
			(SELECT COUNT(*) FROM group_members gm WHERE gm.group_id=g.id),
			COALESCE(g.announcement,''), COALESCE(g.allow_member_add_friend, true),
			COALESCE(g.conversation_id::text,''),
			COALESCE(g.join_mode,'open'), COALESCE(g.all_muted, false)
		FROM groups g
		WHERE g.id=$1::uuid AND COALESCE(g.status,'active')='active'`, groupID,
	).Scan(&g.ID, &g.Name, &g.Avatar, &g.OwnerID, &g.MemberCount,
		&g.Announcement, &allow, &g.ConversationID, &g.JoinMode, &g.AllMuted)
	g.AllowMemberAddFriend = allow
	return g, err
}

func (r *GroupRepo) memberRole(ctx context.Context, groupID, uid string) (string, error) {
	var role string
	err := r.DB.QueryRow(ctx, `
		SELECT role FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid`,
		groupID, uid).Scan(&role)
	return role, err
}

// MemberRoleOf 对外暴露成员角色查询（资料脱敏等）
func (r *GroupRepo) MemberRoleOf(ctx context.Context, groupID, uid string) (string, error) {
	return r.memberRole(ctx, groupID, uid)
}

// ListAnnouncementHistory 返回群最近公告（最多 10 条，新在前）；仅群成员可读
func (r *GroupRepo) ListAnnouncementHistory(ctx context.Context, groupID, uid string) ([]models.GroupAnnouncementHistoryItem, error) {
	var exists bool
	_ = r.DB.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM group_members gm JOIN groups g ON g.id=gm.group_id
			WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid AND g.status='active')`,
		groupID, uid).Scan(&exists)
	if !exists {
		return nil, ErrForbidden
	}
	rows, err := r.DB.Query(ctx, `
		SELECT h.id::text, h.content, COALESCE(h.images, '{}'), COALESCE(h.publisher_id::text,''),
			COALESCE(u.nickname,''), h.created_at
		FROM group_announcement_history h
		LEFT JOIN users u ON u.id = h.publisher_id
		WHERE h.group_id=$1::uuid
		ORDER BY h.created_at DESC
		LIMIT 10`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]models.GroupAnnouncementHistoryItem, 0, 10)
	for rows.Next() {
		var item models.GroupAnnouncementHistoryItem
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.Content, &item.Images, &item.PublisherID, &item.PublisherName, &createdAt); err != nil {
			return nil, err
		}
		if item.Images == nil {
			item.Images = []string{}
		}
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		items = append(items, item)
	}
	return items, rows.Err()
}

const maxLiveAnnouncements = 10

func (r *GroupRepo) lockAnnouncementEditor(ctx context.Context, tx pgx.Tx, groupID, uid string) error {
	var role string
	err := tx.QueryRow(ctx, `
		SELECT gm.role
		FROM group_members gm JOIN groups g ON g.id=gm.group_id
		WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid AND g.status='active'
		FOR UPDATE OF g`, groupID, uid).Scan(&role)
	if err != nil || (role != "owner" && role != "admin") {
		return ErrForbidden
	}
	return nil
}

func announcementImagesOrEmpty(images []string) []string {
	if images == nil {
		return []string{}
	}
	return images
}

/** 把群资料上的「当前公告」对齐到最新一条；没有公告时清空。正文变了才同步 OpenIM。 */
func syncLatestAnnouncement(ctx context.Context, tx pgx.Tx, groupID string) error {
	var currentText string
	var currentImages []string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(announcement,''), COALESCE(announcement_images, '{}')
		FROM groups WHERE id=$1::uuid`, groupID).Scan(&currentText, &currentImages); err != nil {
		return err
	}
	var latestText string
	var latestImages []string
	err := tx.QueryRow(ctx, `
		SELECT content, COALESCE(images, '{}')
		FROM group_announcement_history
		WHERE group_id=$1::uuid
		ORDER BY created_at DESC
		LIMIT 1`, groupID).Scan(&latestText, &latestImages)
	if errors.Is(err, pgx.ErrNoRows) {
		latestText = ""
		latestImages = []string{}
	} else if err != nil {
		return err
	}
	latestImages = announcementImagesOrEmpty(latestImages)
	currentImages = announcementImagesOrEmpty(currentImages)
	if latestText == currentText && sameStringSlice(latestImages, currentImages) {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE groups SET announcement=$2, announcement_images=$3, updated_at=NOW()
		WHERE id=$1::uuid`, groupID, latestText, latestImages); err != nil {
		return err
	}
	if latestText == currentText {
		return nil
	}
	return EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupUpdated, IMGroupUpdatePayload{
		Announcement: &latestText,
	})
}

func announcementDuplicateExists(ctx context.Context, tx pgx.Tx, groupID, content string, images []string, exceptID string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM group_announcement_history
			WHERE group_id=$1::uuid AND content=$2 AND images=$3
			  AND ($4 = '' OR id::text <> $4)
		)`, groupID, content, announcementImagesOrEmpty(images), exceptID).Scan(&exists)
	return exists, err
}

// CreateAnnouncement 新增一条公告。已有 10 条或内容与已有条目完全相同则拒绝。
func (r *GroupRepo) CreateAnnouncement(ctx context.Context, groupID, uid, content string, images []string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := r.lockAnnouncementEditor(ctx, tx, groupID, uid); err != nil {
		return err
	}
	images = announcementImagesOrEmpty(images)
	var count int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM group_announcement_history WHERE group_id=$1::uuid`, groupID).Scan(&count); err != nil {
		return err
	}
	if count >= maxLiveAnnouncements {
		return ErrAnnouncementLimit
	}
	dup, err := announcementDuplicateExists(ctx, tx, groupID, content, images, "")
	if err != nil {
		return err
	}
	if dup {
		return ErrInvalidGroupOperation
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO group_announcement_history(group_id, content, images, publisher_id)
		VALUES($1::uuid, $2, $3, $4::uuid)`, groupID, content, images, uid); err != nil {
		return err
	}
	if err := syncLatestAnnouncement(ctx, tx, groupID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateAnnouncement 改某一条公告本身，不另插一条。
func (r *GroupRepo) UpdateAnnouncement(ctx context.Context, groupID, uid, announcementID, content string, images []string) error {
	if _, err := uuid.Parse(announcementID); err != nil {
		return ErrInvalidGroupOperation
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := r.lockAnnouncementEditor(ctx, tx, groupID, uid); err != nil {
		return err
	}
	images = announcementImagesOrEmpty(images)
	dup, err := announcementDuplicateExists(ctx, tx, groupID, content, images, announcementID)
	if err != nil {
		return err
	}
	if dup {
		return ErrInvalidGroupOperation
	}
	tag, err := tx.Exec(ctx, `
		UPDATE group_announcement_history
		SET content=$3, images=$4
		WHERE group_id=$1::uuid AND id=$2::uuid`, groupID, announcementID, content, images)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrGroupNotFound
	}
	if err := syncLatestAnnouncement(ctx, tx, groupID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DeleteAnnouncement 删除一条公告，聊天顶栏改显示剩下的最新一条。
func (r *GroupRepo) DeleteAnnouncement(ctx context.Context, groupID, uid, announcementID string) error {
	if _, err := uuid.Parse(announcementID); err != nil {
		return ErrInvalidGroupOperation
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := r.lockAnnouncementEditor(ctx, tx, groupID, uid); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM group_announcement_history
		WHERE group_id=$1::uuid AND id=$2::uuid`, groupID, announcementID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrGroupNotFound
	}
	if err := syncLatestAnnouncement(ctx, tx, groupID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AnnouncementImagesOfID 某一条公告自己的配图，编辑时只允许保留这些 URL
func (r *GroupRepo) AnnouncementImagesOfID(ctx context.Context, groupID, announcementID string) ([]string, error) {
	if _, err := uuid.Parse(announcementID); err != nil {
		return nil, ErrInvalidGroupOperation
	}
	var images []string
	err := r.DB.QueryRow(ctx, `
		SELECT COALESCE(images, '{}') FROM group_announcement_history
		WHERE group_id=$1::uuid AND id=$2::uuid`, groupID, announcementID).Scan(&images)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrGroupNotFound
	}
	if err != nil {
		return nil, err
	}
	return announcementImagesOrEmpty(images), nil
}

/** 邀请时需对方验证的待发卡项（事务提交后再发 OpenIM 自定义消息） */
type PendingGroupInviteCard struct {
	Token         string
	InviteeID     string
	PublicGroupID string
	GroupName     string
	GroupAvatar   string
	MemberCount   int
}

// PendingGroupJoinRequestNotification is the durable data needed to notify group managers
// that a join request is waiting for review.
type PendingGroupJoinRequestNotification struct {
	RequestID           string
	GroupPublicID       string
	GroupConversationID string
	GroupName           string
	ApplicantID         string
	ApplicantName       string
	ApplicantAvatar     string
	RecipientIDs        []string
}

func groupInviteRequiresApproval(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, userID string, defaultApproval bool) (bool, error) {
	var required bool
	err := q.QueryRow(ctx, `SELECT COALESCE(
		(SELECT require_group_approval FROM privacy_settings WHERE user_id=$1::uuid), $2)`,
		userID, defaultApproval).Scan(&required)
	return required, err
}

// 复用待确认邀请，但每次确认操作都独立排队；投递重试只处理自己的任务。
func enqueueGroupInvitation(ctx context.Context, tx pgx.Tx, groupID, inviterID, inviteeID string) (string, error) {
	var token string
	err := tx.QueryRow(ctx, `SELECT token FROM group_invitations
		WHERE group_id=$1::uuid AND invitee_id=$2::uuid AND status='pending'
		ORDER BY created_at DESC LIMIT 1`, groupID, inviteeID).Scan(&token)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		token = strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := tx.Exec(ctx, `INSERT INTO group_invitations(group_id, inviter_id, invitee_id, token, status)
			VALUES($1::uuid,$2::uuid,$3::uuid,$4,'pending')`, groupID, inviterID, inviteeID, token); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupInvitePending, IMGroupInvitePayload{Token: token, InviterID: inviterID}); err != nil {
		return "", err
	}
	return token, nil
}

// 发送时重查待确认状态及当前成员权限，已接受、已解散或失效的邀请不再投递。
func (r *GroupRepo) PendingInvitationCard(ctx context.Context, groupID, token, senderID string) (string, PendingGroupInviteCard, error) {
	var inviterID string
	var card PendingGroupInviteCard
	err := r.DB.QueryRow(ctx, `SELECT inviter.user_id::text, i.token, i.invitee_id::text,
		g.public_id, g.name, COALESCE(g.avatar,''),
		(SELECT COUNT(*) FROM group_members gm WHERE gm.group_id=g.id)
		FROM group_invitations i
		JOIN groups g ON g.id=i.group_id AND g.status='active'
		JOIN group_members inviter ON inviter.group_id=g.id AND inviter.user_id=COALESCE(NULLIF($3, '')::uuid, i.inviter_id)
		  AND inviter.role IN ('owner','admin') AND COALESCE(inviter.status,'active')='active'
		JOIN users sender ON sender.id=inviter.user_id AND COALESCE(sender.status,'active')='active'
		JOIN users receiver ON receiver.id=i.invitee_id AND COALESCE(receiver.status,'active')='active'
		WHERE i.group_id=$1::uuid AND i.token=$2 AND i.status='pending'
		  AND NOT EXISTS(SELECT 1 FROM group_members gm WHERE gm.group_id=g.id AND gm.user_id=i.invitee_id)`,
		groupID, token, senderID).Scan(&inviterID, &card.Token, &card.InviteeID, &card.PublicGroupID, &card.GroupName, &card.GroupAvatar, &card.MemberCount)
	return inviterID, card, err
}

func (r *GroupRepo) PendingJoinRequestNotification(
	ctx context.Context, groupID, requestID string,
) (PendingGroupJoinRequestNotification, error) {
	var notification PendingGroupJoinRequestNotification
	err := r.DB.QueryRow(ctx, `
		SELECT jr.id::text, g.public_id, g.name, u.id::text,
		       COALESCE(u.nickname,''), COALESCE(u.avatar,'')
		FROM group_join_requests jr
		JOIN groups g ON g.id=jr.group_id AND g.status='active'
		JOIN users u ON u.id=jr.user_id AND COALESCE(u.status,'active')='active'
		WHERE jr.id=$1::uuid AND jr.group_id=$2::uuid AND jr.status='pending'`,
		requestID, groupID).Scan(
		&notification.RequestID,
		&notification.GroupPublicID,
		&notification.GroupName,
		&notification.ApplicantID,
		&notification.ApplicantName,
		&notification.ApplicantAvatar,
	)
	if err != nil {
		return notification, err
	}
	rows, err := r.DB.Query(ctx, `
		SELECT gm.user_id::text
		FROM group_members gm
		JOIN users u ON u.id=gm.user_id AND COALESCE(u.status,'active')='active'
		WHERE gm.group_id=$1::uuid AND gm.role IN ('owner','admin')
		  AND COALESCE(gm.status,'active')='active'
		ORDER BY CASE gm.role WHEN 'owner' THEN 0 ELSE 1 END, gm.user_id`,
		groupID)
	if err != nil {
		return PendingGroupJoinRequestNotification{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var recipientID string
		if err := rows.Scan(&recipientID); err != nil {
			return PendingGroupJoinRequestNotification{}, err
		}
		notification.RecipientIDs = append(notification.RecipientIDs, recipientID)
	}
	if err := rows.Err(); err != nil {
		return PendingGroupJoinRequestNotification{}, err
	}
	return notification, nil
}

func (r *GroupRepo) InviteMembers(ctx context.Context, groupID, uid string, userIDs []string) (models.InviteGroupMembersResult, []PendingGroupInviteCard, error) {
	role, err := r.memberRole(ctx, groupID, uid)
	if err != nil || (role != "owner" && role != "admin") {
		return models.InviteGroupMembersResult{}, nil, ErrForbidden
	}

	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.InviteGroupMembersResult{}, nil, err
	}
	defer tx.Rollback(ctx)

	var convID, status, publicID, groupName, groupAvatar string
	var configuredMax, memberCount int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(g.conversation_id::text,''), g.status, g.public_id,
		       g.name, COALESCE(g.avatar,''), COALESCE(g.max_members,2000),
		       (SELECT COUNT(*) FROM group_members gm WHERE gm.group_id=g.id)
		FROM groups g WHERE g.id=$1::uuid FOR UPDATE`, groupID).Scan(
		&convID, &status, &publicID, &groupName, &groupAvatar, &configuredMax, &memberCount); err != nil {
		return models.InviteGroupMembersResult{}, nil, err
	}
	if status != "active" {
		return models.InviteGroupMembersResult{}, nil, ErrForbidden
	}
	defaults, err := LoadPrivacyDefaults(ctx, tx)
	if err != nil {
		return models.InviteGroupMembersResult{}, nil, err
	}

	seen := map[string]bool{uid: true}
	var directIDs []string
	var verifyIDs []string
	for _, rawID := range userIDs {
		inviteeID := strings.TrimSpace(rawID)
		if inviteeID == "" || seen[inviteeID] {
			continue
		}
		if _, parseErr := uuid.Parse(inviteeID); parseErr != nil {
			continue
		}
		seen[inviteeID] = true

		var eligible bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM friendships f
				JOIN users u ON u.id=f.friend_id
				WHERE f.user_id=$1::uuid AND f.friend_id=$2::uuid
				  AND COALESCE(u.status,'active')='active'
			)`, uid, inviteeID).Scan(&eligible); err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		if !eligible {
			continue
		}

		var alreadyMember bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)`,
			groupID, inviteeID).Scan(&alreadyMember); err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		if alreadyMember {
			continue
		}

		needVerify, err := groupInviteRequiresApproval(ctx, tx, inviteeID, defaults.RequireGroupApproval)
		if err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		if needVerify {
			verifyIDs = append(verifyIDs, inviteeID)
		} else {
			directIDs = append(directIDs, inviteeID)
		}
	}

	if memberCount+len(directIDs) > r.effectiveGroupLimit(ctx, tx, configuredMax) {
		return models.InviteGroupMembersResult{}, nil, ErrGroupFull
	}

	invitedCount := 0
	for _, inviteeID := range directIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO group_members(group_id, user_id, role)
			VALUES($1::uuid,$2::uuid,'member')
			ON CONFLICT DO NOTHING`, groupID, inviteeID); err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		if r.LegacyChatEnabled && convID != "" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO conversation_members(conversation_id, user_id, unread_count)
				VALUES($1::uuid, $2::uuid, 0) ON CONFLICT DO NOTHING`, convID, inviteeID); err != nil {
				return models.InviteGroupMembersResult{}, nil, err
			}
		}
		if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberJoined, map[string]string{
			"userId":     inviteeID,
			"reason":     "invite",
			"operatorId": uid,
		}); err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		invitedCount++
	}

	pendingCards := make([]PendingGroupInviteCard, 0, len(verifyIDs))
	for _, inviteeID := range verifyIDs {
		token, err := enqueueGroupInvitation(ctx, tx, groupID, uid, inviteeID)
		if err != nil {
			return models.InviteGroupMembersResult{}, nil, err
		}
		pendingCards = append(pendingCards, PendingGroupInviteCard{
			Token:         token,
			InviteeID:     inviteeID,
			PublicGroupID: publicID,
			GroupName:     groupName,
			GroupAvatar:   groupAvatar,
			MemberCount:   memberCount + invitedCount,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return models.InviteGroupMembersResult{}, nil, err
	}
	return models.InviteGroupMembersResult{
		InvitedCount: invitedCount,
		PendingCount: len(pendingCards),
	}, pendingCards, nil
}

func (r *GroupRepo) AcceptInvitation(ctx context.Context, uid, token string) (models.ApplyGroupInvitationResult, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return models.ApplyGroupInvitationResult{}, ErrInvalidGroupOperation
	}

	var groupID, invStatus string
	err := r.DB.QueryRow(ctx, `
		SELECT group_id::text, status FROM group_invitations
		WHERE token=$1 AND invitee_id=$2::uuid`, token, uid).Scan(&groupID, &invStatus)
	if err != nil {
		return models.ApplyGroupInvitationResult{}, err
	}

	var alreadyMember bool
	if err := r.DB.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)`,
		groupID, uid).Scan(&alreadyMember); err != nil {
		return models.ApplyGroupInvitationResult{}, err
	}
	if alreadyMember {
		// 已在群内的用户再次打开旧卡片时也应把邀请标记为已处理，
		// 避免 token 永远停留在 pending 并反复出现在历史卡片中。
		_, _ = r.DB.Exec(ctx, `
			UPDATE group_invitations SET status='accepted', handled_at=COALESCE(handled_at,NOW())
			WHERE token=$1 AND invitee_id=$2::uuid AND status='pending'`, token, uid)
		g, gerr := r.GetByID(ctx, groupID, uid)
		if gerr != nil {
			return models.ApplyGroupInvitationResult{NextAction: "already_member"}, nil
		}
		return models.ApplyGroupInvitationResult{NextAction: "already_member", Group: &g}, nil
	}
	// 卡片只生效一次。踢出群后成员行已删除，不能再凭同一 token 进来。
	if invStatus != "pending" {
		return models.ApplyGroupInvitationResult{}, ErrInvitationUsed
	}

	var joinMode, gStatus string
	if err := r.DB.QueryRow(ctx, `
		SELECT COALESCE(join_mode,'open'), COALESCE(status,'active')
		FROM groups WHERE id=$1::uuid`, groupID).Scan(&joinMode, &gStatus); err != nil {
		return models.ApplyGroupInvitationResult{}, err
	}
	if gStatus != "active" {
		return models.ApplyGroupInvitationResult{}, ErrForbidden
	}

	// 审核群：点击卡片 = 提交入群申请（对齐参考站「点击申请入群」）
	if joinMode == "approval" {
		if _, err := r.CreateJoinRequest(ctx, groupID, uid, "好友邀请入群"); err != nil {
			if !errors.Is(err, ErrAlreadyGroupMember) {
				return models.ApplyGroupInvitationResult{}, err
			}
		}
		_, _ = r.DB.Exec(ctx, `
			UPDATE group_invitations SET status='accepted', handled_at=NOW()
			WHERE token=$1 AND invitee_id=$2::uuid AND status='pending'`, token, uid)
		return models.ApplyGroupInvitationResult{NextAction: "pending_approval"}, nil
	}

	group, err := r.addMember(ctx, groupID, uid, false, "invite")
	if err != nil {
		return models.ApplyGroupInvitationResult{}, err
	}
	_, err = r.DB.Exec(ctx, `
		UPDATE group_invitations SET status='accepted', handled_at=NOW()
		WHERE token=$1 AND invitee_id=$2::uuid AND status='pending'`, token, uid)
	if err != nil {
		return models.ApplyGroupInvitationResult{}, err
	}
	return models.ApplyGroupInvitationResult{NextAction: "joined", Group: &group}, nil
}

func (r *GroupRepo) UpdateMyNickname(ctx context.Context, groupID, uid, nickname string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE group_members gm SET nickname=$3
		FROM groups g
		WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid
		  AND g.id=gm.group_id AND g.status='active'`, groupID, uid, nickname)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrForbidden
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupMemberProfile, map[string]any{
		"userId": uid,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *GroupRepo) CreateReport(ctx context.Context, groupID, uid, reason, description string, imagePaths []string) (models.GroupReportResult, error) {
	var result models.GroupReportResult
	var createdAt time.Time
	err := r.DB.QueryRow(ctx, `
		INSERT INTO group_reports(group_id, reporter_id, reason, description, image_paths)
		SELECT $1::uuid,$2::uuid,$3,$4,$5::text[]
		WHERE EXISTS(
			SELECT 1 FROM group_members gm JOIN groups g ON g.id=gm.group_id
			WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid AND g.status='active')
		ON CONFLICT (group_id, reporter_id) WHERE status='pending'
		DO UPDATE SET reason=EXCLUDED.reason, description=EXCLUDED.description,
		              image_paths=EXCLUDED.image_paths, updated_at=NOW()
		RETURNING id::text, status, image_paths, created_at`, groupID, uid, reason, description, imagePaths,
	).Scan(&result.ID, &result.Status, &result.ImagePaths, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrForbidden
	}
	result.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	return result, err
}

func (r *GroupRepo) CreateJoinRequest(ctx context.Context, groupID, uid, remark string) (models.GroupJoinRequestItem, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.GroupJoinRequestItem{}, err
	}
	defer tx.Rollback(ctx)

	var joinMode, status string
	var isMember bool
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(status,'active'), COALESCE(join_mode,'open'),
			EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)
		FROM groups WHERE id=$1::uuid`, groupID, uid).Scan(&status, &joinMode, &isMember)
	if err != nil {
		return models.GroupJoinRequestItem{}, err
	}
	if status != "active" {
		return models.GroupJoinRequestItem{}, ErrForbidden
	}
	if isMember {
		return models.GroupJoinRequestItem{}, ErrAlreadyGroupMember
	}
	if joinMode != "approval" {
		return models.GroupJoinRequestItem{}, ErrInvalidGroupOperation
	}

	var id string
	var createdAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT id::text, created_at FROM group_join_requests
		WHERE group_id=$1::uuid AND user_id=$2::uuid AND status='pending'`,
		groupID, uid).Scan(&id, &createdAt)
	if err == nil {
		if err := tx.QueryRow(ctx, `
			UPDATE group_join_requests SET remark=$2
			WHERE id=$1::uuid
			RETURNING id::text, created_at`, id, remark).Scan(&id, &createdAt); err != nil {
			return models.GroupJoinRequestItem{}, err
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `
			INSERT INTO group_join_requests(group_id, user_id, remark, status)
			VALUES($1::uuid,$2::uuid,$3,'pending')
			RETURNING id::text, created_at`, groupID, uid, remark).Scan(&id, &createdAt)
		if err != nil {
			var existingID string
			if findErr := tx.QueryRow(ctx, `
				SELECT id::text FROM group_join_requests
				WHERE group_id=$1::uuid AND user_id=$2::uuid AND status='pending'`,
				groupID, uid).Scan(&existingID); findErr == nil {
				err = tx.QueryRow(ctx, `
					UPDATE group_join_requests SET remark=$2
					WHERE id=$1::uuid
					RETURNING id::text, created_at`, existingID, remark).Scan(&id, &createdAt)
			}
			if err != nil {
				return models.GroupJoinRequestItem{}, fmtJoinRequestError(err)
			}
		}
	} else {
		return models.GroupJoinRequestItem{}, err
	}
	if err := EnqueueIMSyncAggregateTx(ctx, tx, "group", groupID, IMEventGroupJoinRequested, map[string]string{
		"requestId": id,
	}); err != nil {
		return models.GroupJoinRequestItem{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.GroupJoinRequestItem{}, err
	}
	u, _ := r.userSummary(ctx, uid)
	return models.GroupJoinRequestItem{
		ID: id, Status: "pending", Remark: remark,
		CreatedAt: createdAt.UTC().Format(time.RFC3339),
		Applicant: u,
	}, nil
}

func fmtJoinRequestError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate") {
		return ErrJoinRequestFailed
	}
	return err
}

func (r *GroupRepo) ListJoinRequests(ctx context.Context, groupID, uid string) ([]models.GroupJoinRequestItem, error) {
	role, err := r.memberRole(ctx, groupID, uid)
	if err != nil || (role != "owner" && role != "admin") {
		return nil, ErrForbidden
	}
	rows, err := r.DB.Query(ctx, `
		SELECT jr.id::text, jr.status, jr.remark, jr.created_at,
			u.id::text, COALESCE(u.public_id,''), COALESCE(u.nickname,''), COALESCE(u.avatar,'')
		FROM group_join_requests jr
		JOIN users u ON u.id=jr.user_id
		WHERE jr.group_id=$1::uuid AND jr.status='pending'
		ORDER BY jr.created_at DESC`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]models.GroupJoinRequestItem, 0)
	for rows.Next() {
		var item models.GroupJoinRequestItem
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.Status, &item.Remark, &createdAt,
			&item.Applicant.ID, &item.Applicant.PublicID, &item.Applicant.Nickname, &item.Applicant.Avatar); err != nil {
			return nil, err
		}
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		list = append(list, item)
	}
	return list, nil
}

func (r *GroupRepo) PendingJoinRequestGroups(ctx context.Context, uid string) ([]models.PendingGroupJoinRequestGroup, error) {
	rows, err := r.DB.Query(ctx, `
		SELECT g.id::text, g.public_id, g.name, COUNT(*), MAX(jr.created_at)
		FROM group_join_requests jr
		JOIN groups g ON g.id=jr.group_id AND g.status='active'
		JOIN group_members gm ON gm.group_id=g.id AND gm.user_id=$1::uuid
		  AND gm.role IN ('owner','admin') AND COALESCE(gm.status,'active')='active'
		JOIN users u ON u.id=$1::uuid AND COALESCE(u.status,'active')='active'
		WHERE jr.status='pending'
		GROUP BY g.id, g.public_id, g.name
		ORDER BY COUNT(*) DESC, g.name`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]models.PendingGroupJoinRequestGroup, 0)
	for rows.Next() {
		var item models.PendingGroupJoinRequestGroup
		var latest time.Time
		if err := rows.Scan(&item.GroupID, &item.GroupPublicID, &item.GroupName, &item.Count, &latest); err != nil {
			return nil, err
		}
		item.LatestCreatedAt = latest.UTC().Format(time.RFC3339)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *GroupRepo) ApproveJoinRequest(ctx context.Context, groupID, uid, requestID string) (models.GroupInfo, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return models.GroupInfo{}, err
	}
	defer tx.Rollback(ctx)

	var role string
	err = tx.QueryRow(ctx, `
		SELECT gm.role
		FROM group_members gm
		JOIN groups g ON g.id=gm.group_id
		WHERE gm.group_id=$1::uuid AND gm.user_id=$2::uuid
		  AND COALESCE(gm.status,'active')='active' AND g.status='active'`,
		groupID, uid).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && role != "owner" && role != "admin") {
		return models.GroupInfo{}, ErrForbidden
	}
	if err != nil {
		return models.GroupInfo{}, err
	}

	var applicantID, requestStatus string
	err = tx.QueryRow(ctx, `
		SELECT user_id::text, status
		FROM group_join_requests
		WHERE id=$1::uuid AND group_id=$2::uuid
		FOR UPDATE`, requestID, groupID).Scan(&applicantID, &requestStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.GroupInfo{}, ErrJoinRequestNotFound
	}
	if err != nil {
		return models.GroupInfo{}, err
	}
	switch requestStatus {
	case "pending", "approved":
		// Approved requests are repaired idempotently when the membership write was lost.
		// Rejected or otherwise handled requests must not add the applicant.
	default:
		return models.GroupInfo{}, ErrJoinRequestHandled
	}
	if err := r.addMemberTx(ctx, tx, groupID, applicantID, "", false, "join"); err != nil {
		return models.GroupInfo{}, err
	}
	if requestStatus == "pending" {
		tag, err := tx.Exec(ctx, `
			UPDATE group_join_requests SET status='approved', handler_id=$3::uuid, handled_at=NOW()
			WHERE id=$1::uuid AND group_id=$2::uuid AND status='pending'`,
			requestID, groupID, uid)
		if err != nil {
			return models.GroupInfo{}, err
		}
		if tag.RowsAffected() != 1 {
			return models.GroupInfo{}, ErrJoinRequestHandled
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return models.GroupInfo{}, err
	}
	return r.GetByID(ctx, groupID, applicantID)
}

func (r *GroupRepo) RejectJoinRequest(ctx context.Context, groupID, uid, requestID string) error {
	role, err := r.memberRole(ctx, groupID, uid)
	if err != nil || (role != "owner" && role != "admin") {
		return ErrForbidden
	}
	tag, err := r.DB.Exec(ctx, `
		UPDATE group_join_requests SET status='rejected', handler_id=$3::uuid, handled_at=NOW()
		WHERE id=$1::uuid AND group_id=$2::uuid AND status='pending'`,
		requestID, groupID, uid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("not found")
	}
	return nil
}

func (r *GroupRepo) RemoveMember(ctx context.Context, groupID, uid, targetID string, purgeMessages bool) error {
	actorRole, err := r.memberRole(ctx, groupID, uid)
	if err != nil {
		return ErrForbidden
	}
	targetRole, err := r.memberRole(ctx, groupID, targetID)
	if err != nil {
		return errors.New("not found")
	}
	if targetRole == "owner" {
		return ErrForbidden
	}
	if actorRole != "owner" && actorRole != "admin" {
		return ErrForbidden
	}
	if actorRole == "admin" && targetRole == "admin" {
		return ErrForbidden
	}
	return r.removeMembership(ctx, groupID, targetID, "kick", uid, purgeMessages)
}

// PurgeMemberMessages 只记清理水位、不移出成员，返回目标昵称和操作者角色。
// 用于成员已经自己退群（炸群后退出）的情况：removeMembership 要求目标仍在群里。
// 权限与移出成员一致；已退群的目标按普通成员处理。
func (r *GroupRepo) PurgeMemberMessages(ctx context.Context, groupID, uid, targetID string) (nickname, actorRole string, purgedAt time.Time, err error) {
	if uid == targetID {
		return "", "", purgedAt, ErrForbidden
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return "", "", purgedAt, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		SELECT gm.role FROM groups g JOIN group_members gm ON gm.group_id=g.id
		WHERE g.id=$1::uuid AND gm.user_id=$2::uuid AND g.status='active'`,
		groupID, uid).Scan(&actorRole)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && actorRole != "owner" && actorRole != "admin") {
		return "", "", purgedAt, ErrForbidden
	}
	if err != nil {
		return "", "", purgedAt, err
	}
	var targetRole string
	err = tx.QueryRow(ctx, `
		SELECT u.nickname,
			COALESCE((SELECT gm.role FROM group_members gm WHERE gm.group_id=$1::uuid AND gm.user_id=u.id), 'member')
		FROM users u WHERE u.id=$2::uuid`, groupID, targetID).Scan(&nickname, &targetRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", purgedAt, ErrIMTargetNotFound
	}
	if err != nil {
		return "", "", purgedAt, err
	}
	if targetRole == "owner" || (actorRole == "admin" && targetRole == "admin") {
		return "", "", purgedAt, ErrForbidden
	}
	// 与 removeMembership 相同：重复清理把水位往后推，盖住重新入群后新发的那段
	err = tx.QueryRow(ctx, `
		INSERT INTO group_message_purges (group_id, user_id) VALUES ($1::uuid, $2::uuid)
		ON CONFLICT (group_id, user_id) DO UPDATE SET purged_at = NOW()
		RETURNING purged_at`, groupID, targetID).Scan(&purgedAt)
	if err != nil {
		return "", "", purgedAt, err
	}
	return nickname, actorRole, purgedAt, tx.Commit(ctx)
}

// MessagePurges 返回群内被「移除并删除消息」清理过的成员及其水位时间。
// 客户端进群时拉一次，用来隐藏这些成员在 purged_at 之前发的消息。
// 只对群成员开放 —— 非成员不暴露群内谁被清理过。
func (r *GroupRepo) MessagePurges(ctx context.Context, groupID, uid string) ([]models.GroupMessagePurge, error) {
	if _, err := r.memberRole(ctx, groupID, uid); err != nil {
		return nil, ErrForbidden
	}
	rows, err := r.DB.Query(ctx, `
		SELECT user_id::text, purged_at
		FROM group_message_purges
		WHERE group_id=$1::uuid
		ORDER BY purged_at`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.GroupMessagePurge, 0, 8)
	for rows.Next() {
		var p models.GroupMessagePurge
		if err := rows.Scan(&p.UserID, &p.PurgedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *GroupRepo) userSummary(ctx context.Context, uid string) (models.UserSummary, error) {
	var u models.UserSummary
	err := r.DB.QueryRow(ctx, `
		SELECT id::text, COALESCE(public_id,''), nickname, avatar FROM users WHERE id=$1::uuid`, uid,
	).Scan(&u.ID, &u.PublicID, &u.Nickname, &u.Avatar)
	return u, err
}

func (r *GroupRepo) GetGroupRemark(ctx context.Context, uid, groupID string) (string, error) {
	var remark string
	err := r.DB.QueryRow(ctx, `
		SELECT COALESCE(remark,'') FROM group_remarks
		WHERE user_id=$1::uuid AND group_id=$2::uuid`, uid, groupID).Scan(&remark)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return remark, err
}

func (r *GroupRepo) SetGroupRemark(ctx context.Context, uid, groupID, remark string) error {
	_, err := r.DB.Exec(ctx, `
		INSERT INTO group_remarks(user_id, group_id, remark, updated_at)
		VALUES($1::uuid, $2::uuid, $3, now())
		ON CONFLICT (user_id, group_id)
		DO UPDATE SET remark=EXCLUDED.remark, updated_at=now()`, uid, groupID, remark)
	return err
}

func (r *GroupRepo) GetMemberRemarks(ctx context.Context, uid, groupID string) (map[string]string, error) {
	rows, err := r.DB.Query(ctx, `
		SELECT member_user_id::text, COALESCE(remark,'')
		FROM group_member_remarks
		WHERE user_id=$1::uuid AND group_id=$2::uuid`, uid, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var mid, remark string
		if err := rows.Scan(&mid, &remark); err != nil {
			return nil, err
		}
		out[mid] = remark
	}
	return out, nil
}

func (r *GroupRepo) SetMemberRemark(ctx context.Context, uid, groupID, memberUserID, remark string) error {
	_, err := r.DB.Exec(ctx, `
		INSERT INTO group_member_remarks(user_id, group_id, member_user_id, remark, updated_at)
		VALUES($1::uuid, $2::uuid, $3::uuid, $4, now())
		ON CONFLICT (user_id, group_id, member_user_id)
		DO UPDATE SET remark=EXCLUDED.remark, updated_at=now()`, uid, groupID, memberUserID, remark)
	return err
}
