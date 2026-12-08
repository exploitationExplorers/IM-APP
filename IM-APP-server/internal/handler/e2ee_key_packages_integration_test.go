package handler

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestE2EEKeyPackageDirectory(t *testing.T) {
	pool, ctx := e2eeTestPool(t, "077_e2ee_key_packages.sql", "077_e2ee_key_packages.sql")
	const secret = "key-package-test-fixture-jwt-secret"
	type device struct {
		user, id, session, token, fingerprint string
		key                                   *ecdsa.PrivateKey
		pin                                   [32]byte
	}
	newDevice := func() device {
		t.Helper()
		d := device{user: uuid.NewString(), id: uuid.NewString(), session: uuid.NewString()}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d.key = key
		public, err := key.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		d.pin = sha256.Sum256(public)
		d.fingerprint = hex.EncodeToString(d.pin[:])
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,phone) VALUES ($1,$2)`, d.user, d.user[:18]); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO auth_sessions(id,user_id,refresh_token_hash,expires_at) VALUES ($1,$2,$3,now()+interval '1 hour')`, d.session, d.user, d.session); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO e2ee_devices(user_id,device_id,public_key,status) VALUES ($1,$2,$3,'active')`, d.user, d.id, public); err != nil {
			t.Fatal(err)
		}
		d.token, err = middleware.IssueSessionToken(secret, d.user, d.session, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	alice, bob, carol := newDevice(), newDevice(), newDevice()
	defer pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2,$3)`, alice.user, bob.user, carol.user)
	router := gin.New()
	users := repository.UserRepo{DB: pool}
	auth := router.Group("/api/v1", middleware.AuthRequired(secret), middleware.ActiveCredential(users.ActiveCredential), middleware.NoStore())
	RegisterE2EEKeyPackageRoutes(auth, repository.NewE2EEDeviceRepo(pool, secret), func(context.Context) (E2EEPilotKeys, error) {
		return map[string][32]byte{alice.user: alice.pin, bob.user: bob.pin, carol.user: carol.pin}, nil
	}, nil)
	const route = "/api/v1/e2ee/key-packages/"
	post := func(action, token string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, route+action, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	status := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("HTTP %d want %d: %s", w.Code, want, w.Body)
		}
	}
	sign := func(d device, fields ...string) []byte {
		t.Helper()
		payload, _ := json.Marshal(fields)
		digest := sha256.Sum256(payload)
		r, s, err := ecdsa.Sign(rand.Reader, d.key, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		proof := make([]byte, 64)
		r.FillBytes(proof[:32])
		s.FillBytes(proof[32:])
		return proof
	}
	upload := func(dev device, wire []byte, expiry int64) repository.E2EEPackageUpload {
		digest := sha256.Sum256(wire)
		return repository.E2EEPackageUpload{DeviceID: dev.id, Package: wire, ExpiresAt: expiry,
			Signature: sign(dev, "im-app:e2ee:mls-package-upload:v1", dev.user, dev.id, hex.EncodeToString(digest[:]), strconv.FormatInt(expiry, 10))}
	}
	claim := func(dev, peer device, id string) repository.E2EEPackageClaim {
		end := time.Now().Add(time.Minute).Unix()
		return repository.E2EEPackageClaim{DeviceID: dev.id, PeerUserID: peer.user, PeerDeviceID: peer.id, PeerKeyFingerprint: peer.fingerprint, RequestID: id, ProofExpiresAt: end,
			Signature: sign(dev, "im-app:e2ee:mls-package-claim:v1", dev.user, dev.session, dev.id, peer.user, peer.id, peer.fingerprint, id, strconv.FormatInt(end, 10))}
	}
	expiresAt := time.Now().Add(time.Hour).Unix()
	fixture := []byte("opaque test package")
	var send, receive func(map[string]any) map[string]string
	if probe := os.Getenv("E2EE_OPENMLS_TEST_PROBE"); probe != "" {
		_, send = openMLSDevice(t, ctx, probe, alice.user+":"+alice.id)
		fixture, receive = openMLSDevice(t, ctx, probe, bob.user+":"+bob.id)
	}
	pub := upload(bob, fixture, expiresAt)
	invalid := pub
	invalid.Package = []byte("changed after signing")
	status(post("upload", bob.token, invalid), 403)
	status(post("upload", bob.token, upload(bob, fixture, time.Now().Add(-time.Second).Unix())), 400)
	status(post("upload", bob.token, pub), 200)
	status(post("upload", bob.token, pub), 200)
	status(post("upload", carol.token, upload(carol, fixture, expiresAt)), 409)
	status(post("upload", bob.token, upload(bob, fixture, expiresAt+1)), 409)
	request := claim(alice, bob, uuid.NewString())
	status(post("claim", alice.token, request), 403)
	if _, err := pool.Exec(ctx, `INSERT INTO friendships(user_id,friend_id) VALUES ($1,$2),($2,$1),($1,$3),($3,$1)`, alice.user, bob.user, carol.user); err != nil {
		t.Fatal(err)
	}
	status(post("claim", carol.token, request), 403)
	wrongPin := bob
	wrongPin.fingerprint = carol.fingerprint
	status(post("claim", alice.token, claim(alice, wrongPin, uuid.NewString())), 403)
	if _, err := pool.Exec(ctx, `INSERT INTO user_blocks(user_id,blocked_id) VALUES ($1,$2)`, alice.user, bob.user); err != nil {
		t.Fatal(err)
	}
	status(post("claim", alice.token, request), 403)
	if _, err := pool.Exec(ctx, `DELETE FROM user_blocks WHERE user_id=$1 AND blocked_id=$2`, alice.user, bob.user); err != nil {
		t.Fatal(err)
	}
	unauthorizedSession := alice
	unauthorizedSession.session = uuid.NewString()
	status(post("claim", alice.token, claim(unauthorizedSession, bob, request.RequestID)), 403)

	type attempt struct {
		request  repository.E2EEPackageClaim
		response *httptest.ResponseRecorder
	}
	start := make(chan struct{})
	results := make(chan attempt, 2)
	for _, candidate := range []repository.E2EEPackageClaim{request, claim(alice, bob, uuid.NewString())} {
		go func() { <-start; results <- attempt{candidate, post("claim", alice.token, candidate)} }()
	}
	close(start)
	one, two := <-results, <-results
	if two.response.Code == 200 {
		one, two = two, one
	}
	status(one.response, 200)
	status(two.response, 409)
	var claimed struct{ Data repository.E2EEClaimedPackage }
	if err := json.Unmarshal(one.response.Body.Bytes(), &claimed); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(claimed.Data.Package, fixture) || !bytes.Equal(claimed.Data.Signature, pub.Signature) || claimed.Data.UserID != bob.user || claimed.Data.DeviceID != bob.id {
		t.Fatalf("incorrect package binding: %+v", claimed.Data)
	}
	retry := post("claim", alice.token, one.request)
	status(retry, 200)
	if !bytes.Equal(retry.Body.Bytes(), one.response.Body.Bytes()) {
		t.Fatal("idempotent claim changed response")
	}
	status(post("claim", alice.token, claim(alice, carol, one.request.RequestID)), 409)
	status(post("upload", bob.token, pub), 200)
	status(post("claim", alice.token, two.request), 409)

	for n := byte(0); n < 8; n++ {
		status(post("upload", bob.token, upload(bob, []byte{'p', n}, expiresAt)), 200)
	}
	status(post("upload", bob.token, upload(bob, []byte("over inventory limit"), expiresAt)), 429)
	status(post("claim", alice.token, two.request), 200)
	status(post("claim", alice.token, claim(alice, bob, uuid.NewString())), 429)
	if receive != nil {
		wireHash := sha256.Sum256(claimed.Data.Package)
		binding, _ := json.Marshal([]string{"im-app:e2ee:mls-package-upload:v1", bob.user, bob.id,
			hex.EncodeToString(wireHash[:]), strconv.FormatInt(claimed.Data.ExpiresAt, 10)})
		verifiedKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), claimed.Data.DeviceKey)
		digest := sha256.Sum256(binding)
		proof := claimed.Data.Signature
		if err != nil || sha256.Sum256(claimed.Data.DeviceKey) != bob.pin ||
			!ecdsa.Verify(verifiedKey, digest[:], new(big.Int).SetBytes(proof[:32]), new(big.Int).SetBytes(proof[32:])) {
			t.Fatal("claim did not preserve the verified device binding")
		}
		const policyHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		create := map[string]any{"action": "create", "conversation": "pilot-chat", "key_package": base64.StdEncoding.EncodeToString(claimed.Data.Package),
			"peer_identity": carol.user + ":" + carol.id, "expires_at": claimed.Data.ExpiresAt, "transcript_hash": policyHash, "policy_revision": 1}
		if invalid := send(create); invalid["error"] != "unexpected KeyPackage device identity" {
			t.Fatalf("wrong MLS peer identity was not rejected: %v", invalid)
		}
		create["peer_identity"] = bob.user + ":" + bob.id
		create["expires_at"] = time.Now().Add(365 * 24 * time.Hour).Unix()
		if invalid := send(create); invalid["error"] != "device binding outlives MLS KeyPackage" {
			t.Fatalf("invalid binding lifetime was not rejected: %v", invalid)
		}
		create["expires_at"] = time.Now().Add(-time.Minute).Unix()
		if invalid := send(create); invalid["error"] != "device binding expired" {
			t.Fatalf("expired device binding was not rejected: %v", invalid)
		}
		create["expires_at"] = claimed.Data.ExpiresAt
		created := send(create)
		joined := receive(map[string]any{"action": "join", "conversation": "pilot-chat", "welcome": created["welcome"], "group_id": created["group_id"], "peer_identity": alice.user + ":" + alice.id, "transcript_hash": policyHash, "policy_revision": 1})
		if joined["error"] != "" {
			t.Fatalf("recipient could not join: %s", joined["error"])
		}
		const text = "设备目录密文联调"
		cipher := send(map[string]any{"action": "send", "conversation": "pilot-chat", "message": "1", "text": text, "transcript_hash": policyHash, "policy_revision": 1})["ciphertext"]
		if invalid := send(map[string]any{"action": "send", "conversation": "pilot-chat", "message": "2", "text": "不应使用旧群组", "transcript_hash": strings.Repeat("b", 64), "policy_revision": 2}); invalid["error"] != "MLS group is bound to a different policy" {
			t.Fatalf("old MLS group accepted a new policy: %v", invalid)
		}
		actual := receive(map[string]any{"action": "receive", "conversation": "pilot-chat", "message": "1", "sender": alice.user + ":" + alice.id, "ciphertext": cipher, "transcript_hash": policyHash, "policy_revision": 1})["text"]
		if actual != text {
			t.Fatalf("decrypted %q", actual)
		}
		t.Log("OpenMLS accepted the claimed KeyPackage and decrypted the pilot message")
	}
	// Exercise both active-device gates and the claimant-deletion FK without relying on a stale receipt.
	if _, err := pool.Exec(ctx, `UPDATE e2ee_devices SET status='revoked' WHERE user_id=$1`, bob.user); err != nil {
		t.Fatal(err)
	}
	status(post("claim", alice.token, one.request), 403)
	status(post("upload", bob.token, pub), 403)
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, alice.user); err != nil {
		t.Fatal(err)
	}
	var preserved int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM e2ee_key_packages WHERE user_id=$1 AND claimed_at IS NOT NULL AND claimant_user_id IS NULL AND claimant_device_id IS NULL`, bob.user).Scan(&preserved); err != nil || preserved != 2 {
		t.Fatalf("deleted claimant packets: %d, %v", preserved, err)
	}
}

func openMLSDevice(t *testing.T, ctx context.Context, binary, identity string) ([]byte, func(map[string]any) map[string]string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, binary, identity)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	read := json.NewDecoder(output)
	write := json.NewEncoder(input)
	var hello map[string]string
	if err := read.Decode(&hello); err != nil {
		t.Fatal(err)
	}
	wire, err := base64.StdEncoding.DecodeString(hello["key_package"])
	if err != nil || len(wire) == 0 {
		t.Fatalf("invalid probe key package: %v", err)
	}
	return wire, func(command map[string]any) map[string]string {
		t.Helper()
		if err := write.Encode(command); err != nil {
			t.Fatal(err)
		}
		var value map[string]string
		if err := read.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
}
