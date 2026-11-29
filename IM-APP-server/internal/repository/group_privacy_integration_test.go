package repository_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"im-app-server/internal/config"
	"im-app-server/internal/im"
	"im-app-server/internal/repository"
	"im-app-server/internal/service"
)

const (
	groupPrivacyOwner  = "11111111-1111-4111-8111-111111111111"
	groupPrivacyFirst  = "22222222-2222-4222-8222-222222222222"
	groupPrivacySecond = "33333333-3333-4333-8333-333333333333"
)

func groupPrivacyPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := mediaTestPool(t)
	_, err := pool.Exec(context.Background(), `
		ALTER TABLE users ADD COLUMN nickname text NOT NULL DEFAULT '',
		  ADD COLUMN avatar text NOT NULL DEFAULT '', ADD COLUMN status text NOT NULL DEFAULT 'active';
		INSERT INTO users(id) VALUES('33333333-3333-4333-8333-333333333333');
		CREATE TABLE friendships(user_id uuid NOT NULL, friend_id uuid NOT NULL, PRIMARY KEY(user_id,friend_id));
		INSERT INTO friendships VALUES
		  ('11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'),
		  ('11111111-1111-4111-8111-111111111111','33333333-3333-4333-8333-333333333333');
		CREATE TABLE app_config_versions(id bigserial PRIMARY KEY, version int NOT NULL, data_json text NOT NULL, status text NOT NULL);
		CREATE TABLE privacy_settings(user_id uuid PRIMARY KEY, require_friend_approval boolean NOT NULL DEFAULT true,
		  require_group_approval boolean NOT NULL DEFAULT true);
		CREATE TABLE groups(id uuid PRIMARY KEY DEFAULT gen_random_uuid(), public_id text UNIQUE, name text NOT NULL,
		  avatar text, owner_id uuid NOT NULL, conversation_id uuid, allow_member_add_friend boolean,
		  max_members int, announcement text, announcement_images text[], join_mode text NOT NULL DEFAULT 'open',
		  all_muted boolean NOT NULL DEFAULT false, public_id_changed_at timestamptz, status text NOT NULL DEFAULT 'active');
		CREATE TABLE group_members(group_id uuid NOT NULL REFERENCES groups(id), user_id uuid NOT NULL,
		  role text NOT NULL, nickname text, muted_until timestamptz, status text NOT NULL DEFAULT 'active',
		  PRIMARY KEY(group_id,user_id));
		CREATE TABLE group_remarks(group_id uuid NOT NULL, user_id uuid NOT NULL, remark text);
		CREATE TABLE group_invitations(id bigserial PRIMARY KEY, group_id uuid NOT NULL REFERENCES groups(id),
		  inviter_id uuid NOT NULL, invitee_id uuid NOT NULL, token text UNIQUE NOT NULL,
		  status text NOT NULL DEFAULT 'pending', created_at timestamptz NOT NULL DEFAULT now(),
		  handled_at timestamptz);
		CREATE TABLE group_join_requests(id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		  group_id uuid NOT NULL REFERENCES groups(id), user_id uuid NOT NULL REFERENCES users(id),
		  remark text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'pending',
		  handler_id uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now(),
		  handled_at timestamptz);`)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile(filepath.Join("..", "..", "migrations", "010_openim_sync_outbox.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestGroupPrivacyPostgresIntegration(t *testing.T) {
	t.Run("create_default_requires_confirmation_and_excludes_pending_from_openim", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		svc := &service.GroupService{Groups: repo}
		group, err := svc.Create(ctx, groupPrivacyOwner, "privacy", []string{groupPrivacyFirst, groupPrivacySecond})
		if err != nil {
			t.Fatal(err)
		}
		if group.MemberCount != 1 {
			t.Fatalf("pending users joined group: memberCount=%d", group.MemberCount)
		}
		id, err := repo.InternalIDByPublicID(ctx, group.ID)
		if err != nil {
			t.Fatal(err)
		}
		state, err := repo.GetSyncState(ctx, id)
		if err != nil || len(state.Members) != 1 || state.Members[0].ID != groupPrivacyOwner {
			t.Fatalf("OpenIM state contains pending invitees: %#v, %v", state, err)
		}
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM im_sync_outbox WHERE event_type=$1`, repository.IMEventGroupInvitePending).Scan(&count); err != nil || count != 2 {
			t.Fatalf("durable invitation count=%d, err=%v", count, err)
		}
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT payload FROM im_sync_outbox WHERE event_type=$1`, repository.IMEventGroupCreated).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var payload struct {
			MemberIDs []string `json:"memberIds"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil || len(payload.MemberIDs) != 1 || payload.MemberIDs[0] != groupPrivacyOwner {
			t.Fatalf("creation event exposes pending members: %s, %v", raw, err)
		}
		var token string
		if err := pool.QueryRow(ctx, `SELECT token FROM group_invitations WHERE invitee_id=$1`, groupPrivacyFirst).Scan(&token); err != nil {
			t.Fatal(err)
		}
		inviter, card, err := repo.PendingInvitationCard(ctx, id, token, "")
		if err != nil || inviter != groupPrivacyOwner || card.InviteeID != groupPrivacyFirst || card.MemberCount != 1 {
			t.Fatalf("pending card missing: %s %#v %v", inviter, card, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE group_invitations SET status='accepted' WHERE token=$1`, token); err != nil {
			t.Fatal(err)
		}
		if _, _, err := repo.PendingInvitationCard(ctx, id, token, ""); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("accepted invite still deliverable: %v", err)
		}
	})

	for _, method := range []string{"create", "invite"} {
		t.Run(method+"_personal_setting_overrides_published_default", func(t *testing.T) {
			pool := groupPrivacyPool(t)
			repo := &repository.GroupRepo{DB: pool}
			ctx := context.Background()
			_, err := pool.Exec(ctx, `INSERT INTO app_config_versions(version,data_json,status) VALUES
			  (1,'{"defaultRequireGroupApproval":false}','published'),
			  (2,'{"defaultRequireGroupApproval":true}','draft');
			  INSERT INTO privacy_settings(user_id,require_group_approval) VALUES('22222222-2222-4222-8222-222222222222',true);`)
			if err != nil {
				t.Fatal(err)
			}
			members := []string{groupPrivacyFirst, groupPrivacySecond}
			if method == "invite" {
				members = nil
			}
			group, err := repo.Create(ctx, groupPrivacyOwner, "mixed", members)
			if err != nil {
				t.Fatal(err)
			}
			id, err := repo.InternalIDByPublicID(ctx, group.ID)
			if err != nil {
				t.Fatal(err)
			}
			if method == "invite" {
				result, _, err := repo.InviteMembers(ctx, id, groupPrivacyOwner, []string{groupPrivacyFirst, groupPrivacySecond})
				if err != nil || result.InvitedCount != 1 || result.PendingCount != 1 {
					t.Fatalf("mixed invite result=%#v, err=%v", result, err)
				}
			}
			var direct, pending bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1 AND user_id=$2),
			  EXISTS(SELECT 1 FROM group_invitations WHERE group_id=$1 AND invitee_id=$3 AND status='pending')`,
				id, groupPrivacySecond, groupPrivacyFirst).Scan(&direct, &pending); err != nil || !direct || !pending {
				t.Fatalf("wrong privacy partition: direct=%v pending=%v err=%v", direct, pending, err)
			}
			if _, _, err := repo.InviteMembers(ctx, id, groupPrivacyOwner, []string{groupPrivacyFirst}); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM im_sync_outbox WHERE event_type=$1`, repository.IMEventGroupInvitePending).Scan(&count); err != nil || count != 2 {
				t.Fatalf("two confirmations must enqueue two cards: %d %v", count, err)
			}
		})
	}

	t.Run("each_confirmation_delivers_a_card_for_the_same_invitation", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		ctx := context.Background()
		repo := &repository.GroupRepo{DB: pool}
		group, err := repo.Create(ctx, groupPrivacyOwner, "retry", []string{groupPrivacyFirst})
		if err != nil {
			t.Fatal(err)
		}
		id, err := repo.InternalIDByPublicID(ctx, group.ID)
		if err != nil {
			t.Fatal(err)
		}
		var token string
		if err := pool.QueryRow(ctx, `SELECT token FROM group_invitations WHERE group_id=$1`, id).Scan(&token); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO group_members(group_id,user_id,role) VALUES($1,$2,'admin')`, id, groupPrivacySecond); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES($1,$2)`, groupPrivacySecond, groupPrivacyFirst); err != nil {
			t.Fatal(err)
		}
		confirm := func(inviter string) {
			t.Helper()
			// Duplicate selections within one request still produce only one card.
			result, cards, err := repo.InviteMembers(ctx, id, inviter, []string{groupPrivacyFirst, groupPrivacyFirst})
			if err != nil || result.PendingCount != 1 || len(cards) != 1 || cards[0].Token != token {
				t.Fatalf("invitation not queued with the original token: %#v, %v", result, err)
			}
		}
		// Start with a legacy job that only carried the invitation token.
		if _, err := pool.Exec(ctx, `UPDATE im_sync_outbox SET payload=payload-'inviterId' WHERE event_type=$1`, repository.IMEventGroupInvitePending); err != nil {
			t.Fatal(err)
		}
		confirm(groupPrivacyOwner)
		confirm(groupPrivacySecond)
		assertQueued := func(want int) {
			t.Helper()
			var invites, tasks int
			err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM group_invitations WHERE group_id=$1),
				(SELECT count(*) FROM im_sync_outbox WHERE event_type=$2 AND payload->>'token'=$3)`, id, repository.IMEventGroupInvitePending, token).Scan(&invites, &tasks)
			if err != nil || invites != 1 || tasks != want {
				t.Fatalf("want one invitation and %d delivery jobs; got invites=%d jobs=%d err=%v", want, invites, tasks, err)
			}
		}
		assertQueued(3) // First invite from group creation, then two separate confirmations before delivery.
		var attempts, ownerCards, adminCards atomic.Int32
		var failedOwnerOnce atomic.Bool
		ownerIMID, _ := im.UserIDFromBusinessID(groupPrivacyOwner)
		adminIMID, _ := im.UserIDFromBusinessID(groupPrivacySecond)
		inviteeIMID, _ := im.UserIDFromBusinessID(groupPrivacyFirst)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/auth/get_admin_token":
				_, _ = w.Write([]byte(`{"errCode":0,"data":{"token":"test-admin","expireTimeSeconds":3600}}`))
			case "/msg/send_msg":
				var card struct {
					SendID      string `json:"sendID"`
					RecvID      string `json:"recvID"`
					ContentType int    `json:"contentType"`
					SessionType int    `json:"sessionType"`
					Content     struct {
						Data string `json:"data"`
					} `json:"content"`
				}
				var data struct {
					BusinessKey string `json:"businessKey"`
					Token       string `json:"token"`
				}
				if err := json.NewDecoder(r.Body).Decode(&card); err != nil || card.ContentType != 110 || card.SessionType != 1 || card.RecvID != inviteeIMID || json.Unmarshal([]byte(card.Content.Data), &data) != nil || data.Token != token || data.BusinessKey != "group_invite" {
					t.Error("worker did not send the original C2C invitation to the expected recipient")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				call := attempts.Add(1)
				if card.SendID == ownerIMID && failedOwnerOnce.CompareAndSwap(false, true) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				switch card.SendID {
				case ownerIMID:
					ownerCards.Add(1)
				case adminIMID:
					adminCards.Add(1)
				default:
					t.Errorf("unexpected sender %q", card.SendID)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"errCode": 0, "data": map[string]string{
					"serverMsgID": fmt.Sprintf("server-card-%d", call), "clientMsgID": fmt.Sprintf("client-card-%d", call),
				}})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		if _, err := pool.Exec(ctx, `UPDATE im_sync_outbox SET status='completed' WHERE event_type<>$1`, repository.IMEventGroupInvitePending); err != nil {
			t.Fatal(err)
		}
		worker := &service.IMSyncWorker{
			Outbox: &repository.IMSyncOutboxRepo{DB: pool}, Groups: repo, WorkerID: "invite-test", MaxAttempts: 2,
			Client: im.NewClient(config.OpenIMConfig{APIURL: server.URL, Secret: "test-secret", AdminUser: "imAdmin"}),
		}
		run := func(wantOwner, wantAdmin int32) {
			t.Helper()
			if err := worker.RunOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if ownerCards.Load() != wantOwner || adminCards.Load() != wantAdmin {
				t.Fatalf("wrong successful deliveries: owner=%d admin=%d; want owner=%d admin=%d", ownerCards.Load(), adminCards.Load(), wantOwner, wantAdmin)
			}
		}
		run(1, 1)
		confirm(groupPrivacyOwner)
		assertQueued(4)
		if _, err := pool.Exec(ctx, `UPDATE im_sync_outbox SET next_attempt_at=now() WHERE status='retry'`); err != nil {
			t.Fatal(err)
		}
		run(3, 1)
		run(3, 1)
		var completed int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM im_sync_outbox WHERE event_type=$1 AND status='completed'`, repository.IMEventGroupInvitePending).Scan(&completed); err != nil || completed != 4 || attempts.Load() != 5 {
			t.Fatalf("wrong delivery outcome: completed=%d attempts=%d err=%v", completed, attempts.Load(), err)
		}
		confirm(groupPrivacySecond)
		if _, err := pool.Exec(ctx, `UPDATE group_members SET role='member' WHERE group_id=$1 AND user_id=$2`, id, groupPrivacySecond); err != nil {
			t.Fatal(err)
		}
		run(3, 1) // A queued card must not be sent as an admin who has lost permission.
		if attempts.Load() != 5 {
			t.Fatalf("revoked admin's card reached OpenIM: %d total attempts", attempts.Load())
		}
	})

	t.Run("nonfriend_cannot_be_initial_member", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		ctx := context.Background()
		if _, err := pool.Exec(ctx, `DELETE FROM friendships WHERE friend_id=$1`, groupPrivacySecond); err != nil {
			t.Fatal(err)
		}
		repo := &repository.GroupRepo{DB: pool}
		if _, err := repo.Create(ctx, groupPrivacyOwner, "invalid", []string{groupPrivacyFirst, groupPrivacySecond}); !errors.Is(err, repository.ErrInvalidGroupOperation) {
			t.Fatalf("created group with nonfriend: %v", err)
		}
	})

	t.Run("outbox_failure_rolls_back_entire_creation", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		ctx := context.Background()
		if _, err := pool.Exec(ctx, `ALTER TABLE im_sync_outbox ADD CONSTRAINT reject_invitation CHECK(event_type <> 'group.invite.pending')`); err != nil {
			t.Fatal(err)
		}
		repo := &repository.GroupRepo{DB: pool}
		if _, err := repo.Create(ctx, groupPrivacyOwner, "rollback", []string{groupPrivacyFirst, groupPrivacySecond}); err == nil {
			t.Fatal("expected outbox failure")
		}
		for _, table := range []string{"groups", "group_members", "group_invitations", "im_sync_outbox"} {
			var count int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("creation left %s rows: %d %v", table, count, err)
			}
		}
	})

	t.Run("used_invitation_cannot_rejoin_after_kick", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		var groupID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO groups(name, owner_id, public_id, join_mode)
			VALUES('once','11111111-1111-4111-8111-111111111111','qun_once','open')
			RETURNING id::text`).Scan(&groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO group_members(group_id, user_id, role) VALUES($1::uuid,$2,'owner')`,
			groupID, groupPrivacyOwner); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO group_invitations(group_id, inviter_id, invitee_id, token)
			VALUES($1::uuid,$2,$3,'once-token')`,
			groupID, groupPrivacyOwner, groupPrivacyFirst); err != nil {
			t.Fatal(err)
		}
		joined, err := repo.AcceptInvitation(ctx, groupPrivacyFirst, "once-token")
		if err != nil || joined.NextAction != "joined" {
			t.Fatalf("first accept = %#v, %v", joined, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM group_members WHERE group_id=$1::uuid AND user_id=$2`, groupID, groupPrivacyFirst); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.AcceptInvitation(ctx, groupPrivacyFirst, "once-token"); !errors.Is(err, repository.ErrInvitationUsed) {
			t.Fatalf("kicked member reused invitation: %v", err)
		}
	})

	t.Run("approve_join_request_is_idempotent", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		groupID, requestID := createPendingJoinRequest(t, pool, true)

		if _, err := repo.ApproveJoinRequest(ctx, groupID, groupPrivacyOwner, requestID); err != nil {
			t.Fatalf("first approve failed: %v", err)
		}
		if _, err := repo.ApproveJoinRequest(ctx, groupID, groupPrivacyOwner, requestID); err != nil {
			t.Fatalf("repeated approve must be idempotent: %v", err)
		}

		var member, approved bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid),
			       EXISTS(SELECT 1 FROM group_join_requests WHERE id=$3::uuid AND status='approved')`,
			groupID, groupPrivacyFirst, requestID).Scan(&member, &approved); err != nil {
			t.Fatal(err)
		}
		if !member || !approved {
			t.Fatalf("member=%v approved=%v, want both true", member, approved)
		}
	})

	t.Run("approve_join_request_rolls_back_member_when_request_update_fails", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		groupID, requestID := createPendingJoinRequest(t, pool, true)
		if _, err := pool.Exec(ctx, `
			CREATE FUNCTION reject_approved_request() RETURNS trigger AS $$
			BEGIN
			  IF NEW.status='approved' THEN
			    RAISE EXCEPTION 'approval update blocked';
			  END IF;
			  RETURN NEW;
			END;
			$$ LANGUAGE plpgsql;
			CREATE TRIGGER reject_approved_request_trigger
			BEFORE UPDATE ON group_join_requests
			FOR EACH ROW EXECUTE FUNCTION reject_approved_request();`); err != nil {
			t.Fatal(err)
		}

		if _, err := repo.ApproveJoinRequest(ctx, groupID, groupPrivacyOwner, requestID); err == nil {
			t.Fatal("expected approval update failure")
		}
		var member bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=$1::uuid AND user_id=$2::uuid)`,
			groupID, groupPrivacyFirst).Scan(&member); err != nil {
			t.Fatal(err)
		}
		if member {
			t.Fatal("member write survived a failed approval transaction")
		}
	})

	t.Run("create_join_request_enqueues_owner_notification", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		groupID, _ := createPendingJoinRequest(t, pool, false)

		item, err := repo.CreateJoinRequest(ctx, groupID, groupPrivacyFirst, "申请入群")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM im_sync_outbox
			WHERE event_type=$1 AND aggregate_id=$2::uuid
			  AND payload->>'requestId'=$3`,
			repository.IMEventGroupJoinRequested, groupID, item.ID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("join request notification events=%d, want 1", count)
		}
		notification, err := repo.PendingJoinRequestNotification(ctx, groupID, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if notification.ApplicantID != groupPrivacyFirst || notification.GroupPublicID != "qun_review" ||
			len(notification.RecipientIDs) != 1 || notification.RecipientIDs[0] != groupPrivacyOwner {
			t.Fatalf("unexpected notification: %#v", notification)
		}
	})

	t.Run("pending_join_request_groups_are_scoped_to_managers", func(t *testing.T) {
		pool := groupPrivacyPool(t)
		repo := &repository.GroupRepo{DB: pool}
		ctx := context.Background()
		groupID, _ := createPendingJoinRequest(t, pool, true)

		groups, err := repo.PendingJoinRequestGroups(ctx, groupPrivacyOwner)
		if err != nil {
			t.Fatal(err)
		}
		if len(groups) != 1 || groups[0].GroupID != groupID ||
			groups[0].GroupPublicID != "qun_review" || groups[0].Count != 1 ||
			groups[0].LatestCreatedAt == "" {
			t.Fatalf("unexpected pending groups: %#v", groups)
		}

		other, err := repo.PendingJoinRequestGroups(ctx, groupPrivacyFirst)
		if err != nil {
			t.Fatal(err)
		}
		if len(other) != 0 {
			t.Fatalf("non-manager must not receive pending groups: %#v", other)
		}
	})
}

func createPendingJoinRequest(t *testing.T, pool *pgxpool.Pool, withRequest bool) (string, string) {
	t.Helper()
	ctx := context.Background()
	var groupID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO groups(name, owner_id, public_id, join_mode)
		VALUES('审核群','11111111-1111-4111-8111-111111111111','qun_review','approval')
		RETURNING id::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO group_members(group_id, user_id, role)
		VALUES($1::uuid,$2::uuid,'owner')`, groupID, groupPrivacyOwner); err != nil {
		t.Fatal(err)
	}
	if !withRequest {
		return groupID, ""
	}
	var requestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO group_join_requests(group_id, user_id, remark)
		VALUES($1::uuid,$2::uuid,'申请入群')
		RETURNING id::text`, groupID, groupPrivacyFirst).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	return groupID, requestID
}
