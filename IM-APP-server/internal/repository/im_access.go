package repository

import (
	"context"
	"errors"
	"time"

	"im-app-server/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrIMTargetNotFound   = errors.New("IM target not found")
	ErrIMAccessDenied     = errors.New("IM access denied")
	ErrIMIdempotencyReuse = errors.New("IM idempotency key was reused for another request")
	ErrIMMessageNotFound  = errors.New("IM message audit not found")
	ErrIMRecallInProgress = errors.New("IM message recall is in progress")
)

type IMAccessRepo struct {
	DB *pgxpool.Pool
}

func (r *IMAccessRepo) ResolvePeer(ctx context.Context, requesterID, targetID string) (models.IMPeer, error) {
	var result models.IMPeer
	var requesterStatus, targetStatus string
	var isFriend, blocked bool
	err := r.DB.QueryRow(ctx, `
		SELECT target.id::text, target.nickname, target.avatar,
			COALESCE(requester.status,'active'), COALESCE(target.status,'active'),
			EXISTS(SELECT 1 FROM friendships f WHERE f.user_id=$1::uuid AND f.friend_id=target.id),
			EXISTS(
				SELECT 1 FROM user_blocks b
				WHERE b.user_id=target.id AND b.blocked_id=$1::uuid
			)
		FROM users target
		JOIN users requester ON requester.id=$1::uuid
		WHERE target.id=$2::uuid`, requesterID, targetID,
	).Scan(&result.BusinessUserID, &result.Nickname, &result.Avatar, &requesterStatus, &targetStatus, &isFriend, &blocked)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrIMTargetNotFound
	}
	if err != nil {
		return result, err
	}

	switch {
	case requesterID == targetID:
		result.DenyReason = "self"
	case requesterStatus != "active":
		result.DenyReason = "sender_inactive"
	case targetStatus != "active":
		result.DenyReason = "account_inactive"
	case blocked:
		result.DenyReason = "blocked"
	case !isFriend:
		result.DenyReason = "not_friend"
	default:
		result.CanChat = true
	}
	return result, nil
}

func (r *IMAccessRepo) ResolveGroup(ctx context.Context, userID, groupID string) (models.IMGroupTarget, error) {
	var result models.IMGroupTarget
	var status string
	var allMuted bool
	err := r.DB.QueryRow(ctx, `
		SELECT g.id::text, g.name, g.avatar, COALESCE(g.status,'active'), g.all_muted,
			gm.role, gm.muted_until
		FROM groups g
		JOIN group_members gm ON gm.group_id=g.id AND gm.user_id=$1::uuid
			AND COALESCE(gm.status,'active')='active'
		JOIN users u ON u.id=gm.user_id AND COALESCE(u.status,'active')='active'
		WHERE g.id=$2::uuid`, userID, groupID,
	).Scan(&result.BusinessGroupID, &result.Name, &result.Avatar, &status, &allMuted, &result.Role, &result.MutedUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return r.resolveAbsentGroupMember(ctx, groupID)
	}
	if err != nil {
		return result, err
	}

	switch {
	case status != "active":
		result.DenyReason = "group_inactive"
	case result.MutedUntil != nil && result.MutedUntil.After(time.Now()):
		result.DenyReason = "member_muted"
	case allMuted && result.Role != "owner" && result.Role != "admin":
		result.DenyReason = "group_muted"
	default:
		result.CanChat = true
	}
	return result, nil
}

// resolveAbsentGroupMember 群还在、但调用者已不是在群成员。退群会删掉成员行，
// 不能再报「目标不存在」，否则客户端只能当成网络失败。
func (r *IMAccessRepo) resolveAbsentGroupMember(ctx context.Context, groupID string) (models.IMGroupTarget, error) {
	var result models.IMGroupTarget
	var status string
	err := r.DB.QueryRow(ctx, `
		SELECT id::text, name, COALESCE(avatar,''), COALESCE(status,'active')
		FROM groups WHERE id=$1::uuid`, groupID).Scan(&result.BusinessGroupID, &result.Name, &result.Avatar, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.IMGroupTarget{}, ErrIMTargetNotFound
	}
	if err != nil {
		return models.IMGroupTarget{}, err
	}
	if status != "active" {
		result.DenyReason = "group_inactive"
	} else {
		result.DenyReason = "not_member"
	}
	return result, nil
}

func (r *IMAccessRepo) RecordMessageAudit(ctx context.Context, command, serverMsgID, clientMsgID, conversationID, senderID, receiverID, groupID string, contentType int, seq, sendTime int64) error {
	_, err := r.DB.Exec(ctx, `
		INSERT INTO im_message_audit(
			callback_command, server_msg_id, client_msg_id, conversation_id,
			sender_im_id, receiver_im_id, group_im_id, content_type, seq, send_time)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (callback_command, conversation_id, server_msg_id, client_msg_id, seq) DO NOTHING`,
		command, serverMsgID, clientMsgID, conversationID, senderID, receiverID, groupID, contentType, seq, sendTime)
	return err
}

// SendFailureRecord 一条消息发送失败记录（客户端上报 / beforeSend 拒绝）。
// sender_id / target_id 为可空业务 UUID，空串写入 NULL。
type SendFailureRecord struct {
	ClientMsgID    string
	Source         string // client | before_hook
	SenderID       string // 业务用户 UUID（可空串）
	SenderIMID     string
	PeerType       string // c2c | group
	TargetID       string // 业务用户/群 UUID（可空串）
	TargetIMID     string
	ContentType    int
	Stage          string // create|upload|send|timeout|blocked
	FailCode       string
	FailMessage    string
	ClientPlatform string
	AppVersion     string
	OccurredAt     *time.Time // 可空，nil 时用 NOW()
}

// RecordSendFailure 写入一条发送失败记录，按 (client_msg_id, stage) 幂等（唯一索引冲突忽略）。
// 写库失败由调用方决定是否忽略（webhook 拒绝分支为 best-effort）。
func (r *IMAccessRepo) RecordSendFailure(ctx context.Context, f SendFailureRecord) error {
	_, err := r.DB.Exec(ctx, `
		INSERT INTO im_message_send_failures(
			client_msg_id, source, sender_id, sender_im_id, peer_type,
			target_id, target_im_id, content_type, stage, fail_code, fail_message,
			client_platform, app_version, occurred_at)
		VALUES($1,$2,NULLIF($3,'')::uuid,$4,$5,NULLIF($6,'')::uuid,$7,$8,$9,$10,$11,$12,$13,COALESCE($14, NOW()))
		ON CONFLICT (client_msg_id, stage) WHERE client_msg_id <> '' DO NOTHING`,
		f.ClientMsgID, f.Source, f.SenderID, f.SenderIMID, f.PeerType,
		f.TargetID, f.TargetIMID, f.ContentType, f.Stage, f.FailCode, f.FailMessage,
		f.ClientPlatform, f.AppVersion, f.OccurredAt)
	return err
}

// FindAuditByClientMsgID 按 client_msg_id 反查消息审计（用于撤回定位 OpenIM 消息的 conversation_id + seq）
func (r *IMAccessRepo) FindAuditByClientMsgID(ctx context.Context, clientMsgID string) (conversationID string, seq int64, found bool, err error) {
	err = r.DB.QueryRow(ctx, `
		SELECT conversation_id, seq FROM im_message_audit
		WHERE client_msg_id=$1 ORDER BY id DESC LIMIT 1`, clientMsgID).Scan(&conversationID, &seq)
	if err == pgx.ErrNoRows {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	return conversationID, seq, true, nil
}

func (r *IMAccessRepo) FindMessageAudit(ctx context.Context, conversationID, clientMsgID string) (models.IMAuditedMessage, error) {
	var message models.IMAuditedMessage
	// 注意：OpenIM 3.8 的 afterSend 回调不携带 seq（审计表 seq 恒为 0），
	// 因此这里按 conversation_id + client_msg_id 匹配，clientMsgID 全局唯一足以定位消息。
	err := r.DB.QueryRow(ctx, `
		SELECT client_msg_id, conversation_id, sender_im_id, content_type, seq, send_time
		FROM im_message_audit
		WHERE conversation_id=$1 AND client_msg_id=$2
		  AND sender_im_id<>'' AND send_time>0
		ORDER BY created_at DESC
		LIMIT 1`, conversationID, clientMsgID).Scan(
		&message.ClientMsgID, &message.ConversationID, &message.SenderIMID,
		&message.ContentType, &message.Seq, &message.SendTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return message, ErrIMMessageNotFound
	}
	return message, err
}

// FindMessageAuditByClientMsgID 不按会话 ID 过滤。撤回时算出的会话前缀和审计里记的不一致时，用它兜底。
func (r *IMAccessRepo) FindMessageAuditByClientMsgID(ctx context.Context, clientMsgID string) (models.IMAuditedMessage, error) {
	var message models.IMAuditedMessage
	err := r.DB.QueryRow(ctx, `
		SELECT client_msg_id, conversation_id, sender_im_id, content_type, seq, send_time
		FROM im_message_audit
		WHERE client_msg_id=$1 AND client_msg_id<>''
		ORDER BY (send_time > 0) DESC, created_at DESC
		LIMIT 1`, clientMsgID).Scan(
		&message.ClientMsgID, &message.ConversationID, &message.SenderIMID,
		&message.ContentType, &message.Seq, &message.SendTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return message, ErrIMMessageNotFound
	}
	return message, err
}

type IMMessageRecallReservation struct {
	ID           int64
	Status       string
	RecalledAt   *time.Time
	ShouldRecall bool
}

func (r *IMAccessRepo) ReserveMessageRecall(
	ctx context.Context,
	conversationID string,
	seq int64,
	clientMsgID, peerType, peerID, senderIMID, operatorID, operatorIMID, operatorRole, reason string,
) (IMMessageRecallReservation, error) {
	var result IMMessageRecallReservation
	err := r.DB.QueryRow(ctx, `
		INSERT INTO im_message_recalls(
			conversation_id, seq, client_msg_id, peer_type, peer_business_id,
			sender_im_id, operator_user_id, operator_im_id, operator_role, reason, status)
		VALUES($1,$2,$3,$4,$5,$6,$7::uuid,$8,$9,$10,'pending')
		ON CONFLICT (conversation_id, seq) DO NOTHING
		RETURNING id, status, recalled_at`,
		conversationID, seq, clientMsgID, peerType, peerID, senderIMID,
		operatorID, operatorIMID, operatorRole, reason).Scan(&result.ID, &result.Status, &result.RecalledAt)
	if err == nil {
		result.ShouldRecall = true
		return result, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}

	err = r.DB.QueryRow(ctx, `
		SELECT id, status, recalled_at
		FROM im_message_recalls
		WHERE conversation_id=$1 AND seq=$2`, conversationID, seq,
	).Scan(&result.ID, &result.Status, &result.RecalledAt)
	if err != nil {
		return result, err
	}
	if result.Status == "recalled" {
		return result, nil
	}

	tag, err := r.DB.Exec(ctx, `
		UPDATE im_message_recalls
		SET client_msg_id=$3, peer_type=$4, peer_business_id=$5,
			sender_im_id=$6, operator_user_id=$7::uuid, operator_im_id=$8,
			operator_role=$9, reason=$10, status='pending', last_error='', updated_at=NOW()
		WHERE conversation_id=$1 AND seq=$2
		  AND (status='failed' OR (status='pending' AND updated_at < NOW() - INTERVAL '1 minute'))`,
		conversationID, seq, clientMsgID, peerType, peerID, senderIMID,
		operatorID, operatorIMID, operatorRole, reason)
	if err != nil {
		return result, err
	}
	if tag.RowsAffected() == 0 {
		return result, ErrIMRecallInProgress
	}
	result.Status = "pending"
	result.ShouldRecall = true
	return result, nil
}

func (r *IMAccessRepo) CompleteMessageRecall(ctx context.Context, id int64) (time.Time, error) {
	var recalledAt time.Time
	err := r.DB.QueryRow(ctx, `
		UPDATE im_message_recalls
		SET status='recalled', recalled_at=COALESCE(recalled_at, NOW()),
			last_error='', updated_at=NOW()
		WHERE id=$1
		RETURNING recalled_at`, id).Scan(&recalledAt)
	return recalledAt, err
}

func (r *IMAccessRepo) FailMessageRecall(ctx context.Context, id int64, message string) error {
	_, err := r.DB.Exec(ctx, `
		UPDATE im_message_recalls
		SET status='failed', last_error=$2, updated_at=NOW()
		WHERE id=$1 AND status='pending'`, id, message)
	return err
}

type IMSystemMessageReservation struct {
	ID                 int64
	Status             string
	ServerMsgID        string
	ClientMsgID        string
	ReceiverType       string
	ReceiverBusinessID string
	MessageType        string
	RequestHash        string
	UpdatedAt          time.Time
	ShouldSend         bool
}

func (r *IMAccessRepo) ReserveSystemMessage(ctx context.Context, idempotencyKey, receiverType, receiverBusinessID, messageType, requestHash string) (IMSystemMessageReservation, error) {
	var result IMSystemMessageReservation
	err := r.DB.QueryRow(ctx, `
		INSERT INTO im_system_message_requests(
			idempotency_key, receiver_type, receiver_business_id, message_type, request_hash, status)
		VALUES($1,$2,$3::uuid,$4,$5,'pending')
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id, status, server_msg_id, client_msg_id, receiver_type,
			receiver_business_id::text, message_type, request_hash, updated_at`,
		idempotencyKey, receiverType, receiverBusinessID, messageType, requestHash,
	).Scan(&result.ID, &result.Status, &result.ServerMsgID, &result.ClientMsgID,
		&result.ReceiverType, &result.ReceiverBusinessID, &result.MessageType, &result.RequestHash, &result.UpdatedAt)
	if err == nil {
		result.ShouldSend = true
		return result, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}

	err = r.DB.QueryRow(ctx, `
		SELECT id, status, server_msg_id, client_msg_id, receiver_type,
			receiver_business_id::text, message_type, request_hash, updated_at
		FROM im_system_message_requests WHERE idempotency_key=$1`, idempotencyKey,
	).Scan(&result.ID, &result.Status, &result.ServerMsgID, &result.ClientMsgID,
		&result.ReceiverType, &result.ReceiverBusinessID, &result.MessageType, &result.RequestHash, &result.UpdatedAt)
	if err != nil {
		return result, err
	}
	if result.ReceiverType != receiverType || result.ReceiverBusinessID != receiverBusinessID ||
		result.MessageType != messageType || result.RequestHash != requestHash {
		return result, ErrIMIdempotencyReuse
	}
	if result.Status == "failed" || (result.Status == "pending" && time.Since(result.UpdatedAt) > time.Minute) {
		tag, err := r.DB.Exec(ctx, `
			UPDATE im_system_message_requests
			SET status='pending', last_error='', updated_at=NOW()
			WHERE id=$1 AND (status='failed' OR (status='pending' AND updated_at < NOW() - INTERVAL '1 minute'))`, result.ID)
		if err != nil {
			return result, err
		}
		result.ShouldSend = tag.RowsAffected() == 1
		if result.ShouldSend {
			result.Status = "pending"
		}
	}
	return result, nil
}

func (r *IMAccessRepo) CompleteSystemMessage(ctx context.Context, id int64, serverMsgID, clientMsgID string) error {
	_, err := r.DB.Exec(ctx, `
		UPDATE im_system_message_requests
		SET status='sent', server_msg_id=$2, client_msg_id=$3,
			last_error='', updated_at=NOW()
		WHERE id=$1 AND status='pending'`, id, serverMsgID, clientMsgID)
	return err
}

func (r *IMAccessRepo) FailSystemMessage(ctx context.Context, id int64, message string) error {
	_, err := r.DB.Exec(ctx, `
		UPDATE im_system_message_requests
		SET status='failed', last_error=$2, updated_at=NOW()
		WHERE id=$1 AND status='pending'`, id, message)
	return err
}
