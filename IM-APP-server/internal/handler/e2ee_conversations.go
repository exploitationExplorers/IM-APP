package handler

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"im-app-server/internal/infra"
	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// RegisterE2EEConversationRoutes exposes the closed pilot's two-party MLS
// transcript agreement. It is deliberately separate from ordinary messaging;
// enabling the pilot does not change existing conversations until both sides
// have signed the same transcript hash.
func RegisterE2EEConversationRoutes(auth *gin.RouterGroup, repo repository.E2EEConversationRepo, pilot E2EEPilotSource, redis *infra.Redis) {
	if pilot == nil {
		return
	}
	conversations := auth.Group("/e2ee/conversations", middleware.RateLimitIP(redis, 90, time.Minute, "e2ee-conversation-policy"), requireE2EEPilot(pilot))
	conversations.POST("/proposals", func(c *gin.Context) {
		var request repository.E2EEConversationProposalRequest
		if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil || !isCanonicalUUID(request.PeerUserID) {
			failE2EEConversation(c, repository.ErrE2EEInvalid)
			return
		}
		if !requestE2EEPilotKeys(c).allows(request.PeerUserID) {
			failE2EEConversation(c, repository.ErrE2EENotAvailable)
			return
		}
		proposal, err := repo.CreateProposal(c.Request.Context(), e2eeDeviceAccount(c), request)
		if err != nil {
			failE2EEConversation(c, err)
			return
		}
		response.OK(c, proposal)
	})
	conversations.GET("/proposals/detail", func(c *gin.Context) {
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		ids := query["proposalId"]
		if err != nil || len(query) != 1 || len(ids) != 1 || !isCanonicalUUID(ids[0]) ||
			(c.Request.Body != nil && c.Request.Body != http.NoBody) {
			failE2EEConversation(c, repository.ErrE2EEInvalid)
			return
		}
		proposal, err := repo.GetProposal(c.Request.Context(), e2eeDeviceAccount(c), ids[0])
		if err != nil {
			failE2EEConversation(c, err)
			return
		}
		if !requestE2EEPilotKeys(c).allows(proposal.PeerUserID) {
			failE2EEConversation(c, repository.ErrE2EENotAvailable)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		response.OK(c, proposal)
	})
	conversations.POST("/proposals/sign", func(c *gin.Context) {
		var request struct {
			ProposalID string `json:"proposalId"`
			DeviceID   string `json:"deviceId"`
			Signature  []byte `json:"signature"`
		}
		if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil || !isCanonicalUUID(request.ProposalID) {
			failE2EEConversation(c, repository.ErrE2EEInvalid)
			return
		}
		proposal, err := repo.GetProposal(c.Request.Context(), e2eeDeviceAccount(c), request.ProposalID)
		if err != nil {
			failE2EEConversation(c, err)
			return
		}
		if !requestE2EEPilotKeys(c).allows(proposal.PeerUserID) {
			failE2EEConversation(c, repository.ErrE2EENotAvailable)
			return
		}
		proposal, err = repo.SignProposal(c.Request.Context(), e2eeDeviceAccount(c), request.ProposalID, request.DeviceID, request.Signature)
		if err != nil {
			failE2EEConversation(c, err)
			return
		}
		response.OK(c, proposal)
	})
}

func isCanonicalUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func failE2EEConversation(c *gin.Context, err error) {
	switch {
	case errors.Is(err, repository.ErrE2EESession):
		response.Fail(c, http.StatusForbidden, "当前登录态无法使用加密会话，请重新登录后再试")
	case errors.Is(err, repository.ErrE2EEInvalid):
		response.Fail(c, http.StatusBadRequest, "加密会话参数无效")
	case errors.Is(err, repository.ErrE2EEForbidden):
		response.Fail(c, http.StatusForbidden, "加密设备未授权或签名无效")
	case errors.Is(err, repository.ErrE2EENotAvailable), errors.Is(err, repository.ErrE2EEProposalUnavailable):
		response.Fail(c, http.StatusNotFound, "加密会话不可用")
	case errors.Is(err, repository.ErrE2EEConflict):
		response.Fail(c, http.StatusConflict, "加密会话状态已变化，请重新核对设备")
	default:
		response.Fail(c, http.StatusInternalServerError, "暂时无法处理加密会话")
	}
}
