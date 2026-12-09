package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"math/big"
	"net/http"
	"strings"
	"time"

	"im-app-server/internal/config"
	"im-app-server/internal/infra"
	"im-app-server/internal/middleware"
	"im-app-server/internal/models"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"
	"im-app-server/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const (
	// accessTokenTTL 业务 access token 有效期。
	// 客户端本来有自动续期（refresh 30 天），但续期依赖 /auth/token/refresh 成功：
	// 只要那一步失败一次，用户就被登出。拉长到 24 小时可以显著降低对续期的依赖。
	accessTokenTTL  = 24 * time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour
	smsCodeTTL      = 10 * time.Minute
	smsMaxAttempts  = 5
)

type AuthHandler struct {
	DB           *pgxpool.Pool
	Cfg          config.Config
	Redis        *infra.Redis
	SMS          service.SMSGateway
	Restrictions *repository.RestrictionRepo
}

// ---- 短信验证码 ----

// SendSMS 发送短信验证码（scene: register|login|reset|delete_account）
func (h *AuthHandler) SendSMS(c *gin.Context) {
	var req models.SendSMSRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Phone == "" {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	if req.Scene == "" {
		req.Scene = "login"
	}
	if !validSMSScene(req.Scene) {
		response.Fail(c, http.StatusBadRequest, "scene 不合法")
		return
	}
	e164, err := service.NormalizeE164(req.CountryCode, req.Phone)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "手机号格式不正确")
		return
	}
	ctx := c.Request.Context()

	// 计算服务端设备指纹
	fp, suspicious := infra.ComputeFingerprint(c.Request)

	// 节流：黑名单 → 手机号最快发送间隔 → 指纹 → DeviceID → IP农场
	// 阈值见 config.SMSRate，可用 SMS_* 环境变量覆盖
	if h.Redis != nil && h.Redis.Available() {
		if !h.smsRateAllow(ctx, e164, c.ClientIP(), fp, req.DeviceID, suspicious) {
			response.Fail(c, http.StatusTooManyRequests, "发送过于频繁，请稍后再试")
			return
		}
	}

	code := h.Cfg.DevSMSCode
	if code == "" {
		code = randomDigits(6)
	}
	codeHash := hashHex(code)
	now := time.Now()
	if _, err := h.DB.Exec(ctx, `
		INSERT INTO sms_codes(phone, scene, code, code_hash, expires_at, created_at)
		VALUES($1,$2,$3,$4,$5,$6)`,
		e164, req.Scene, code, codeHash, now.Add(smsCodeTTL), now,
	); err != nil {
		response.Fail(c, http.StatusInternalServerError, "发送失败")
		return
	}
	_, _ = h.DB.Exec(ctx, `
		INSERT INTO sms_send_logs(phone_e164, country_code, scene, provider, ip_hash, device_id)
		VALUES($1,$2,$3,'aliyun',$4,$5)`,
		e164, req.CountryCode, req.Scene, hashHex(c.ClientIP()), req.DeviceID,
	)
	// 真正发送短信（未配置阿里云短信时用 dev 网关，仅记日志）
	if h.SMS != nil {
		local := digitsOnly(req.Phone)
		if err := h.SMS.Send(ctx, local, req.CountryCode, code, req.Scene); err != nil {
			log.Printf("send sms failed: %v", err)
			response.Fail(c, http.StatusInternalServerError, "短信发送失败")
			return
		}
	}
	result := models.SendSMSResult{
		RetryAfterSec: 60,
		ExpiresIn:     int(smsCodeTTL.Seconds()),
	}
	if h.Cfg.DevSMSCode != "" {
		result.DevCode = code
	}
	response.OK(c, result)
}

// 一次消费验证码：校验哈希、错误次数上限、消费后不可复用
func (h *AuthHandler) verifySMSCode(ctx context.Context, e164, scene, code string) bool {
	if code == "" {
		return false
	}
	// 开发环境通配验证码。生产环境 DEV_SMS_CODE 必须为空。
	if h.Cfg.DevSMSCode != "" && code == h.Cfg.DevSMSCode {
		return true
	}
	codeHash := hashHex(code)
	var id int64
	var attempts int
	err := h.DB.QueryRow(ctx, `
		SELECT id, attempts FROM sms_codes
		WHERE phone=$1 AND scene=$2 AND consumed_at IS NULL AND expires_at > NOW()
		ORDER BY id DESC LIMIT 1`, e164, scene,
	).Scan(&id, &attempts)
	if err != nil {
		return false
	}
	if attempts >= smsMaxAttempts {
		return false
	}
	var storedHash string
	_ = h.DB.QueryRow(ctx, `SELECT code_hash FROM sms_codes WHERE id=$1`, id).Scan(&storedHash)
	if storedHash != codeHash {
		_, _ = h.DB.Exec(ctx, `UPDATE sms_codes SET attempts = attempts + 1 WHERE id=$1`, id)
		return false
	}
	_, err = h.DB.Exec(ctx, `UPDATE sms_codes SET consumed_at = NOW() WHERE id=$1 AND consumed_at IS NULL`, id)
	return err == nil
}

// ---- 注册 ----

// Register 手机号+验证码+密码注册（密码必填，至少 6 位）。
func (h *AuthHandler) Register(c *gin.Context) {
	var req models.RegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	if strings.TrimSpace(req.Password) == "" {
		response.Fail(c, http.StatusBadRequest, "请设置登录密码")
		return
	}
	if len(req.Password) < 6 {
		response.Fail(c, http.StatusBadRequest, "密码至少 6 位")
		return
	}
	e164, err := service.NormalizeE164(req.CountryCode, req.Phone)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "手机号格式不正确")
		return
	}
	ctx := c.Request.Context()
	if !h.verifySMSCode(ctx, e164, "register", req.Code) {
		response.Fail(c, http.StatusBadRequest, "验证码错误或已失效")
		return
	}
	if _, err := h.findUserByE164(ctx, e164); err == nil {
		response.Fail(c, http.StatusConflict, "手机号已注册")
		return
	}
	u, err := h.createUser(ctx, e164, req.CountryCode, req.Password)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "注册失败")
		return
	}
	// 注册成功即生成唯一二维码（失败不阻塞注册，GET /me/qrcode 会兜底生成）
	qrRepo := &repository.UserRepo{DB: h.DB}
	if _, err := qrRepo.EnsureQRCode(ctx, u.ID); err != nil {
		log.Printf("generate qrcode failed: %v", err)
	}
	privacyRepo := &repository.PrivacyRepo{DB: h.DB}
	if err := privacyRepo.Ensure(ctx, u.ID); err != nil {
		log.Printf("ensure privacy settings failed: %v", err)
	}
	h.respondAuth(c, u, req.DeviceID)
}

// ---- 登录 ----

// Login 手机号+密码 登录
func (h *AuthHandler) Login(c *gin.Context) {
	var req models.PasswordLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	e164, err := service.NormalizeE164(req.CountryCode, req.Phone)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "手机号格式不正确")
		return
	}
	user, err := h.findUserByE164(c.Request.Context(), e164)
	if err != nil {
		response.Fail(c, http.StatusUnauthorized, "账号或密码错误")
		return
	}
	if user.PasswordHash == "" {
		response.Fail(c, http.StatusUnauthorized, "该账号未设置密码，请使用验证码登录")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		response.Fail(c, http.StatusUnauthorized, "账号或密码错误")
		return
	}
	// 账号状态与登录限制检查（方案 A：server 强制；admin 封禁/限制后立即生效）
	status, loginBanned, _, rerr := h.Restrictions.UserRestrictions(c.Request.Context(), user.ID)
	if rerr == nil {
		if status == "banned" {
			response.Fail(c, http.StatusUnauthorized, "账号已被封禁")
			return
		}
		if loginBanned {
			response.Fail(c, http.StatusUnauthorized, "账号已限制登录")
			return
		}
	}
	h.respondAuth(c, user, req.DeviceID)
}

// LoginSMS 手机号+验证码 登录（禁止未注册手机号静默注册）
func (h *AuthHandler) LoginSMS(c *gin.Context) {
	var req models.SMSLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	e164, err := service.NormalizeE164(req.CountryCode, req.Phone)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "手机号格式不正确")
		return
	}
	ctx := c.Request.Context()
	if !h.verifySMSCode(ctx, e164, "login", req.Code) {
		response.Fail(c, http.StatusBadRequest, "验证码错误或已失效")
		return
	}
	user, err := h.findUserByE164(ctx, e164)
	if err != nil {
		response.Fail(c, http.StatusNotFound, "该手机号未注册，请先注册")
		return
	}
	// 账号状态与登录限制检查（方案 A：server 强制）
	status, loginBanned, _, rerr := h.Restrictions.UserRestrictions(ctx, user.ID)
	if rerr == nil {
		if status == "banned" {
			response.Fail(c, http.StatusUnauthorized, "账号已被封禁")
			return
		}
		if loginBanned {
			response.Fail(c, http.StatusUnauthorized, "账号已限制登录")
			return
		}
	}
	h.respondAuth(c, user, req.DeviceID)
}

// ---- Token ----

// RefreshToken 用 refresh token 换取新 access+refresh（轮换）
func (h *AuthHandler) RefreshToken(c *gin.Context) {
	var req models.RefreshTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.RefreshToken == "" {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	ctx := c.Request.Context()
	hash := hashHex(req.RefreshToken)

	var userID, sessionID string
	var expiresAt time.Time
	var revokedAt *time.Time
	err := h.DB.QueryRow(ctx, `
		SELECT user_id::text, id::text, expires_at, revoked_at FROM auth_sessions
		WHERE refresh_token_hash=$1`, hash,
	).Scan(&userID, &sessionID, &expiresAt, &revokedAt)
	if err != nil {
		response.Fail(c, http.StatusUnauthorized, "登录已过期，请重新登录")
		return
	}
	if revokedAt != nil || time.Now().After(expiresAt) {
		response.Fail(c, http.StatusUnauthorized, "登录已过期，请重新登录")
		return
	}
	user, err := h.findUserByID(ctx, userID)
	if err != nil {
		response.Fail(c, http.StatusUnauthorized, "用户不存在")
		return
	}
	if h.Restrictions != nil {
		status, loginBanned, _, rerr := h.Restrictions.UserRestrictions(ctx, user.ID)
		if rerr == nil && (status == "banned" || loginBanned) {
			response.Fail(c, http.StatusUnauthorized, "账号已限制登录")
			return
		}
	}
	newRefresh, err := randomRefreshToken()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	updated, err := h.DB.Exec(ctx, `
		UPDATE auth_sessions SET refresh_token_hash=$1, expires_at=$2
		WHERE refresh_token_hash=$3 AND revoked_at IS NULL AND expires_at > NOW()`,
		hashHex(newRefresh), time.Now().Add(refreshTokenTTL), hash,
	)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "刷新失败")
		return
	}
	if updated.RowsAffected() != 1 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	access, err := h.issueAccessToken(user.ID, sessionID, user.CredentialVersion)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	response.OK(c, models.TokenPair{
		AccessToken:  access,
		RefreshToken: newRefresh,
		ExpiresIn:    int(accessTokenTTL.Seconds()),
	})
}

// Logout 退出当前设备（撤销对应 session）
func (h *AuthHandler) Logout(c *gin.Context) {
	var req models.LogoutRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.RefreshToken == "" {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	if _, err := h.DB.Exec(c.Request.Context(),
		`UPDATE auth_sessions SET revoked_at=NOW() WHERE refresh_token_hash=$1 AND revoked_at IS NULL`,
		hashHex(req.RefreshToken)); err != nil {
		response.Fail(c, http.StatusInternalServerError, "退出失败")
		return
	}
	response.OK(c, models.Empty{OK: true})
}

// LogoutAll 退出全部设备（撤销该用户所有 session，需登录态）
func (h *AuthHandler) LogoutAll(c *gin.Context) {
	uid := middleware.UserID(c)
	if uid == "" {
		response.Unauthorized(c, "缺少登录凭证")
		return
	}
	if _, err := h.DB.Exec(c.Request.Context(),
		`UPDATE auth_sessions SET revoked_at=NOW() WHERE user_id=$1::uuid AND revoked_at IS NULL`,
		uid); err != nil {
		response.Fail(c, http.StatusInternalServerError, "退出失败")
		return
	}
	response.OK(c, models.Empty{OK: true})
}

// ---- 重置密码 ----

func (h *AuthHandler) ResetPassword(c *gin.Context) {
	var req models.ResetPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, http.StatusBadRequest, "参数错误")
		return
	}
	if len(req.Password) < 6 {
		response.Fail(c, http.StatusBadRequest, "密码至少 6 位")
		return
	}
	e164, err := service.NormalizeE164(req.CountryCode, req.Phone)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "手机号格式不正确")
		return
	}
	ctx := c.Request.Context()
	if !h.verifySMSCode(ctx, e164, "reset", req.Code) {
		response.Fail(c, http.StatusBadRequest, "验证码错误或已失效")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "重置失败")
		return
	}
	tag, err := h.DB.Exec(ctx,
		`UPDATE users SET password_hash=$1, password_set=true, updated_at=NOW() WHERE phone_e164=$2 AND status='active'`,
		string(hash), e164,
	)
	if err != nil || tag.RowsAffected() == 0 {
		response.Fail(c, http.StatusBadRequest, "用户不存在")
		return
	}
	response.OK(c, models.Empty{OK: true})
}

// ---- 内部方法 ----

// respondAuth 签发绑定到业务会话的凭证，手机席位在 IM 登录时认领。
func (h *AuthHandler) respondAuth(c *gin.Context, user models.User, deviceID string) {
	refresh, err := randomRefreshToken()
	if err != nil {
		log.Printf("gen refresh token failed: %v", err)
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	// 浏览器/App 的 User-Agent 可能超长，截断到 255 避免写库失败（varchar(256)）
	userAgent := c.Request.UserAgent()
	if len(userAgent) > 255 {
		userAgent = userAgent[:255]
	}
	mobileSeat := h.Cfg.OpenIM.MobileSeatEnabledFor(user.ID)
	platform := "web"
	if !mobileSeat {
		platform = infra.ParsePlatform(userAgent)
	}
	var sessionID string
	// Lock the matching credential row until the session exists. A login that
	// checked the old password cannot create a session after an admin reset.
	err = h.DB.QueryRow(c.Request.Context(), `
		WITH account AS (
			SELECT id FROM users WHERE id=$1::uuid AND status='active' AND canceled_at IS NULL
			AND COALESCE(password_hash,'')=$8 AND COALESCE(credential_version::text,'')=$9 FOR SHARE
		)
		INSERT INTO auth_sessions(user_id, device_id, refresh_token_hash, ip, user_agent, expires_at, platform)
		SELECT id,$2,$3,$4,$5,$6,$7 FROM account RETURNING id::text`,
		user.ID, deviceID, hashHex(refresh), c.ClientIP(), userAgent, time.Now().Add(refreshTokenTTL), platform, user.PasswordHash, user.CredentialVersion,
	).Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		response.Unauthorized(c, "账号凭证已更新，请重新登录")
		return
	}
	if err != nil {
		log.Printf("create auth session failed: %v", err)
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	if !mobileSeat && infra.IsMobilePlatform(platform) {
		if _, err := h.DB.Exec(c.Request.Context(), `UPDATE auth_sessions SET revoked_at=now()
			WHERE user_id=$1::uuid AND id<>$2::uuid AND platform IN ('ios','android')
			AND revoked_at IS NULL AND expires_at > now()
			AND created_at <= (SELECT created_at FROM auth_sessions WHERE id=$2::uuid AND revoked_at IS NULL)`, user.ID, sessionID); err != nil {
			log.Printf("revoke old mobile sessions failed: %v", err)
		}
	}
	access, err := h.issueAccessToken(user.ID, sessionID, user.CredentialVersion)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	response.OK(c, models.AuthResult{
		TokenPair: models.TokenPair{
			AccessToken:  access,
			RefreshToken: refresh,
			ExpiresIn:    int(accessTokenTTL.Seconds()),
		},
		User: toMeProfile(user),
	})
}

func (h *AuthHandler) issueAccessToken(userID, sessionID, version string) (string, error) {
	// Bind every access token to the auth_sessions row. H5 E2EE device routes
	// lock that row; omitting jti made GET /e2ee/devices return 401 and the
	// web client treated it as a full logout. Mobile-seat takeover still
	// consults the database; other accounts only carry the id in the token.
	return middleware.IssueCredentialToken(h.Cfg.JWTSecret, userID, sessionID, version, accessTokenTTL)
}

// smsRateAllow 多维度验证码发送节流。
// 各维度阈值走 config.SMSRate（SMS_* 环境变量）；某一维配成 0 或负数即关闭。
// 只做频率节流，不设「每 IP / 每手机号」次数配额，避免 NAT / CGNAT 误伤。
func (h *AuthHandler) smsRateAllow(ctx context.Context, e164, ip, fp, deviceID string, suspicious bool) bool {
	rc := h.Cfg.SMSRate

	deny := func(reason string) bool {
		log.Printf("sms rate deny reason=%s phone=%s ip=%s device=%s", reason, e164, ip, deviceID)
		return false
	}

	// 0. 黑名单
	if rc.BlacklistEnabled && h.Redis.IsBlacklisted(ctx, fp, deviceID) {
		return deny("blacklist")
	}

	// 1. 手机号：同一号码若干秒内只能发一条（默认 60s）
	interval := time.Duration(rc.PhoneMinIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = time.Minute
	}
	if !h.Redis.AllowKey(ctx, "sms:rate:"+e164, 1, interval) {
		return deny("phone_interval")
	}

	// 2. 设备指纹
	fpWin := time.Duration(rc.FingerprintWindow) * time.Second
	fpLimit := rc.FingerprintLimit
	if suspicious && fpLimit > 1 {
		fpLimit = fpLimit / 2
	}
	if !h.Redis.AllowFingerprint(ctx, fp, fpLimit, fpWin) {
		return deny("fingerprint")
	}

	// 3. DeviceID
	didWin := time.Duration(rc.DeviceIDWindow) * time.Second
	if !h.Redis.AllowDeviceID(ctx, deviceID, rc.DeviceIDLimit, didWin) {
		return deny("device_id")
	}

	// 4. IP 农场（默认 SMS_IP_MAX_FPS=0 关闭；开启时先查封禁再累计指纹）
	if rc.IPMaxFingerprints > 0 {
		if h.Redis.IsIPFarmBlocked(ctx, ip) {
			return deny("ip_farm_blocked")
		}
		blockDur := time.Duration(rc.IPFarmBlockSeconds) * time.Second
		if !h.Redis.CheckIPDeviceFarm(ctx, ip, fp, rc.IPMaxFingerprints, time.Hour, blockDur) {
			return deny("ip_farm_trigger")
		}
	}
	return true
}

func (h *AuthHandler) findUserByE164(ctx context.Context, e164 string) (models.User, error) {
	var u models.User
	err := h.DB.QueryRow(ctx, `
		SELECT id::text, phone, country_code, COALESCE(public_id,''), password_hash,
		nickname, avatar, bio, COALESCE(status,'active'), created_at, COALESCE(password_set, false),
		COALESCE(credential_version::text,'') FROM users WHERE phone_e164=$1 AND status='active'`, e164,
	).Scan(&u.ID, &u.Phone, &u.CountryCode, &u.PublicID, &u.PasswordHash,
		&u.Nickname, &u.Avatar, &u.Bio, &u.Status, &u.CreatedAt, &u.PasswordSet, &u.CredentialVersion)
	return u, err
}

func (h *AuthHandler) findUserByID(ctx context.Context, id string) (models.User, error) {
	var u models.User
	err := h.DB.QueryRow(ctx, `
		SELECT id::text, phone, country_code, COALESCE(public_id,''), password_hash,
		nickname, avatar, bio, COALESCE(status,'active'), created_at, COALESCE(password_set, false),
		COALESCE(credential_version::text,'') FROM users WHERE id=$1 AND status='active'`, id,
	).Scan(&u.ID, &u.Phone, &u.CountryCode, &u.PublicID, &u.PasswordHash,
		&u.Nickname, &u.Avatar, &u.Bio, &u.Status, &u.CreatedAt, &u.PasswordSet, &u.CredentialVersion)
	return u, err
}

// createUser 创建用户：phone 存本地号码，phone_e164 存标准 E.164
func (h *AuthHandler) createUser(ctx context.Context, e164, countryCode, password string) (models.User, error) {
	hash := ""
	passwordSet := false
	if password != "" {
		b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return models.User{}, err
		}
		hash = string(b)
		passwordSet = true
	}
	dial := digitsOnly(countryCode)
	if dial == "" {
		dial = "86"
	}
	cc := "+" + dial
	local := strings.TrimPrefix(strings.TrimPrefix(e164, "+"), dial)
	nickname := "用户" + local[max(0, len(local)-4):]
	users := &repository.UserRepo{DB: h.DB}
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		publicID, err := users.NextPublicID(ctx)
		if err != nil {
			return models.User{}, err
		}
		u, err := h.insertRegisteredUser(ctx, local, cc, e164, hash, nickname, publicID, passwordSet)
		if err == nil {
			return u, nil
		}
		lastErr = err
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "public_id") {
			continue
		}
		return models.User{}, err
	}
	if lastErr != nil {
		return models.User{}, lastErr
	}
	return models.User{}, errors.New("分配聊天号失败")
}

func (h *AuthHandler) insertRegisteredUser(ctx context.Context, local, cc, e164, hash, nickname, publicID string, passwordSet bool) (models.User, error) {
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		return models.User{}, err
	}
	defer tx.Rollback(ctx)

	var u models.User
	err = tx.QueryRow(ctx, `
		INSERT INTO users(phone, country_code, phone_e164, password_hash, nickname, avatar, public_id, password_set)
		VALUES($1,$2,$3,$4,$5,$7,$6,$8)
		RETURNING id::text, phone, country_code, COALESCE(public_id,''), password_hash,
		nickname, avatar, bio, COALESCE(status,'active'), created_at, COALESCE(password_set, false)`,
		local, cc, e164, hash, nickname, publicID, models.DefaultAvatar, passwordSet,
	).Scan(&u.ID, &u.Phone, &u.CountryCode, &u.PublicID, &u.PasswordHash,
		&u.Nickname, &u.Avatar, &u.Bio, &u.Status, &u.CreatedAt, &u.PasswordSet)
	if err != nil {
		return models.User{}, err
	}
	if err := repository.EnqueueIMSyncTx(ctx, tx, repository.IMEventUserRegistered, u.ID, map[string]string{
		"nickname": u.Nickname, "avatar": u.Avatar,
	}); err != nil {
		return models.User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.User{}, err
	}
	return u, nil
}

func toMeProfile(u models.User) models.MeProfile {
	return models.MeProfile{
		ID:          u.ID,
		PhoneMasked: service.MaskPhone(u.Phone),
		CountryCode: u.CountryCode,
		PublicID:    u.PublicID,
		Nickname:    u.Nickname,
		Avatar:      u.Avatar,
		Bio:         u.Bio,
		Status:      u.Status,
		CreatedAt:   u.CreatedAt.UTC().Format(time.RFC3339),
		HasPassword: u.PasswordSet,
	}
}

func validSMSScene(s string) bool {
	switch s {
	case "register", "login", "reset",
		// 账号注销：独立 scene，与登录/注册/重置的发送额度互不干扰
		"delete_account":
		return true
	}
	return false
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randomRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomDigits(n int) string {
	out := make([]byte, n)
	for i := range n {
		v, _ := rand.Int(rand.Reader, big.NewInt(10))
		out[i] = byte('0' + v.Int64())
	}
	return string(out)
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
