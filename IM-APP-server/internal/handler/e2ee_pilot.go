package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"im-app-server/internal/middleware"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type E2EEPilotKeys map[string][sha256.Size]byte

type E2EEPilotSource func(context.Context) (E2EEPilotKeys, error)

const e2eePilotContextKey = "e2eePilotKeys"

func NewE2EEPilotSource(db *pgxpool.Pool, envKeys E2EEPilotKeys) E2EEPilotSource {
	return func(ctx context.Context) (E2EEPilotKeys, error) {
		var raw string
		err := db.QueryRow(ctx, `SELECT value FROM app_configs WHERE key='e2ee.pilot'`).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return envKeys, nil
		}
		if err != nil {
			return nil, err
		}
		return decodeE2EEPilot(raw)
	}
}

func decodeE2EEPilot(raw string) (E2EEPilotKeys, error) {
	var config struct {
		Enabled  bool `json:"enabled"`
		Accounts []struct {
			UserID      string `json:"userId"`
			Fingerprint string `json:"fingerprint"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return nil, err
	}
	if !config.Enabled {
		return nil, nil
	}
	if len(config.Accounts) < 2 || len(config.Accounts) > 20 {
		return nil, errors.New("invalid E2EE pilot account count")
	}
	keys := make(E2EEPilotKeys, len(config.Accounts))
	for _, account := range config.Accounts {
		pin, err := hex.DecodeString(account.Fingerprint)
		_, duplicate := keys[account.UserID]
		if !isCanonicalUUID(account.UserID) || err != nil || (len(pin) != 0 && len(pin) != sha256.Size) || duplicate {
			return nil, errors.New("invalid E2EE pilot account or fingerprint")
		}
		var fingerprint [sha256.Size]byte
		copy(fingerprint[:], pin)
		keys[account.UserID] = fingerprint
	}
	return keys, nil
}

func (keys E2EEPilotKeys) allows(userID string) bool {
	_, ok := keys[userID]
	return ok
}

func (keys E2EEPilotKeys) deviceReady(userID string) bool {
	fingerprint, ok := keys[userID]
	return ok && fingerprint != [sha256.Size]byte{}
}

func requestE2EEPilotKeys(c *gin.Context) E2EEPilotKeys {
	value, _ := c.Get(e2eePilotContextKey)
	keys, _ := value.(E2EEPilotKeys)
	return keys
}

func requireE2EEPilot(source E2EEPilotSource) gin.HandlerFunc {
	return func(c *gin.Context) {
		keys, err := source(c.Request.Context())
		if err != nil {
			response.Fail(c, http.StatusServiceUnavailable, "暂时无法读取加密试点设置")
			c.Abort()
			return
		}
		if !keys.allows(middleware.UserID(c)) {
			response.Fail(c, http.StatusNotFound, "加密试点未开放")
			c.Abort()
			return
		}
		c.Set(e2eePilotContextKey, keys)
	}
}

func RegisterE2EEPilotStatus(auth *gin.RouterGroup, source E2EEPilotSource, conversations bool) {
	auth.GET("/e2ee/pilot", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		peer := ""
		if c.Request.URL.RawQuery != "" {
			query, err := url.ParseQuery(c.Request.URL.RawQuery)
			values := query["peerUserId"]
			if err != nil || len(query) != 1 || len(values) != 1 || !isCanonicalUUID(values[0]) || values[0] == middleware.UserID(c) {
				response.Fail(c, http.StatusBadRequest, "加密试点参数无效")
				return
			}
			peer = values[0]
		}
		if c.Request.Body != nil && c.Request.Body != http.NoBody {
			response.Fail(c, http.StatusBadRequest, "加密试点参数无效")
			return
		}
		if source == nil {
			response.OK(c, gin.H{"enrolled": false, "deviceReady": false, "conversations": false})
			return
		}
		keys, err := source(c.Request.Context())
		if err != nil {
			response.Fail(c, http.StatusServiceUnavailable, "暂时无法读取加密试点设置")
			return
		}
		_, enrolled := keys[middleware.UserID(c)]
		ready := keys.deviceReady(middleware.UserID(c))
		response.OK(c, gin.H{"enrolled": enrolled, "deviceReady": ready, "conversations": ready && conversations && (peer == "" || keys.deviceReady(peer))})
	})
}
