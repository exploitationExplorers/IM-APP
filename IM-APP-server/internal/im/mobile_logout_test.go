package im

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"im-app-server/internal/config"
)

func TestForcedMobileLogoutTargetsBothPhonePlatforms(t *testing.T) {
	var mu sync.Mutex
	var platforms []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/get_admin_token":
			fmt.Fprint(w, `{"errCode":0,"data":{"token":"test-admin","expireTimeSeconds":3600}}`)
		case "/auth/force_logout":
			var req struct {
				UserID     string `json:"userID"`
				PlatformID int    `json:"platformID"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.UserID != "test-user" || r.Header.Get("token") != "test-admin" {
				w.WriteHeader(400)
				return
			}
			mu.Lock()
			platforms = append(platforms, req.PlatformID)
			mu.Unlock()
			if req.PlatformID == 1 {
				fmt.Fprint(w, `{"errCode":500,"errMsg":"test gateway unavailable"}`)
				return
			}
			fmt.Fprint(w, `{"errCode":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newClient(config.OpenIMConfig{APIURL: server.URL, Secret: "test-secret", AdminUser: "imAdmin"}, server.Client())
	if err := client.ForceLogoutMobile(context.Background(), "test-user"); err == nil {
		t.Fatal("one-sided gateway failure must prevent token handover")
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(platforms, []int{1, 2}) {
		t.Fatalf("unexpected targets %v", platforms)
	}
}
