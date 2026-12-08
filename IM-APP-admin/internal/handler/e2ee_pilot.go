package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"im-app-admin/internal/middleware"
	"im-app-admin/internal/models"
	"im-app-admin/internal/repository"
	"im-app-admin/internal/response"

	"github.com/gin-gonic/gin"
)

var pilotUserID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (h *OpsHandler) GetE2EEPilot(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	pilot, err := h.Svc.Repo.GetE2EEPilot(c.Request.Context())
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "读取加密试点失败", err)
		return
	}
	response.OK(c, pilot)
}

func (h *OpsHandler) SetE2EEPilot(c *gin.Context) {
	var input struct {
		Enabled  *bool                     `json:"enabled"`
		Accounts []models.E2EEPilotAccount `json:"accounts"`
		Reason   string                    `json:"reason"`
	}
	if c.Request.URL.RawQuery != "" || c.ShouldBindJSON(&input) != nil || input.Enabled == nil || input.Accounts == nil {
		response.BadRequest(c, "试点参数无效")
		return
	}
	reason := strings.TrimSpace(input.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > 200 || len(input.Accounts) > 20 || (*input.Enabled && len(input.Accounts) < 2) {
		response.BadRequest(c, "启用时请配置 2 至 20 个试点账号，并填写操作原因")
		return
	}
	seenUsers := make(map[string]bool, len(input.Accounts))
	seenPins := make(map[string]bool, len(input.Accounts))
	for i := range input.Accounts {
		a := &input.Accounts[i]
		a.UserID = strings.TrimSpace(a.UserID)
		a.Fingerprint = strings.ToLower(strings.TrimSpace(a.Fingerprint))
		pin, pinErr := hex.DecodeString(a.Fingerprint)
		invalidPin := a.Fingerprint != "" && (pinErr != nil || len(pin) != sha256.Size || a.Fingerprint == strings.Repeat("0", sha256.Size*2) || seenPins[a.Fingerprint])
		if !pilotUserID.MatchString(a.UserID) || a.UserID == "00000000-0000-0000-0000-000000000000" || invalidPin || seenUsers[a.UserID] {
			response.BadRequest(c, "账号 ID 或设备指纹无效，且不得重复")
			return
		}
		seenUsers[a.UserID], seenPins[a.Fingerprint] = true, true
	}
	pilot := models.E2EEPilot{Enabled: *input.Enabled, Accounts: input.Accounts}
	c.Set("auditReason", reason)
	err := h.Svc.Repo.SetE2EEPilot(c.Request.Context(), pilot, middleware.NewRequestAudit(c, reason))
	if errors.Is(err, repository.ErrPilotAccountUnknown) {
		response.BadRequest(c, "名单中有账号不存在")
		return
	}
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "保存加密试点失败", err)
		return
	}
	middleware.ConfirmAuditLogged(c)
	response.OK(c, pilot)
}
