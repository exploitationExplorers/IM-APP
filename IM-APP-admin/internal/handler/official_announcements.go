package handler

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"im-app-admin/internal/middleware"
	"im-app-admin/internal/response"

	"github.com/gin-gonic/gin"
)

func (h *OpsHandler) ListOfficialAnnouncements(c *gin.Context) {
	before, err := strconv.ParseInt(c.DefaultQuery("beforeId", "0"), 10, 64)
	if err != nil || before < 0 {
		response.BadRequest(c, "分页参数错误")
		return
	}
	const pageSize = 25
	items, err := h.Svc.Repo.ListOfficialAnnouncements(c.Request.Context(), before, pageSize+1)
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "读取公告失败", err)
		return
	}
	var next int64
	if len(items) > pageSize {
		items = items[:pageSize]
		next = items[pageSize-1].ID
	}
	pinned, err := h.Svc.Repo.OfficialAnnouncementsPinned(c.Request.Context())
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "读取公告置顶设置失败", err)
		return
	}
	response.OK(c, gin.H{"items": items, "nextBeforeId": next, "pinned": pinned})
}

func (h *OpsHandler) PublishOfficialAnnouncement(c *gin.Context) {
	var input struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Reason string `json:"reason"`
		Key    string `json:"idempotencyKey" binding:"required,uuid4"`
	}
	if c.ShouldBindJSON(&input) != nil {
		response.BadRequest(c, "公告参数错误")
		return
	}
	title, body, reason := strings.TrimSpace(input.Title), strings.TrimSpace(input.Body), strings.TrimSpace(input.Reason)
	if title == "" || body == "" || reason == "" || utf8.RuneCountInString(title) > 80 ||
		utf8.RuneCountInString(body) > 4000 || utf8.RuneCountInString(reason) > 200 {
		response.BadRequest(c, "请填写标题、正文和发布原因，并检查长度")
		return
	}
	c.Set("auditReason", reason)
	id, err := h.Svc.Repo.PublishOfficialAnnouncement(c.Request.Context(), input.Key, title, body, middleware.NewRequestAudit(c, reason))
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "发布公告失败", err)
		return
	}
	middleware.ConfirmAuditLogged(c)
	response.OK(c, gin.H{"id": id})
}

func (h *OpsHandler) WithdrawOfficialAnnouncement(c *gin.Context) {
	var input struct {
		ID     int64  `json:"id"`
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&input) != nil || input.ID <= 0 || strings.TrimSpace(input.Reason) == "" || utf8.RuneCountInString(input.Reason) > 200 {
		response.BadRequest(c, "请填写公告和撤回原因")
		return
	}
	reason := strings.TrimSpace(input.Reason)
	c.Set("auditReason", reason)
	found, err := h.Svc.Repo.WithdrawOfficialAnnouncement(c.Request.Context(), input.ID, middleware.NewRequestAudit(c, reason))
	if err != nil {
		response.FailErr(c, http.StatusInternalServerError, "撤回公告失败", err)
		return
	}
	if !found {
		response.Fail(c, http.StatusNotFound, "公告不存在")
		return
	}
	middleware.ConfirmAuditLogged(c)
	response.OK(c, gin.H{"ok": true})
}

func (h *OpsHandler) SetOfficialAnnouncementsPinned(c *gin.Context) {
	var input struct {
		Pinned *bool `json:"pinned" binding:"required"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Pinned == nil {
		response.BadRequest(c, "请选择是否置顶官方公告")
		return
	}
	reason := "取消官方公告置顶"
	if *input.Pinned {
		reason = "开启官方公告置顶"
	}
	c.Set("auditReason", reason)
	if err := h.Svc.Repo.SetOfficialAnnouncementsPinned(c.Request.Context(), *input.Pinned, middleware.NewRequestAudit(c, reason)); err != nil {
		response.FailErr(c, http.StatusInternalServerError, "保存公告置顶设置失败", err)
		return
	}
	middleware.ConfirmAuditLogged(c)
	response.OK(c, gin.H{"pinned": *input.Pinned})
}
