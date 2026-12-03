package handler

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"im-app-admin/internal/response"
	"im-app-admin/internal/service"

	"github.com/gin-gonic/gin"
)

func (h *DataHandler) ResetUserPassword(c *gin.Context) {
	var req struct {
		UserID   string `json:"userId" binding:"required,uuid"`
		Password string `json:"newPassword" binding:"required"`
		Reason   string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "请填写用户、新密码和操作原因")
		return
	}
	c.Set("auditUserID", req.UserID)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > 200 {
		response.BadRequest(c, "请填写 1 至 200 字的操作原因")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 32 || strings.ContainsFunc(req.Password, func(ch rune) bool { return ch < '!' || ch > '~' }) {
		response.BadRequest(c, "新密码需为 8 至 32 位可见 ASCII 字符")
		return
	}
	if strings.Contains(reason, req.Password) {
		response.BadRequest(c, "操作原因不能包含新密码")
		return
	}
	c.Set("auditReason", reason)
	imLoggedOut, err := h.Data.ResetUserPassword(c.Request.Context(), req.UserID, req.Password)
	switch {
	case errors.Is(err, service.ErrResetUserNotFound):
		response.Fail(c, http.StatusNotFound, "用户不存在或已注销")
	case errors.Is(err, service.ErrResetPasswordUnchanged):
		response.Fail(c, http.StatusConflict, "新密码不能和当前密码相同")
	case err != nil:
		response.Fail(c, http.StatusBadGateway, "未能确认密码重置结果，请核实后再操作")
	default:
		response.OK(c, gin.H{"ok": true, "imLoggedOut": imLoggedOut})
	}
}
