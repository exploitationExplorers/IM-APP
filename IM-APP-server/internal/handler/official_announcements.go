package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"
)

type OfficialAnnouncementsHandler struct {
	Repo repository.OfficialAnnouncementsRepo
}

func (h OfficialAnnouncementsHandler) List(c *gin.Context) {
	before, beforeErr := strconv.ParseInt(c.DefaultQuery("beforeId", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if beforeErr != nil || limitErr != nil || before < 0 || limit < 1 || limit > 50 {
		response.Fail(c, http.StatusBadRequest, "分页参数错误")
		return
	}
	page, err := h.Repo.List(c.Request.Context(), middleware.UserID(c), before, limit)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取官方公告失败")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	response.OK(c, page)
}

func (h OfficialAnnouncementsHandler) MarkRead(c *gin.Context) {
	var input struct {
		ThroughID int64 `json:"throughId"`
	}
	if c.ShouldBindJSON(&input) != nil || input.ThroughID <= 0 {
		response.Fail(c, http.StatusBadRequest, "公告编号错误")
		return
	}
	found, err := h.Repo.MarkRead(c.Request.Context(), middleware.UserID(c), input.ThroughID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "更新公告已读失败")
		return
	}
	if !found {
		response.Fail(c, http.StatusNotFound, "公告不存在")
		return
	}
	response.OK(c, gin.H{"ok": true})
}
