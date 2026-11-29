package service

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"im-app-server/internal/im"
)

// APNsConfig never accepts a provider URL: credentials may only go to Apple.
type APNsConfig struct{ KeyPath, KeyID, TeamID, Topic, Environment string }
type APNsRegistration struct {
	RegistrationID string `json:"registrationID"`
	AuthSessionID  string `json:"authSessionID,omitempty"`
	Topic          string `json:"topic"`
	DeviceToken    string `json:"deviceToken"`
	Environment    string `json:"environment"`
	Enabled        bool   `json:"enabled"`
	UpdatedAt      int64  `json:"updatedAt"`
}

var ErrInvalidAPNsRegistration = errors.New("invalid APNs registration")

// A single Redis transaction moves a token to its current account. Stale logout
// and invalid-token callbacks compare ownership/record before removing anything.
const apnsUsers = "push:apns:v1:users:"
const apnsOwners = "push:apns:v1:owner:"
const apnsRegisterScript = `
local all = redis.call('HGETALL', KEYS[2])
for i=1,#all,2 do
 local ok, record = pcall(cjson.decode, all[i+1])
 if ok and record.updatedAt and tonumber(record.updatedAt) < tonumber(ARGV[6]) then
  redis.call('HDEL', KEYS[2], all[i])
  local ownerKey = ARGV[7] .. all[i]
  if redis.call('GET', ownerKey) == ARGV[1] then redis.call('DEL', ownerKey) end
 end
end
if redis.call('HEXISTS', KEYS[2], ARGV[2]) == 0 and redis.call('HLEN', KEYS[2]) >= 64 then return redis.error_reply('APNs device limit exceeded') end
local old = redis.call('GET', KEYS[1])
if old and old ~= ARGV[1] then redis.call('HDEL', ARGV[5] .. old, ARGV[2]) end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[4])
redis.call('HSET', KEYS[2], ARGV[2], ARGV[3])
redis.call('EXPIRE', KEYS[2], ARGV[4])
return 1`
const apnsRemoveScript = `
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[3] ~= '' and redis.call('HGET', KEYS[2], ARGV[2]) ~= ARGV[3] then return 0 end
redis.call('HDEL', KEYS[2], ARGV[2])
redis.call('DEL', KEYS[1])
return 1`

func apnsTokenID(environment, token string) string {
	sum := sha256.Sum256([]byte(environment + ":" + token))
	return hex.EncodeToString(sum[:])
}
func validAPNsToken(token string) bool {
	b, err := hex.DecodeString(token)
	// APNs tokens are variable length; do not assume a fixed 32-byte value.
	return err == nil && len(b) >= 16 && len(b) <= 256 && token == strings.ToLower(token)
}

type APNsService struct {
	redis    *redis.Client
	config   APNsConfig
	key      *ecdsa.PrivateKey
	http     *http.Client
	mu       sync.Mutex
	bearer   string
	signedAt time.Time
	// Policy returns false on muted, inactive or inaccessible conversations. Errors fail closed.
	Policy func(context.Context, string, PushMessage) (bool, error)
	// ActiveMobileSession identifies the current phone for notification delivery.
	ActiveMobileSession func(context.Context, string, string) (bool, error)
}

func NewAPNsService(cfg APNsConfig, client *redis.Client) (*APNsService, error) {
	if client == nil {
		return nil, errors.New("APNs requires Redis")
	}
	if cfg.Environment != "sandbox" && cfg.Environment != "production" {
		return nil, errors.New("APNS_ENVIRONMENT must be sandbox or production")
	}
	if len(cfg.KeyID) != 10 || len(cfg.TeamID) != 10 || cfg.Topic == "" {
		return nil, errors.New("APNs Key ID, Team ID and topic required")
	}
	raw, err := os.ReadFile(cfg.KeyPath)
	if err != nil {
		return nil, errors.New("cannot read APNs private key")
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid APNs PEM key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid APNs PKCS8 key")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("APNs requires an ES256 key")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = true
	return &APNsService{redis: client, config: cfg, key: key, http: &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (p *APNsService) Register(ctx context.Context, user string, r APNsRegistration) error {
	if !validAPNsToken(r.DeviceToken) || r.Environment != p.config.Environment {
		return ErrInvalidAPNsRegistration
	}
	r.RegistrationID = uuid.NewString()
	r.Topic = p.config.Topic
	r.UpdatedAt = time.Now().UnixMilli()
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	id := apnsTokenID(p.config.Topic+":"+r.Environment, r.DeviceToken)
	return p.redis.Eval(ctx, apnsRegisterScript, []string{apnsOwners + id, apnsUsers + user}, user, id, string(raw), 30*24*3600, apnsUsers, time.Now().Add(-30*24*time.Hour).UnixMilli(), apnsOwners).Err()
}
func (p *APNsService) Unregister(ctx context.Context, user, token, environment string) error {
	if !validAPNsToken(token) || environment != p.config.Environment {
		return ErrInvalidAPNsRegistration
	}
	return p.remove(ctx, user, apnsTokenID(p.config.Topic+":"+environment, token), "")
}
func (p *APNsService) remove(ctx context.Context, user, id, raw string) error {
	return p.redis.Eval(ctx, apnsRemoveScript, []string{apnsOwners + id, apnsUsers + user}, user, id, raw).Err()
}
func (p *APNsService) providerToken() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bearer != "" && time.Since(p.signedAt) < 50*time.Minute {
		return p.bearer, nil
	}
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": p.config.TeamID, "iat": now.Unix()})
	token.Header["kid"] = p.config.KeyID
	signed, err := token.SignedString(p.key)
	if err != nil {
		return "", err
	}
	p.bearer = signed
	p.signedAt = now
	return signed, nil
}
func (p *APNsService) deliver(ctx context.Context, msg PushMessage) error {
	if msg.ClientMsgID == "" || msg.ConversationID == "" || p.Policy == nil {
		return nil
	}
	seen := map[string]bool{}
	var failures []error
	// Sequential delivery is bounded by the caller's deadline; no per-device goroutines.
	for _, recipient := range msg.RecvOpenIMIDs {
		user, err := im.BusinessIDFromUserID(recipient)
		if err != nil {
			continue
		}
		if recipient == msg.SenderOpenIMID || seen[user] {
			continue
		}
		seen[user] = true
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		allowed, err := p.Policy(ctx, user, msg)
		if err != nil {
			failures = append(failures, errors.New("APNs recipient policy unavailable"))
			continue
		}
		if !allowed {
			continue
		}
		records, err := p.redis.HGetAll(ctx, apnsUsers+user).Result()
		if err != nil {
			return err
		}
		for id, raw := range records {
			var r APNsRegistration
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				failures = append(failures, errors.New("invalid stored APNs registration"))
				continue
			}
			if !r.Enabled || r.Topic != p.config.Topic || r.Environment != p.config.Environment || time.Now().UnixMilli()-r.UpdatedAt > int64(30*24*time.Hour/time.Millisecond) {
				continue
			}
			owner, err := p.redis.Get(ctx, apnsOwners+id).Result()
			if err == redis.Nil {
				continue
			}
			if err != nil {
				return err
			}
			if owner != user {
				continue
			}
			if p.ActiveMobileSession != nil {
				active, err := p.ActiveMobileSession(ctx, user, r.AuthSessionID)
				if err != nil {
					failures = append(failures, errors.New("APNs mobile session unavailable"))
					continue
				}
				if !active {
					continue
				}
			}
			sum := sha256.Sum256([]byte(user + ":" + msg.SenderOpenIMID + ":" + msg.ClientMsgID))
			claim := "push:apns:v1:sent:" + id + ":" + hex.EncodeToString(sum[:])
			claimed, err := p.redis.SetNX(ctx, claim, "1", 24*time.Hour).Result()
			if err != nil {
				return err
			}
			if !claimed {
				continue
			}
			reason, err := p.send(ctx, r, msg, user)
			if reason == "retry" {
				if e := p.redis.Del(ctx, claim).Err(); e != nil {
					failures = append(failures, e)
				}
			}
			if reason == "Unregistered" || reason == "BadDeviceToken" {
				if e := p.remove(ctx, user, id, raw); e != nil {
					failures = append(failures, e)
				}
			}
			// Keep the claim after ambiguous network failures: never blindly duplicate an accepted alert.
			if err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
func (p *APNsService) send(ctx context.Context, r APNsRegistration, msg PushMessage, user string) (string, error) {
	bearer, err := p.providerToken()
	if err != nil {
		return "", err
	}
	payload, _ := json.Marshal(map[string]any{
		"aps": map[string]any{"alert": map[string]string{"title": "新消息", "body": "你收到一条新消息"}, "sound": "default"},
		"im":  map[string]string{"accountID": user, "conversationID": msg.ConversationID, "senderID": msg.SenderOpenIMID, "groupID": msg.GroupID},
	})
	host := "https://api.push.apple.com"
	if p.config.Environment == "sandbox" {
		host = "https://api.sandbox.push.apple.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+r.DeviceToken, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("authorization", "bearer "+bearer)
	req.Header.Set("apns-topic", p.config.Topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-expiration", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
	req.Header.Set("content-type", "application/json")
	response, err := p.http.Do(req)
	if err != nil {
		return "", errors.New("APNs transport failed")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return "", nil
	}
	if response.StatusCode == 429 || response.StatusCode >= 500 || response.StatusCode == 403 {
		return "retry", fmt.Errorf("APNs temporarily unavailable (%d)", response.StatusCode)
	}
	var rejection struct {
		Reason    string `json:"reason"`
		Timestamp int64  `json:"timestamp"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&rejection); err != nil {
		return "", fmt.Errorf("APNs rejected status %d", response.StatusCode)
	}
	// Only Apple-defined reason is returned, never request/token/body.
	switch rejection.Reason {
	case "Unregistered":
		if rejection.Timestamp > 0 && rejection.Timestamp < r.UpdatedAt {
			return "retry", errors.New("APNs rejected an older token registration")
		}
		return rejection.Reason, errors.New("APNs device token invalid")
	case "BadDeviceToken":
		return rejection.Reason, errors.New("APNs device token invalid")
	}
	return "", fmt.Errorf("APNs rejected status %d", response.StatusCode)
}
