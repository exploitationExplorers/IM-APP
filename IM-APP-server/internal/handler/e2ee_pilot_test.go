package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"im-app-server/internal/middleware"

	"github.com/gin-gonic/gin"
)

func TestE2EEPilotAccessTracksSettings(t *testing.T) {
	const pending = "faf34c07-15df-4b98-a1bc-b4d174427117"
	const ready = "96db05ee-a67d-45a8-bafc-e45a36e09840"
	const other = "17cb48a2-c9b5-45a6-b645-cae510558cfa"
	const peer = "898141b0-fac9-41c5-af30-a407e198abbd"
	var raw = fmt.Sprintf(`{"enabled":true,"accounts":[{"userId":"%s"},{"userId":"%s","fingerprint":"%s"},{"userId":"%s","fingerprint":"%s"}]}`, pending, ready, strings.Repeat("ab", 32), peer, strings.Repeat("cd", 32))
	source := func(context.Context) (E2EEPilotKeys, error) { return decodeE2EEPilot(raw) }
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(middleware.ContextUserID, c.GetHeader("X-Test-User")) })
	RegisterE2EEPilotStatus(r.Group(""), source, true)
	r.GET("/protected", requireE2EEPilot(source), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	call := func(user, path string, code int, body string) {
		t.Helper()
		out := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Test-User", user)
		r.ServeHTTP(out, req)
		if out.Code != code || !strings.Contains(out.Body.String(), body) {
			t.Fatalf("%s for %s: %d %s", path, user, out.Code, out.Body.String())
		}
	}
	call(other, "/e2ee/pilot", 200, `"enrolled":false`)
	call(other, "/protected", 404, "")
	call(pending, "/e2ee/pilot", 200, `"deviceReady":false,"enrolled":true`)
	call(pending, "/protected", 204, "")
	call(ready, "/protected", 204, "")
	call(ready, "/e2ee/pilot?peerUserId="+other, 200, `"conversations":false`)
	call(ready, "/e2ee/pilot?peerUserId="+pending, 200, `"conversations":false`)
	call(ready, "/e2ee/pilot?peerUserId="+peer, 200, `"conversations":true`)
	call(other, "/e2ee/pilot?peerUserId="+peer, 200, `"conversations":false`)
	call(ready, "/e2ee/pilot?peerUserId="+ready, 400, "")
	raw = strings.Replace(raw, `"enabled":true`, `"enabled":false`, 1)
	call(ready, "/e2ee/pilot", 200, `"enrolled":false`)
	call(ready, "/protected", 404, "")
	raw = `{"enabled":true,"accounts":[]}`
	call(ready, "/protected", 503, "")
}
