package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

const ContextUserID = "userId"
const contextSessionID = "authSessionId"
const contextCredentialVersion = "authCredentialVersion"

type SessionActive func(ctx context.Context, userID, sessionID string) (bool, error)

type Claims struct {
	UserID            string `json:"uid"`
	CredentialVersion string `json:"cv,omitempty"`
	jwt.RegisteredClaims
}

func IssueToken(secret, userID string, ttl time.Duration) (string, error) {
	return IssueSessionToken(secret, userID, "", ttl)
}

func IssueSessionToken(secret, userID, sessionID string, ttl time.Duration) (string, error) {
	return IssueCredentialToken(secret, userID, sessionID, "", ttl)
}

func IssueCredentialToken(secret, userID, sessionID, version string, ttl time.Duration) (string, error) {
	claims := Claims{
		UserID:            userID,
		CredentialVersion: version,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        sessionID,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}

func ParseToken(secret, tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, jwt.ErrTokenInvalidClaims
	}
	return claims, nil
}

func AuthRequired(secret string, sessionActive ...SessionActive) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.GetHeader("Authorization")
		if h == "" || !strings.HasPrefix(h, "Bearer ") {
			response.Unauthorized(c, "缺少登录凭证")
			c.Abort()
			return
		}
		raw := strings.TrimPrefix(h, "Bearer ")
		claims, err := ParseToken(secret, raw)
		if err != nil {
			response.Unauthorized(c, "登录已过期")
			c.Abort()
			return
		}
		if claims.ID != "" && len(sessionActive) > 0 {
			active, err := sessionActive[0](c.Request.Context(), claims.UserID, claims.ID)
			if err != nil {
				response.Fail(c, http.StatusServiceUnavailable, "暂时无法验证登录状态")
				c.Abort()
				return
			}
			if !active {
				response.Unauthorized(c, "登录已失效，请重新登录")
				c.Abort()
				return
			}
		}
		c.Set(contextSessionID, claims.ID)
		c.Set(contextCredentialVersion, claims.CredentialVersion)
		c.Set(ContextUserID, claims.UserID)
		c.Next()
	}
}

func UserID(c *gin.Context) string {
	v, _ := c.Get(ContextUserID)
	s, _ := v.(string)
	return s
}

func SessionID(c *gin.Context) string { return c.GetString(contextSessionID) }

func CredentialVersion(c *gin.Context) string { return c.GetString(contextCredentialVersion) }
