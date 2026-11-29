package handler

import (
	"errors"
	"github.com/gin-gonic/gin"
	"im-app-server/internal/middleware"
	"im-app-server/internal/response"
	"im-app-server/internal/service"
	"net/http"
)

type APNsHandler struct{ Service *service.APNsService }

func (h *APNsHandler) Register(c *gin.Context) {
	if h.Service == nil {
		response.Fail(c, http.StatusServiceUnavailable, "消息推送尚未配置")
		return
	}
	var request struct {
		DeviceToken string `json:"deviceToken" binding:"required"`
		Environment string `json:"environment" binding:"required,oneof=sandbox production"`
		Enabled     *bool  `json:"enabled" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, http.StatusBadRequest, "推送参数不完整")
		return
	}
	sessionID := middleware.SessionID(c)
	if sessionID == "" && h.Service.ActiveMobileSession != nil {
		response.Unauthorized(c, "请刷新登录后绑定消息推送")
		return
	}
	err := h.Service.Register(c.Request.Context(), middleware.UserID(c), service.APNsRegistration{
		AuthSessionID: sessionID, DeviceToken: request.DeviceToken, Environment: request.Environment, Enabled: *request.Enabled,
	})
	h.finish(c, err)
}
func (h *APNsHandler) Unregister(c *gin.Context) {
	if h.Service == nil {
		response.Fail(c, http.StatusServiceUnavailable, "消息推送尚未配置")
		return
	}
	var request struct {
		DeviceToken string `json:"deviceToken" binding:"required"`
		Environment string `json:"environment" binding:"required,oneof=sandbox production"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, http.StatusBadRequest, "推送参数不完整")
		return
	}
	h.finish(c, h.Service.Unregister(c.Request.Context(), middleware.UserID(c), request.DeviceToken, request.Environment))
}
func (h *APNsHandler) finish(c *gin.Context, err error) {
	if errors.Is(err, service.ErrInvalidAPNsRegistration) {
		response.Fail(c, http.StatusBadRequest, "推送令牌或环境无效")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusServiceUnavailable, "推送设置保存失败，请重试")
		return
	}
	response.OK(c, gin.H{"ok": true})
}
