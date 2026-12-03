package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"im-app-admin/internal/middleware"
	"im-app-admin/internal/service"

	"github.com/gin-gonic/gin"
)

type resetAudit struct{ entries []middleware.AuditLog }

func (a *resetAudit) InsertAudit(_ context.Context, entry *middleware.AuditLog) error {
	a.entries = append(a.entries, *entry)
	return nil
}

type resetPermissions struct{ allowed bool }

func (p *resetPermissions) IsSuperAdmin(context.Context, string) (bool, error) { return false, nil }
func (p *resetPermissions) HasPermission(_ context.Context, _ string, permission string) (bool, error) {
	return p.allowed && permission == "users.password.reset", nil
}

func TestPasswordResetAuthorizationAndAudit(t *testing.T) {
	const userID = "11111111-1111-4111-8111-111111111111"
	const password = "FixturePass!21"
	const adminID = "22222222-2222-4222-8222-222222222222"
	forwarded := make(chan map[string]string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/admin/users/password/reset" || r.Method != "POST" || r.Header.Get("X-Internal-API-Key") != "fixture-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case forwarded <- body:
		default:
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Write([]byte(`{"code":0,"data":{"ok":true,"imLoggedOut":false}}`))
	}))
	defer upstream.Close()
	audit := &resetAudit{}
	permissions := &resetPermissions{}
	active := true
	r := gin.New()
	h := &DataHandler{Data: &service.DataService{ServerBaseURL: upstream.URL, ServerInternalKey: "fixture-key"}}
	const path = "/api/admin/v1/users/password/reset"
	r.POST(path, func(c *gin.Context) { c.Set(middleware.ContextAdminID, adminID) }, middleware.Audit(audit),
		middleware.RequireActiveAdmin(func(context.Context, string) (bool, error) { return active, nil }),
		middleware.RequirePermission(permissions, "users.password.reset"), h.ResetUserPassword)
	call := func(reason string, status int) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"userId": userID, "newPassword": password, "reason": reason})
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || strings.Contains(w.Body.String(), password) {
			t.Fatalf("unexpected reset response status %d, want %d", w.Code, status)
		}
		return w.Body.String()
	}
	call("账号泄露", http.StatusForbidden)
	permissions.allowed, active = true, false
	call("账号泄露", http.StatusForbidden)
	active = true
	call(password, http.StatusBadRequest)
	select {
	case <-forwarded:
		t.Fatal("denied or invalid request reached business service")
	default:
	}
	if result := call("账号泄露", http.StatusOK); !strings.Contains(result, `"imLoggedOut":false`) {
		t.Fatal("chat logout uncertainty was not surfaced")
	}
	select {
	case body := <-forwarded:
		if len(body) != 2 || body["userId"] != userID || body["newPassword"] != password {
			t.Fatal("unexpected forwarding payload")
		}
	default:
		t.Fatal("authorized request did not reach business service")
	}
	if len(audit.entries) != 4 || audit.entries[0].Result != "denied" || audit.entries[1].Result != "denied" {
		t.Fatal("missing denied audit entries")
	}
	entry := audit.entries[3]
	if entry.Result != "success" || entry.AdminID != adminID || entry.Resource != "user.password.reset" || entry.ResourceID != userID || entry.Reason != "账号泄露" {
		t.Fatal("missing reset audit metadata")
	}
	entries, _ := json.Marshal(audit.entries)
	if strings.Contains(string(entries), password) {
		t.Fatal("audit exposed the new password")
	}
}
