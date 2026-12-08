package handler

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"im-app-server/internal/db"
	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestE2EEDeviceRoutesDisabled(t *testing.T) {
	router := gin.New()
	RegisterE2EEDeviceRoutes(router.Group("/api/v1"), repository.E2EEDeviceRepo{}, nil, nil)
	if len(router.Routes()) != 0 {
		t.Fatalf("device routes exposed while disabled: %v", router.Routes())
	}
}

func e2eeTestPool(t *testing.T, migrations ...string) (*pgxpool.Pool, context.Context) {
	t.Helper()
	dsn := os.Getenv("E2EE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set E2EE_TEST_DATABASE_URL to an isolated im_e2ee_test database on a local socket")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "im_e2ee_test" || !filepath.IsAbs(cfg.ConnConfig.Host) || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("expected an isolated im_e2ee_test database on a local socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, migration := range append([]string{"001_init.sql", "002_public_id.sql", "004_auth.sql", "025_user_restrictions.sql", "075_admin_password_reset.sql", "076_e2ee_devices.sql"}, migrations...) {
		if err := db.RunMigrations(ctx, pool, filepath.Join("..", "..", "migrations", migration)); err != nil {
			t.Fatalf("%s: %v", migration, err)
		}
	}
	return pool, ctx
}

func TestE2EEDeviceDirectory(t *testing.T) {
	pool, ctx := e2eeTestPool(t, "076_e2ee_devices.sql")
	owner, other, ordinary := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, user := range []string{owner, other, ordinary} {
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,phone) VALUES ($1,$2)`, user, strings.ReplaceAll(user, "-", "")[:18]); err != nil {
			t.Fatal(err)
		}
	}
	keypair := func() (*ecdsa.PrivateKey, []byte) {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		public, err := key.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return key, public
	}
	first, firstPub := keypair()
	second, secondPub := keypair()
	secret := "test-only-device-api-secret"
	token := func(user, version string) string {
		t.Helper()
		session := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO auth_sessions (id,user_id,refresh_token_hash,expires_at) VALUES ($1,$2,$3,now()+interval '1 hour')`, session, user, session); err != nil {
			t.Fatal(err)
		}
		value, err := middleware.IssueCredentialToken(secret, user, session, version, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ownerToken, otherToken, ordinaryToken := token(owner, ""), token(other, ""), token(ordinary, "")
	router := gin.New()
	users := repository.UserRepo{DB: pool}
	auth := router.Group("/api/v1", middleware.AuthRequired(secret), middleware.ActiveCredential(users.ActiveCredential), middleware.NoStore())
	RegisterE2EEDeviceRoutes(auth, repository.NewE2EEDeviceRepo(pool, secret), func(context.Context) (E2EEPilotKeys, error) {
		return map[string][32]byte{owner: sha256.Sum256(firstPub), other: sha256.Sum256(secondPub)}, nil
	}, nil)
	const path = "/api/v1/e2ee/devices"
	request := func(method, route, token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path+route, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	encode := func(data any) []byte {
		t.Helper()
		value, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	assertStatus := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("HTTP %d, want %d; %s", w.Code, want, w.Body)
		}
	}
	prepare := func(req repository.E2EEDeviceRequest, bearer string, want int) repository.E2EEDeviceChallenge {
		t.Helper()
		w := request(http.MethodPost, "/challenges", bearer, encode(req))
		assertStatus(w, want)
		var result struct {
			Data repository.E2EEDeviceChallenge
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	signed := func(ch repository.E2EEDeviceChallenge, key *ecdsa.PrivateKey) []byte {
		t.Helper()
		hash := sha256.Sum256(ch.Payload)
		r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		return encode(map[string]any{"challengeToken": ch.Token, "signature": sig})
	}
	list := func(bearer, query string) repository.E2EEDeviceDirectory {
		t.Helper()
		w := request(http.MethodGet, query, bearer, nil)
		assertStatus(w, http.StatusOK)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("directory cached: %v", w.Header())
		}
		var result struct {
			Data repository.E2EEDeviceDirectory
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	assertStatus(request(http.MethodGet, "", "", nil), http.StatusUnauthorized)
	assertStatus(request(http.MethodGet, "", ordinaryToken, nil), http.StatusNotFound)
	assertStatus(request(http.MethodGet, "?userId="+other, ownerToken, nil), http.StatusBadRequest)
	assertStatus(request(http.MethodPost, "/challenges", ownerToken, []byte(`{"action":"register","extra":1}`)), http.StatusBadRequest)
	firstID, secondID := uuid.NewString(), uuid.NewString()
	firstReq := repository.E2EEDeviceRequest{Action: "register", DeviceID: firstID, PublicKey: firstPub}
	secondReq := repository.E2EEDeviceRequest{Action: "register", DeviceID: secondID, PublicKey: secondPub}
	prepare(secondReq, ownerToken, http.StatusForbidden)
	ch := prepare(firstReq, ownerToken, http.StatusOK)
	alternate := firstReq
	alternate.DeviceID = uuid.NewString()
	ch2 := prepare(alternate, ownerToken, http.StatusOK)
	proof := signed(ch, first)
	assertStatus(request(http.MethodPost, "/register", otherToken, proof), http.StatusConflict)
	otherSession := token(owner, "")
	assertStatus(request(http.MethodPost, "/register", otherSession, proof), http.StatusConflict)
	claims, err := middleware.ParseToken(secret, otherSession)
	if err != nil {
		t.Fatal(err)
	}
	sessionChallenge := prepare(firstReq, otherSession, 200)
	if _, err := pool.Exec(ctx, `UPDATE auth_sessions SET revoked_at=now() WHERE id=$1`, claims.ID); err != nil {
		t.Fatal(err)
	}
	assertStatus(request(http.MethodPost, "/register", otherSession, signed(sessionChallenge, first)), http.StatusUnauthorized)
	assertStatus(request(http.MethodGet, "", otherSession, nil), http.StatusUnauthorized)
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, proof), http.StatusBadRequest)
	assertStatus(request(http.MethodPost, "/register", ownerToken, signed(ch, second)), http.StatusForbidden)

	start := make(chan struct{})
	statuses := make(chan int, 2)
	for _, body := range [][]byte{proof, signed(ch2, first)} {
		go func() {
			<-start
			statuses <- request(http.MethodPost, "/register", ownerToken, body).Code
		}()
	}
	close(start)
	a, b := <-statuses, <-statuses
	if !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatalf("concurrent first enrollments returned %d and %d", a, b)
	}
	assertStatus(request(http.MethodPost, "/register", ownerToken, proof), http.StatusConflict)
	initial := list(ownerToken, "")
	if initial.Revision != 1 || len(initial.Devices) != 1 || initial.Devices[0].Status != "active" {
		t.Fatalf("wrong bootstrap state: %+v", initial)
	}
	if directory := list(otherToken, ""); directory.Revision != 0 || len(directory.Devices) != 0 {
		t.Fatalf("cross-account directory: %+v", directory)
	}
	trusted := initial.Devices[0].ID
	ch = prepare(secondReq, ownerToken, 200)
	assertStatus(request(http.MethodPost, "/register", ownerToken, signed(ch, second)), 200)
	pending := list(ownerToken, "")
	pendingCount := 0
	for _, device := range pending.Devices {
		if device.ID == secondID && device.Status == "pending" {
			pendingCount++
		}
	}
	if pending.Revision != 2 || pendingCount != 1 {
		t.Fatalf("new device became trusted without approval: %+v", pending)
	}
	approve := repository.E2EEDeviceRequest{Action: "authorize", DeviceID: secondID, ActorDeviceID: trusted}
	selfApprove := approve
	selfApprove.ActorDeviceID = secondID
	prepare(selfApprove, ownerToken, 403)
	ch = prepare(approve, ownerToken, 200)
	var facts map[string]any
	if err := json.Unmarshal(ch.Payload, &facts); err != nil {
		t.Fatal(err)
	}
	facts["expiresAt"] = time.Now().Add(-time.Minute).UTC()
	ch.Payload = encode(facts)
	claims, err = middleware.ParseToken(secret, ownerToken)
	if err != nil {
		t.Fatal(err)
	}
	// Issue an otherwise authentic payload with an elapsed expiry rather than sleeping.
	keyMAC := hmac.New(sha256.New, []byte(secret))
	keyMAC.Write([]byte("im-app:e2ee:device-challenge-key:v1"))
	challengeMAC := hmac.New(sha256.New, keyMAC.Sum(nil))
	challengeMAC.Write([]byte(claims.ID + "::"))
	challengeMAC.Write(ch.Payload)
	ch.Token = append(challengeMAC.Sum(nil), ch.Payload...)
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, signed(ch, first)), 409)
	ch = prepare(approve, ownerToken, 200)
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, signed(ch, second)), 403)
	credential := uuid.NewString()
	if _, err := pool.Exec(ctx, `UPDATE users SET credential_version=$2 WHERE id=$1`, owner, credential); err != nil {
		t.Fatal(err)
	}
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, signed(ch, first)), 401)
	ownerToken = token(owner, credential)
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, signed(ch, first)), 409)
	ch = prepare(approve, ownerToken, 200)
	assertStatus(request(http.MethodPost, "/authorize", ownerToken, signed(ch, first)), 200)

	revoke := repository.E2EEDeviceRequest{Action: "revoke", DeviceID: trusted, ActorDeviceID: secondID}
	otherSession = token(owner, credential)
	_, unusedKey := keypair()
	for range 13 {
		prepare(repository.E2EEDeviceRequest{Action: "register", DeviceID: uuid.NewString(), PublicKey: unusedKey}, otherSession, 200)
	}
	ch = prepare(revoke, ownerToken, 200)
	assertStatus(request(http.MethodPost, "/revoke", ownerToken, signed(ch, second)), 200)
	revoke.DeviceID, revoke.ActorDeviceID = secondID, trusted
	prepare(revoke, ownerToken, 403)
	if remaining := list(ownerToken, ""); remaining.Revision != 4 || len(remaining.Devices) != 1 || remaining.Devices[0].ID != secondID || remaining.Devices[0].Status != "active" {
		t.Fatalf("wrong revocation state: %+v", remaining)
	}
	if device := list(ownerToken, "?deviceId="+trusted); device.Revision != 4 || len(device.Devices) != 1 || device.Devices[0].ID != trusted || device.Devices[0].Status != "revoked" {
		t.Fatalf("wrong device status: %+v", device)
	}
	if directory := list(otherToken, "?deviceId="+trusted); len(directory.Devices) != 0 {
		t.Fatalf("found device from another account: %+v", directory)
	}
	assertStatus(request(http.MethodGet, "?deviceId="+trusted+"&deviceId="+secondID, ownerToken, nil), http.StatusBadRequest)
	revoke.ActorDeviceID = secondID
	ch = prepare(revoke, ownerToken, 200)
	assertStatus(request(http.MethodPost, "/revoke", ownerToken, signed(ch, second)), 200)
	prepare(firstReq, ownerToken, 403)
	if remaining := list(ownerToken, ""); remaining.Revision != 5 || len(remaining.Devices) != 0 {
		t.Fatalf("wrong locked directory state: %+v", remaining)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner); err != nil {
		t.Fatal(err)
	}
	var surviving int
	if err := pool.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM e2ee_devices WHERE user_id=$1) +
		(SELECT COUNT(*) FROM e2ee_device_events WHERE user_id=$1)`, owner).Scan(&surviving); err != nil || surviving != 0 {
		t.Fatalf("account deletion left %d device rows: %v", surviving, err)
	}
}

func TestE2EEPeerDeviceDirectory(t *testing.T) {
	pool, ctx := e2eeTestPool(t)
	const secret = "peer-device-test-fixture-jwt-secret"
	owner, peerID, ordinary := uuid.NewString(), uuid.NewString(), uuid.NewString()
	users := []string{owner, peerID, ordinary}
	tokens := make(map[string]string, len(users))
	for _, userID := range users {
		phone := strings.ReplaceAll(userID, "-", "")[:18]
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,phone) VALUES($1,$2)`, userID, phone); err != nil {
			t.Fatal(err)
		}
		sessionID := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO auth_sessions(id,user_id,refresh_token_hash,expires_at) VALUES($1,$2,$3,now()+interval '1 hour')`, sessionID, userID, sessionID); err != nil {
			t.Fatal(err)
		}
		token, err := middleware.IssueCredentialToken(secret, userID, sessionID, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		tokens[userID] = token
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2,$3)`, owner, peerID, ordinary)

	activeKey := append([]byte{4}, bytes.Repeat([]byte{1}, 64)...)
	pendingKey := append([]byte{4}, bytes.Repeat([]byte{2}, 64)...)
	revokedKey := append([]byte{4}, bytes.Repeat([]byte{3}, 64)...)
	activeDevice, pendingDevice, revokedDevice := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, item := range []struct {
		deviceID string
		key      []byte
		status   string
	}{{activeDevice, activeKey, "active"}, {pendingDevice, pendingKey, "pending"}, {revokedDevice, revokedKey, "revoked"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_devices(user_id,device_id,public_key,status) VALUES($1,$2,$3,$4)`, peerID, item.deviceID, item.key, item.status); err != nil {
			t.Fatal(err)
		}
	}
	for revision := int64(1); revision <= 3; revision++ {
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_device_events(user_id,revision,signed_intent,signature) VALUES($1,$2,$3,$4)`, peerID, revision, []byte(`{"revision":1}`), bytes.Repeat([]byte{1}, 64)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES($1,$2),($2,$1)`, owner, peerID); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	userRepo := repository.UserRepo{DB: pool}
	auth := router.Group("/api/v1", middleware.AuthRequired(secret), middleware.ActiveCredential(userRepo.ActiveCredential), middleware.NoStore())
	ownerPin, peerPin := sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("peer"))
	RegisterE2EEDeviceRoutes(auth, repository.NewE2EEDeviceRepo(pool, secret), func(context.Context) (E2EEPilotKeys, error) {
		return map[string][32]byte{owner: ownerPin, peerID: peerPin}, nil
	}, nil)
	request := func(query, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/e2ee/peer-devices"+query, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	response := request("?userId="+peerID, tokens[owner])
	if response.Code != http.StatusOK {
		t.Fatalf("HTTP %d, want 200: %s", response.Code, response.Body)
	}
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("directory cache policy = %q", response.Header().Get("Cache-Control"))
	}
	var result struct {
		Data repository.E2EEPeerDeviceDirectory `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(activeKey)
	if result.Data.PeerUserID != peerID || result.Data.Revision != 3 || len(result.Data.Devices) != 1 ||
		result.Data.Devices[0].ID != activeDevice || result.Data.Devices[0].Status != "active" ||
		!bytes.Equal(result.Data.Devices[0].PublicKey, activeKey) || result.Data.Devices[0].Fingerprint != fmt.Sprintf("%x", fingerprint[:]) {
		t.Fatalf("peer directory leaked or omitted devices: %+v", result.Data)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET canceled_at=now() WHERE id=$1`, peerID); err != nil {
		t.Fatal(err)
	}
	if got := request("?userId="+peerID, tokens[owner]).Code; got != http.StatusNotFound {
		t.Fatalf("canceled peer returned %d, want 404", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET canceled_at=NULL WHERE id=$1`, peerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_restrictions(user_id,type,banned,until) VALUES($1,'login',true,NULL)`, peerID); err != nil {
		t.Fatal(err)
	}
	if got := request("?userId="+peerID, tokens[owner]).Code; got != http.StatusNotFound {
		t.Fatalf("login-banned peer returned %d, want 404", got)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM user_restrictions WHERE user_id=$1 AND type='login'`, peerID); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "?userId=" + peerID + "&extra=1", "?userId=%", "?userId=not-a-uuid"} {
		if got := request(query, tokens[owner]).Code; got != http.StatusBadRequest {
			t.Fatalf("query %q returned %d, want 400", query, got)
		}
	}
	if got := request("?userId="+ordinary, tokens[owner]).Code; got != http.StatusNotFound {
		t.Fatalf("non-pilot peer returned %d, want 404", got)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM friendships WHERE user_id=$1 AND friend_id=$2`, peerID, owner); err != nil {
		t.Fatal(err)
	}
	if got := request("?userId="+peerID, tokens[owner]).Code; got != http.StatusNotFound {
		t.Fatalf("one-way friendship returned %d, want 404", got)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES($1,$2)`, peerID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_blocks(user_id,blocked_id) VALUES($1,$2)`, peerID, owner); err != nil {
		t.Fatal(err)
	}
	if got := request("?userId="+peerID, tokens[owner]).Code; got != http.StatusNotFound {
		t.Fatalf("blocked friendship returned %d, want 404", got)
	}
}
