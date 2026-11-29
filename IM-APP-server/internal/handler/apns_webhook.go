package handler

import (
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"im-app-server/internal/im"
	"im-app-server/internal/service"
)

// BeforeOfflinePush receives OpenIM 3.8's filtered offline recipient list. Its
// common after-send payload omits options and cannot safely drive APNs.
func (h *OpenIMWebhookHandler) BeforeOfflinePush(c *gin.Context) {
	if !h.authorized(c) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	limitWebhookBody(c)
	var request struct {
		CallbackCommand string   `json:"callbackCommand" binding:"required"`
		ClientMsgID     string   `json:"clientMsgID" binding:"required"`
		SendID          string   `json:"sendID" binding:"required"`
		GroupID         string   `json:"groupID"`
		SessionType     int      `json:"sessionType" binding:"required"`
		ContentType     int      `json:"contentType" binding:"required"`
		UserIDs         []string `json:"userIDList" binding:"required,max=10000"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.CallbackCommand != "callbackBeforeOfflinePushCommand" {
		c.JSON(http.StatusBadRequest, denyWebhook("invalid offline push callback"))
		return
	}
	if h.OfflinePusher == nil {
		log.Print("APNs offline callback ignored: push service disabled")
		c.JSON(http.StatusOK, allowWebhook())
		return
	}
	// Exclude typing, system and custom control messages such as pin/unpin.
	if !isAPNsMessageType(request.ContentType) {
		c.JSON(http.StatusOK, allowWebhook())
		return
	}
	if (request.SessionType != 1 && request.SessionType != 3) || (request.SessionType == 3 && request.GroupID == "") {
		c.JSON(http.StatusBadRequest, denyWebhook("invalid session type"))
		return
	}
	if _, err := im.BusinessIDFromUserID(request.SendID); err != nil {
		c.JSON(http.StatusBadRequest, denyWebhook("invalid sender"))
		return
	}
	if request.GroupID != "" {
		if _, err := im.BusinessIDFromUserID(request.GroupID); err != nil {
			c.JSON(http.StatusBadRequest, denyWebhook("invalid group"))
			return
		}
	}
	if request.SessionType == 1 && request.GroupID != "" {
		c.JSON(http.StatusBadRequest, denyWebhook("invalid private session"))
		return
	}
	seen := map[string]bool{}
	for _, recipient := range request.UserIDs {
		if recipient == request.SendID || recipient == h.AdminUser || seen[recipient] {
			continue
		}
		seen[recipient] = true
		if _, err := im.BusinessIDFromUserID(recipient); err != nil {
			continue
		}
		conversation := "sg_" + request.GroupID
		if request.SessionType == 1 {
			ids := []string{request.SendID, recipient}
			sort.Strings(ids)
			conversation = "si_" + strings.Join(ids, "_")
		}
		err := h.OfflinePusher.Dispatch(c.Request.Context(), service.PushMessage{ClientMsgID: request.ClientMsgID, ConversationID: conversation, SenderOpenIMID: request.SendID, RecvOpenIMIDs: []string{recipient}, GroupID: request.GroupID, ContentType: request.ContentType})
		if err != nil {
			log.Print("APNs queue enqueue unavailable")
			break
		}
	}
	c.JSON(http.StatusOK, allowWebhook())
}
func isAPNsMessageType(contentType int) bool {
	return (contentType >= 101 && contentType <= 109) || contentType == 114 || contentType == 115 || contentType == 117 || contentType == 118
}
