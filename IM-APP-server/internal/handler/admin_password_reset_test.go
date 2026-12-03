package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"im-app-server/internal/config"
	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func TestAdminPasswordResetRevokesOnlyTargetCredentials(t *testing.T) {
	dsn := os.Getenv("IM_APP_PASSWORD_RESET_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a fresh isolated localhost password_test database")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgres" || u.User == nil || u.User.Username() != "password_test" ||
		u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/postgres" || u.RawQuery != "sslmode=disable" {
		t.Fatal("isolated localhost password_test database required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE users (id uuid PRIMARY KEY, phone text NOT NULL, phone_e164 text NOT NULL,
		country_code text NOT NULL DEFAULT '86', public_id text, password_hash text NOT NULL, password_set boolean DEFAULT true,
		nickname text NOT NULL DEFAULT '', avatar text NOT NULL DEFAULT '', bio text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'active',
		created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now(), canceled_at timestamptz);
		CREATE TABLE user_restrictions(user_id uuid, type text, banned boolean, until timestamptz);
		CREATE TABLE auth_sessions (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), user_id uuid REFERENCES users(id), device_id text,
			refresh_token_hash text, ip inet, user_agent text, expires_at timestamptz, platform text,
			created_at timestamptz DEFAULT now(), revoked_at timestamptz);`)
	migration, err := os.ReadFile("../../migrations/075_admin_password_reset.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	const user = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	const secret = "fixture-token-signing-key"
	const phone = "13000000001"
	const oldPassword = "FixtureOld!23"
	const newPassword = "FixtureNew!23"
	hash, err := bcrypt.GenerateFromPassword([]byte(oldPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO users(id,phone,phone_e164,password_hash) VALUES ($1,$2,$3,$4),($5,'13000000002','+8613000000002',$4)`, user, phone, "+86"+phone, string(hash), other)
	auth := &AuthHandler{DB: pool, Cfg: config.Config{JWTSecret: secret}, Restrictions: &repository.RestrictionRepo{DB: pool}}
	admin := &AdminUserHandler{Sessions: &repository.IMSessionRepo{DB: pool}}
	users := &repository.UserRepo{DB: pool}
	r := gin.New()
	r.POST("/login", auth.Login)
	r.POST("/refresh", auth.RefreshToken)
	r.POST("/reset", middleware.InternalAPIKey("fixture-admin-key"), admin.ResetPassword)
	r.GET("/private", middleware.AuthRequired(secret), middleware.ActiveCredential(users.ActiveCredential), func(c *gin.Context) { response.OK(c, nil) })
	call := func(method, path, body string, headers map[string]string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	login := func(password string, status int) (access, refresh string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"phone": phone, "countryCode": "86", "password": password})
		w := call(http.MethodPost, "/login", string(body), nil, status)
		var result struct {
			Data struct{ AccessToken, RefreshToken string }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data.AccessToken, result.Data.RefreshToken
	}
	oldAccess, oldRefresh := login(oldPassword, 200)
	oldUser, err := auth.findUserByE164(ctx, "+86"+phone)
	if err != nil {
		t.Fatal(err)
	}
	otherAccess, err := middleware.IssueToken(secret, other, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	private := func(token string, status int) {
		t.Helper()
		call(http.MethodGet, "/private", "", map[string]string{"Authorization": "Bearer " + token}, status)
	}
	reset := func(password string, headers map[string]string, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"userId": user, "newPassword": password})
		return call(http.MethodPost, "/reset", string(body), headers, status)
	}
	key := map[string]string{"X-Internal-API-Key": "fixture-admin-key"}
	reset(newPassword, nil, 401)
	reset(oldPassword, key, 409)
	private(oldAccess, 200)
	w := reset(newPassword, key, 200)
	if !strings.Contains(w.Body.String(), `"imLoggedOut":false`) || strings.Contains(w.Body.String(), newPassword) {
		t.Fatal("response must report the unavailable chat service without exposing password")
	}
	private(oldAccess, 401)
	private(otherAccess, 200)
	call(http.MethodPost, "/refresh", `{"refreshToken":"`+oldRefresh+`"}`, nil, 401)
	login(oldPassword, 401)
	// A request that already verified the old password cannot mint a new session.
	stale := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(stale)
	c.Request = httptest.NewRequest(http.MethodPost, "/login", nil)
	auth.respondAuth(c, oldUser, "stale-login")
	if stale.Code != 401 {
		t.Fatalf("in-flight login with old credentials got %d", stale.Code)
	}
	newAccess, newRefresh := login(newPassword, 200)
	private(newAccess, 200)
	call(http.MethodPost, "/refresh", `{"refreshToken":"`+newRefresh+`"}`, nil, 200)
}
