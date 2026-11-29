package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRevokedSessionAccessToken(t *testing.T) {
	const secret = "test-secret"
	for _, tc := range []struct {
		id     string
		active bool
		err    error
		want   int
	}{
		{"new-phone", true, nil, 200}, {"old-phone", false, nil, 401},
		{"old-phone", false, errors.New("database unavailable"), 503}, {"", false, nil, 200},
	} {
		r := gin.New()
		r.GET("/private", AuthRequired(secret, func(_ context.Context, user, session string) (bool, error) {
			if user != "owner" || session != tc.id || session == "" {
				t.Fatalf("wrong token subject: %q %q", user, session)
			}
			return tc.active, tc.err
		}), func(c *gin.Context) {
			if SessionID(c) != tc.id {
				t.Fatalf("wrong session context %q", SessionID(c))
			}
			c.Status(http.StatusOK)
		})
		token, err := IssueSessionToken(secret, "owner", tc.id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/private", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("session=%q got %d, want %d", tc.id, w.Code, tc.want)
		}
	}
}
