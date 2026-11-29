package handler

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"

	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"
)

const mobileDeliveryPageSize = 256

var mobileDeliveryConversation = regexp.MustCompile(`^(si_[a-f0-9]{32}_[a-f0-9]{32}|sg_[a-f0-9]{32})$`)

type MobileDeliveryHandler struct {
	Sessions *repository.IMSessionRepo
}

func (h *MobileDeliveryHandler) List(c *gin.Context) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || c.Request.ContentLength != 0 {
		response.Fail(c, http.StatusBadRequest, "送达记录游标不正确")
		return
	}
	var cursor repository.MobileDeliveryRange
	if len(query) > 0 {
		cursor.ConversationID = c.Query("afterConversationId")
		first, err := strconv.ParseInt(c.Query("afterFirst"), 10, 64)
		if len(query) != 2 || len(query["afterConversationId"]) != 1 || len(query["afterFirst"]) != 1 ||
			err != nil || first <= 0 || !mobileDeliveryConversation.MatchString(cursor.ConversationID) {
			response.Fail(c, http.StatusBadRequest, "送达记录游标不正确")
			return
		}
		cursor.First = first
	}
	ranges, err := h.Sessions.MobileDeliveryPage(c.Request.Context(), middleware.UserID(c), middleware.SessionID(c), cursor, mobileDeliveryPageSize+1)
	if !mobileDeliveryResponseOK(c, err) {
		return
	}
	hasMore := len(ranges) > mobileDeliveryPageSize
	if hasMore {
		ranges = ranges[:mobileDeliveryPageSize]
	}
	c.Header("Cache-Control", "private, no-store")
	response.OK(c, gin.H{"ranges": ranges, "hasMore": hasMore})
}

func (h *MobileDeliveryHandler) Acknowledge(c *gin.Context) {
	var req struct {
		Ranges []repository.MobileDeliveryRange `json:"ranges"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if err := bindBusinessJSON(c, &req); err != nil || len(req.Ranges) == 0 || len(req.Ranges) > mobileDeliveryPageSize {
		response.Fail(c, http.StatusBadRequest, "送达记录格式不正确")
		return
	}
	for _, row := range req.Ranges {
		if !mobileDeliveryConversation.MatchString(row.ConversationID) || row.First <= 0 || row.Last < row.First || row.Last > 1<<53-1 {
			response.Fail(c, http.StatusBadRequest, "送达记录范围不正确")
			return
		}
	}
	if mobileDeliveryResponseOK(c, h.Sessions.AcknowledgeMobileDelivery(c.Request.Context(), middleware.UserID(c), middleware.SessionID(c), req.Ranges)) {
		response.OK(c, gin.H{"ok": true})
	}
}

func mobileDeliveryResponseOK(c *gin.Context, err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, repository.ErrMobileSessionInactive) {
		response.Unauthorized(c, "手机登录已失效，请重新登录")
	} else {
		response.Fail(c, http.StatusServiceUnavailable, "暂时无法访问手机送达记录")
	}
	return false
}
