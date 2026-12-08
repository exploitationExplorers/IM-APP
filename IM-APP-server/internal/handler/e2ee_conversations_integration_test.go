package handler

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"im-app-server/internal/im"
	"im-app-server/internal/repository"
	"im-app-server/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestE2EEConversationPolicyRequiresBothDevicesAndCurrentDirectory(t *testing.T) {
	pool, ctx := e2eeTestPool(t, "034_im_message_send_failures.sql", "077_e2ee_key_packages.sql", "078_e2ee_conversation_policies.sql")
	type device struct {
		user, id, session string
		key               *ecdsa.PrivateKey
		public            []byte
	}
	newDevice := func() device {
		t.Helper()
		d := device{user: uuid.NewString(), id: uuid.NewString(), session: uuid.NewString()}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d.key = key
		d.public, err = key.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,phone) VALUES ($1,$2)`, d.user, d.user[:18]); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO auth_sessions(id,user_id,refresh_token_hash,expires_at) VALUES ($1,$2,$3,now()+interval '1 hour')`, d.session, d.user, d.session); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_devices(user_id,device_id,public_key,status) VALUES ($1,$2,$3,'active')`, d.user, d.id, d.public); err != nil {
			t.Fatal(err)
		}
		return d
	}
	alice, bob := newDevice(), newDevice()
	defer pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, alice.user, bob.user)
	if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES ($1,$2),($2,$1)`, alice.user, bob.user); err != nil {
		t.Fatal(err)
	}
	account := func(d device) repository.E2EEDeviceAccount {
		return repository.E2EEDeviceAccount{UserID: d.user, SessionID: d.session}
	}
	sign := func(d device, payload []byte) []byte {
		t.Helper()
		digest := sha256.Sum256(payload)
		r, s, err := ecdsa.Sign(rand.Reader, d.key, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		signature := make([]byte, 64)
		r.FillBytes(signature[:32])
		s.FillBytes(signature[32:])
		return signature
	}
	repo := repository.E2EEConversationRepo{DB: pool}
	audit := &repository.IMAccessRepo{DB: pool}
	gate := NewOpenIMWebhookHandler(audit, &service.IMWebhookAccess{Access: audit}, nil, nil, nil, "local-test", "imAdmin", []string{"127.0.0.1"}, nil)
	gate.E2EEConversations = repo
	router := gin.New()
	router.POST("/hooks/:secret/single", gate.BeforeSingle)
	sender, err := im.UserIDFromBusinessID(alice.user)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := im.UserIDFromBusinessID(bob.user)
	if err != nil {
		t.Fatal(err)
	}
	send := func(contentType int, messageID string, content json.RawMessage, wantCode int) {
		t.Helper()
		body, err := json.Marshal(openIMWebhookMessage{SendID: sender, RecvID: receiver, ClientMsgID: messageID, ContentType: contentType, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/hooks/local-test/single", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var response openIMWebhookResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.NextCode != wantCode {
			t.Fatalf("send webhook: HTTP %d, body %s, want nextCode %d", w.Code, w.Body.String(), wantCode)
		}
	}
	plain := json.RawMessage(`{"content":"ordinary message"}`)
	send(101, uuid.NewString(), plain, 0)
	hashBytes := sha256.Sum256([]byte("MLS group context transcript"))
	hash := hex.EncodeToString(hashBytes[:])
	proposal, err := repo.CreateProposal(ctx, account(alice), repository.E2EEConversationProposalRequest{
		DeviceID: alice.id, PeerUserID: bob.user, TranscriptHash: hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	peerProposal, err := repo.GetProposal(ctx, account(bob), proposal.ID)
	if err != nil || !bytes.Equal(proposal.SigningPayload, peerProposal.SigningPayload) {
		t.Fatalf("peer signing payload differs: err=%v", err)
	}
	if _, exists, err := repo.PolicyForSend(ctx, alice.user, bob.user); err != nil || exists {
		t.Fatalf("policy activated before signatures: exists=%v err=%v", exists, err)
	}
	first, err := repo.SignProposal(ctx, account(alice), proposal.ID, alice.id, sign(alice, proposal.SigningPayload))
	if err != nil || first.Status != "pending" || !first.SignedByMe {
		t.Fatalf("first confirmation = %#v, err=%v", first, err)
	}
	retry, err := repo.SignProposal(ctx, account(alice), proposal.ID, alice.id, sign(alice, proposal.SigningPayload))
	if err != nil || retry.Status != "pending" || !retry.SignedByMe {
		t.Fatalf("idempotent first confirmation = %#v, err=%v", retry, err)
	}
	if _, err := repo.SignProposal(ctx, account(bob), proposal.ID, bob.id, bytes.Repeat([]byte{1}, 64)); err == nil {
		t.Fatal("invalid peer signature accepted")
	}
	second, err := repo.SignProposal(ctx, account(bob), proposal.ID, bob.id, sign(bob, peerProposal.SigningPayload))
	if err != nil || second.Status != "active" || !second.SignedByMe {
		t.Fatalf("second confirmation = %#v, err=%v", second, err)
	}
	policy, exists, err := repo.PolicyForSend(ctx, alice.user, bob.user)
	if err != nil || !exists || policy.TranscriptHash != hash || policy.PolicyRevision != 1 ||
		policy.ConversationID != proposal.ConversationID {
		t.Fatalf("active policy = %#v exists=%v err=%v", policy, exists, err)
	}
	// The activation API is disabled, but the persisted policy must still govern sends.
	blockedID := uuid.NewString()
	send(101, blockedID, plain, 1)
	var failureCode, failureMessage string
	if err := pool.QueryRow(ctx, `SELECT fail_code,fail_message FROM im_message_send_failures WHERE client_msg_id=$1 AND stage='blocked'`, blockedID).Scan(&failureCode, &failureMessage); err != nil {
		t.Fatal(err)
	}
	if failureCode != "e2ee_plaintext_rejected" || failureMessage != "此会话已启用端到端加密，请更新客户端" {
		t.Fatalf("plaintext rejection audit: code=%q message=%q", failureCode, failureMessage)
	}
	messageID := uuid.NewString()
	send(openIMContentCustom, messageID, validE2EEEnvelope(t, policy, messageID), 0)
	wrongPolicy := policy
	wrongPolicy.PolicyRevision++
	send(openIMContentCustom, messageID, validE2EEEnvelope(t, wrongPolicy, messageID), 1)
	if _, err := pool.Exec(ctx, `UPDATE e2ee_devices SET status='revoked' WHERE user_id=$1 AND device_id=$2`, bob.user, bob.id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO e2ee_device_events(user_id,revision,signed_intent,signature) VALUES ($1,1,'{}',decode(repeat('00',64),'hex'))`, bob.user); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := repo.PolicyForSend(ctx, alice.user, bob.user); err == nil || !exists {
		t.Fatalf("revoked device did not invalidate active policy: exists=%v err=%v", exists, err)
	}
	send(openIMContentCustom, messageID, validE2EEEnvelope(t, policy, messageID), 1)
	if _, err := repo.CreateProposal(ctx, account(alice), repository.E2EEConversationProposalRequest{
		DeviceID: alice.id, PeerUserID: bob.user, TranscriptHash: hash,
	}); err == nil {
		t.Fatal("revoked peer remained eligible to create a proposal")
	}
	if _, err := pool.Exec(ctx, `UPDATE e2ee_conversation_proposals SET expires_at=$2 WHERE id=$1`, proposal.ID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestE2EEConversationProposalsExpireWhenDeviceDirectoryChanges(t *testing.T) {
	pool, ctx := e2eeTestPool(t, "077_e2ee_key_packages.sql", "078_e2ee_conversation_policies.sql")
	type device struct {
		user, id, session string
		key               *ecdsa.PrivateKey
		public            []byte
	}
	newDevice := func(user string) device {
		t.Helper()
		d := device{user: user, id: uuid.NewString()}
		if user == "" {
			d.user = uuid.NewString()
			d.session = uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO users(id,phone) VALUES ($1,$2)`, d.user, d.user[:18]); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO auth_sessions(id,user_id,refresh_token_hash,expires_at) VALUES ($1,$2,$3,now()+interval '1 hour')`, d.session, d.user, d.session); err != nil {
				t.Fatal(err)
			}
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d.key = key
		d.public, err = key.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_devices(user_id,device_id,public_key,status) VALUES ($1,$2,$3,'active')`, d.user, d.id, d.public); err != nil {
			t.Fatal(err)
		}
		return d
	}
	alice := newDevice("")
	bob := newDevice("")
	defer pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, alice.user, bob.user)
	if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES ($1,$2),($2,$1)`, alice.user, bob.user); err != nil {
		t.Fatal(err)
	}
	account := func(d device) repository.E2EEDeviceAccount {
		return repository.E2EEDeviceAccount{UserID: d.user, SessionID: d.session}
	}
	sign := func(d device, payload []byte) []byte {
		t.Helper()
		digest := sha256.Sum256(payload)
		r, s, err := ecdsa.Sign(rand.Reader, d.key, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		signature := make([]byte, 64)
		r.FillBytes(signature[:32])
		s.FillBytes(signature[32:])
		return signature
	}
	repo := repository.E2EEConversationRepo{DB: pool}
	newProposal := func(label string) repository.E2EEConversationProposal {
		t.Helper()
		hash := sha256.Sum256([]byte(label))
		proposal, err := repo.CreateProposal(ctx, account(alice), repository.E2EEConversationProposalRequest{
			DeviceID: alice.id, PeerUserID: bob.user, TranscriptHash: hex.EncodeToString(hash[:]),
		})
		if err != nil {
			t.Fatalf("create %s proposal: %v", label, err)
		}
		return proposal
	}
	first := newProposal("first")
	if _, err := repo.SignProposal(ctx, account(alice), first.ID, alice.id, sign(alice, first.SigningPayload)); err != nil {
		t.Fatal(err)
	}
	addBobDevice := func(revision int64) {
		t.Helper()
		newDevice(bob.user)
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_device_events(user_id,revision,signed_intent,signature) VALUES ($1,$2,'{}',decode(repeat('00',64),'hex'))`, bob.user, revision); err != nil {
			t.Fatal(err)
		}
	}
	addBobDevice(1)
	if _, err := repo.SignProposal(ctx, account(alice), first.ID, alice.id, sign(alice, first.SigningPayload)); !errors.Is(err, repository.ErrE2EEConflict) {
		t.Fatalf("sign after directory update = %v, want conflict", err)
	}
	firstAfterChange, err := repo.GetProposal(ctx, account(alice), first.ID)
	if err != nil || firstAfterChange.Status != "expired" {
		t.Fatalf("stale signed proposal = %#v, err=%v", firstAfterChange, err)
	}
	second := newProposal("second")
	addBobDevice(2)
	third := newProposal("third")
	secondAfterChange, err := repo.GetProposal(ctx, account(alice), second.ID)
	if err != nil || secondAfterChange.Status != "expired" {
		t.Fatalf("stale pending proposal = %#v, err=%v", secondAfterChange, err)
	}
	if second.ID == third.ID || third.Status != "pending" {
		t.Fatalf("replacement proposal = %#v", third)
	}
}
