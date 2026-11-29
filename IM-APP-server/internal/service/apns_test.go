package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

const apnsTestAccountA = "11111111-1111-4111-8111-111111111111"
const apnsTestAccountB = "22222222-2222-4222-8222-222222222222"
const apnsTestIMB = "22222222222242228222222222222222"

var apnsTestToken = strings.Repeat("ab", 32)

type apnsRoundTrip func(*http.Request) (*http.Response, error)

func (f apnsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testAPNsProvider(t *testing.T) *APNsService {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := NewAPNsService(APNsConfig{KeyPath: path, KeyID: "1234567890", TeamID: "ABCDEFGHIJ", Topic: "com.example.test", Environment: "sandbox"}, redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}))
	if err != nil {
		t.Fatal(err)
	}
	p.Policy = func(context.Context, string, PushMessage) (bool, error) { return true, nil }
	return p
}
func testAPNsRedis(t *testing.T) *redis.Client {
	t.Helper()
	binary := os.Getenv("IM_APNS_TEST_REDIS_SERVER")
	if binary == "" {
		var err error
		binary, err = exec.LookPath("redis-server")
		if err != nil {
			t.Skip("isolated Redis integration requires redis-server or IM_APNS_TEST_REDIS_SERVER")
		}
	}
	directory, err := os.MkdirTemp("/private/tmp", "apns-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	socket := filepath.Join(directory, "redis.sock")
	command := exec.Command(binary, "--port", "0", "--unixsocket", socket, "--unixsocketperm", "700", "--save", "", "--appendonly", "no", "--dir", directory)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket})
	t.Cleanup(func() { _ = client.Close(); _ = command.Process.Kill(); _ = command.Wait() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		if client.Ping(ctx).Err() == nil {
			return client
		}
		select {
		case <-ctx.Done():
			t.Fatal("isolated Redis did not become ready")
		case <-timer.C:
		}
	}
}
func apnsTestMessage() PushMessage {
	return PushMessage{ClientMsgID: "test-message", SenderOpenIMID: "11111111111141118111111111111111", RecvOpenIMIDs: []string{apnsTestIMB}, ConversationID: "si_11111111111141118111111111111111_" + apnsTestIMB, ContentType: 101}
}

func TestAPNsHTTP2HeadersJWTAndPrivatePayload(t *testing.T) {
	p := testAPNsProvider(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Error("provider did not use HTTP/2")
		}
		if r.Header.Get("apns-topic") != p.config.Topic || r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-priority") != "10" {
			t.Error("missing APNs headers")
		}
		encoded := strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")
		token, err := jwt.Parse(encoded, func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodES256 {
				t.Error("wrong signing algorithm")
			}
			return &p.key.PublicKey, nil
		}, jwt.WithIssuer(p.config.TeamID), jwt.WithIssuedAt())
		if err != nil || !token.Valid || token.Header["kid"] != p.config.KeyID {
			t.Error("invalid provider JWT")
		}
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		var route map[string]string
		_ = json.Unmarshal(payload["im"], &route)
		if route["accountID"] != apnsTestAccountB || route["conversationID"] != apnsTestMessage().ConversationID {
			t.Error("wrong account route")
		}
		if strings.Contains(string(payload["aps"]), "private secret text") {
			t.Error("chat text leaked")
		}
		w.WriteHeader(200)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	local := server.Client().Transport
	p.http = &http.Client{Transport: apnsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.sandbox.push.apple.com" || r.URL.Path != "/3/device/"+apnsTestToken {
			t.Error("incorrect Apple destination")
		}
		clone := r.Clone(r.Context())
		copied := *r.URL
		clone.URL = &copied
		clone.URL.Scheme = "https"
		clone.URL.Host = strings.TrimPrefix(server.URL, "https://")
		return local.RoundTrip(clone)
	})}
	message := apnsTestMessage()
	message.Snippet = "private secret text"
	if _, err := p.send(context.Background(), APNsRegistration{DeviceToken: apnsTestToken}, message, apnsTestAccountB); err != nil {
		t.Fatal(err)
	}
	first, err := p.providerToken()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := p.providerToken()
	if first != second {
		t.Error("JWT should be cached, not rotated on each send")
	}
}
func TestAPNsOwnershipMoveAndStaleInvalidation(t *testing.T) {
	p := testAPNsProvider(t)
	p.redis = testAPNsRedis(t)
	ctx := context.Background()
	record := APNsRegistration{DeviceToken: apnsTestToken, Environment: "sandbox", Enabled: true}
	if err := p.Register(ctx, apnsTestAccountA, record); err != nil {
		t.Fatal(err)
	}
	if err := p.Register(ctx, apnsTestAccountB, record); err != nil {
		t.Fatal(err)
	}
	if n := p.redis.HLen(ctx, apnsUsers+apnsTestAccountA).Val(); n != 0 {
		t.Fatal("token retained by previous account")
	}
	if err := p.Unregister(ctx, apnsTestAccountA, apnsTestToken, "sandbox"); err != nil {
		t.Fatal(err)
	}
	id := apnsTokenID(p.config.Topic+":sandbox", apnsTestToken)
	before := p.redis.HGet(ctx, apnsUsers+apnsTestAccountB, id).Val()
	if err := p.Register(ctx, apnsTestAccountB, record); err != nil {
		t.Fatal(err)
	}
	if err := p.remove(ctx, apnsTestAccountB, id, before); err != nil {
		t.Fatal(err)
	}
	if n := p.redis.HLen(ctx, apnsUsers+apnsTestAccountB).Val(); n != 1 {
		t.Fatal("stale APNs rejection removed new registration")
	}
	record.Environment = "production"
	if err := p.Register(ctx, apnsTestAccountB, record); err != ErrInvalidAPNsRegistration {
		t.Fatal("accepted wrong APNs environment")
	}
}
func TestAPNsDedupMuteAndExplicitRetry(t *testing.T) {
	p := testAPNsProvider(t)
	p.redis = testAPNsRedis(t)
	ctx := context.Background()
	if err := p.Register(ctx, apnsTestAccountB, APNsRegistration{DeviceToken: apnsTestToken, Environment: "sandbox", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	status := 503
	p.http = &http.Client{Transport: apnsRoundTrip(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("upstream unavailable"))}, nil
	})}
	message := apnsTestMessage()
	p.Policy = func(context.Context, string, PushMessage) (bool, error) { return false, nil }
	if err := p.deliver(ctx, message); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("muted recipient received APNs")
	}
	p.Policy = func(_ context.Context, user string, _ PushMessage) (bool, error) {
		if user != apnsTestAccountB {
			t.Error("OpenIM recipient was not mapped to business account")
		}
		return true, nil
	}
	if err := p.deliver(ctx, message); err == nil {
		t.Fatal("503 must remain retryable")
	}
	status = 200
	if err := p.deliver(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := p.deliver(ctx, message); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d, want failed attempt + one success", calls.Load())
	}
}
func TestAPNsQueueRecoversPendingAfterRestart(t *testing.T) {
	p := testAPNsProvider(t)
	p.redis = testAPNsRedis(t)
	ctx := context.Background()
	if err := p.Register(ctx, apnsTestAccountB, APNsRegistration{DeviceToken: apnsTestToken, Environment: "sandbox", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := p.Dispatch(ctx, apnsTestMessage()); err != nil {
		t.Fatal(err)
	}
	if err := p.redis.XGroupCreateMkStream(ctx, p.stream(), apnsQueueGroup, "0").Err(); err != nil {
		t.Fatal(err)
	}
	streams, err := p.redis.XReadGroup(ctx, &redis.XReadGroupArgs{Group: apnsQueueGroup, Consumer: "crashed", Streams: []string{p.stream(), ">"}, Count: 1}).Result()
	if err != nil {
		t.Fatal(err)
	}
	id := streams[0].Messages[0].ID
	if err := p.redis.Do(ctx, "XCLAIM", p.stream(), apnsQueueGroup, "crashed", 0, id, "IDLE", 120000).Err(); err != nil {
		t.Fatal(err)
	}
	received := make(chan struct{}, 4)
	p.http = &http.Client{Transport: apnsRoundTrip(func(*http.Request) (*http.Response, error) {
		received <- struct{}{}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := p.Start(worker); err != nil {
		t.Fatal(err)
	}
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("pending job was not recovered")
	}
}

func TestAPNsExpiredRegistrationDoesNotExhaustDeviceLimit(t *testing.T) {
	p := testAPNsProvider(t)
	p.redis = testAPNsRedis(t)
	ctx := context.Background()
	expired := time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
	for index := 0; index < 64; index++ {
		token := strings.Repeat("ab", 31) + fmt.Sprintf("%02x", index)
		id := apnsTokenID(p.config.Topic+":sandbox", token)
		raw, _ := json.Marshal(APNsRegistration{Topic: p.config.Topic, DeviceToken: token, Environment: "sandbox", Enabled: true, UpdatedAt: expired})
		if err := p.redis.HSet(ctx, apnsUsers+apnsTestAccountB, id, string(raw)).Err(); err != nil {
			t.Fatal(err)
		}
		if err := p.redis.Set(ctx, apnsOwners+id, apnsTestAccountB, 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Register(ctx, apnsTestAccountB, APNsRegistration{DeviceToken: apnsTestToken, Environment: "sandbox", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if n := p.redis.HLen(ctx, apnsUsers+apnsTestAccountB).Val(); n != 1 {
		t.Fatalf("old registrations remain: %d", n)
	}
}
func TestAPNsCredentialAndInvalidationResponses(t *testing.T) {
	p := testAPNsProvider(t)
	for _, test := range []struct {
		status       int
		body, reason string
	}{
		{403, "", "retry"},
		{429, "upstream busy", "retry"},
		{410, `{"reason":"Unregistered","timestamp":10}`, "retry"},
		{410, `{"reason":"Unregistered","timestamp":30}`, "Unregistered"},
		{400, `{"reason":"BadDeviceToken"}`, "BadDeviceToken"},
	} {
		p.http = &http.Client{Transport: apnsRoundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
		})}
		reason, err := p.send(context.Background(), APNsRegistration{DeviceToken: apnsTestToken, UpdatedAt: 20}, apnsTestMessage(), apnsTestAccountB)
		if err == nil || reason != test.reason {
			t.Fatalf("status=%d got reason=%q err=%v", test.status, reason, err)
		}
	}
}
