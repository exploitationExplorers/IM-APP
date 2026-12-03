package handler

import (
	"testing"

	"im-app-server/internal/config"
	"im-app-server/internal/middleware"
)

func TestIssueAccessTokenKeepsLegacyShapeOutsideMobileCanary(t *testing.T) {
	const user = "11111111-2222-4333-8444-555555555555"
	const other = "22222222-2222-4333-8444-555555555555"
	const session = "30000000-2000-4000-8000-000000000000"
	h := AuthHandler{Cfg: config.Config{JWTSecret: "test-only-key", OpenIM: config.OpenIMConfig{
		MobileSessionTakeover: true, MobileSeatScoped: true, MobileSeatUser: "11111111222243338444555555555555",
	}}}
	for _, tc := range []struct{ user, wantSession string }{{user, session}, {other, ""}} {
		token, err := h.issueAccessToken(tc.user, session, "version-1")
		if err != nil {
			t.Fatal(err)
		}
		claims, err := middleware.ParseToken(h.Cfg.JWTSecret, token)
		if err != nil {
			t.Fatal(err)
		}
		if claims.UserID != tc.user || claims.ID != tc.wantSession || claims.CredentialVersion != "version-1" {
			t.Fatal("unexpected user or session binding")
		}
	}
}
