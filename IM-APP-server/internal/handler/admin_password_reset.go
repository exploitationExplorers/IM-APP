package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"im-app-server/internal/im"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (h *AdminUserHandler) ResetPassword(c *gin.Context) {
	var req struct {
		UserID   string `json:"userId" binding:"required,uuid"`
		Password string `json:"newPassword" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !validAdminResetPassword(req.Password) {
		response.Fail(c, http.StatusBadRequest, "新密码需为 8 至 32 位可见 ASCII 字符")
		return
	}
	userID := uuid.MustParse(req.UserID).String()
	imUserID, _ := im.UserIDFromBusinessID(userID)
	imLoggedOut := false
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 14*time.Second)
	defer cancel()
	if err := h.Sessions.ResetPasswordAndRevoke(ctx, userID, req.Password, func() {
		if h.Client == nil {
			return
		}
		kickCtx, cancelKick := context.WithTimeout(ctx, 5*time.Second)
		defer cancelKick()
		if err := h.Client.ForceLogoutAll(kickCtx, imUserID); err == nil {
			imLoggedOut = true
		} else if !errors.Is(err, im.ErrUnavailable) {
			log.Printf("admin password reset OpenIM logout incomplete user=%s err=%T", userID, err)
		}
	}); err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			response.Fail(c, http.StatusNotFound, "用户不存在或已注销")
		case errors.Is(err, repository.ErrPasswordUnchanged):
			response.Fail(c, http.StatusConflict, "新密码不能和当前密码相同")
		default:
			log.Printf("admin password reset database failure user=%s err=%T", req.UserID, err)
			response.Fail(c, http.StatusInternalServerError, "重置密码失败")
		}
		return
	}
	if h.LegacyHub != nil {
		h.LegacyHub.DisconnectUser(userID)
	}
	response.OK(c, gin.H{"ok": true, "imLoggedOut": imLoggedOut})
}

func validAdminResetPassword(password string) bool {
	if len(password) < 8 || len(password) > 32 {
		return false
	}
	for _, ch := range password {
		if ch < '!' || ch > '~' {
			return false
		}
	}
	return true
}
