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

func RegisterE2EEDeviceRoutes(auth *gin.RouterGroup, repo repository.E2EEDeviceRepo, pilot E2EEPilotSource, redis *infra.Redis) {
	if pilot == nil {
		return
	}
	sessions := repository.IMSessionRepo{DB: repo.DB}
	devices := auth.Group("/e2ee/devices", requireE2EEPilot(pilot))
	devices.GET("", func(c *gin.Context) {
		var deviceID string
		if c.Request.URL.RawQuery != "" {
			query, err := url.ParseQuery(c.Request.URL.RawQuery)
			values := query["deviceId"]
			if err != nil || len(query) != 1 || len(values) != 1 {
				failE2EEDevice(c, repository.ErrE2EEInvalid)
				return
			}
			id, err := uuid.Parse(values[0])
			if err != nil || id == uuid.Nil || id.String() != values[0] {
				failE2EEDevice(c, repository.ErrE2EEInvalid)
				return
			}
			deviceID = id.String()
		}
		account := e2eeDeviceAccount(c)
		if account.SessionID == "" {
			failE2EEDevice(c, repository.ErrE2EESession)
			return
		}
		active, err := sessions.Active(c.Request.Context(), account.UserID, account.SessionID)
		if err != nil || !active {
			if err == nil {
				err = repository.ErrE2EESession
			}
			failE2EEDevice(c, err)
			return
		}
		directory, err := repo.List(c.Request.Context(), account.UserID, deviceID)
		if err != nil {
			failE2EEDevice(c, err)
			return
		}
		response.OK(c, directory)
	})
	limit := middleware.RateLimitIP(redis, 60, time.Minute, "e2ee-device-write")
	devices.POST("/challenges", limit, func(c *gin.Context) {
		var request repository.E2EEDeviceRequest
		if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil {
			failE2EEDevice(c, repository.ErrE2EEInvalid)
			return
		}
		account := e2eeDeviceAccount(c)
		challenge, err := repo.Prepare(c.Request.Context(), account, requestE2EEPilotKeys(c)[account.UserID], request)
		if err != nil {
			failE2EEDevice(c, err)
			return
		}
		response.OK(c, challenge)
	})
	for _, action := range []string{repository.E2EEDeviceRegister, repository.E2EEDeviceAuthorize, repository.E2EEDeviceRevoke} {
		devices.POST("/"+action, limit, func(c *gin.Context) {
			var request struct {
				Token     []byte `json:"challengeToken"`
				Signature []byte `json:"signature"`
			}
			if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil {
				failE2EEDevice(c, repository.ErrE2EEInvalid)
				return
			}
			account := e2eeDeviceAccount(c)
			revision, err := repo.Apply(c.Request.Context(), account, requestE2EEPilotKeys(c)[account.UserID], action, request.Token, request.Signature)
			if err != nil {
				failE2EEDevice(c, err)
				return
			}
			response.OK(c, gin.H{"revision": revision})
		})
	}
	peer := auth.Group("/e2ee", middleware.RateLimitIP(redis, 120, time.Minute, "e2ee-peer-devices"), requireE2EEPilot(pilot))
	peer.GET("/peer-devices", func(c *gin.Context) {
		query, parseErr := url.ParseQuery(c.Request.URL.RawQuery)
		values, ok := query["userId"]
		if parseErr != nil || !ok || len(values) != 1 || len(query) != 1 || c.Request.ContentLength > 0 ||
			len(c.Request.TransferEncoding) > 0 || (c.Request.Body != nil && c.Request.Body != http.NoBody) {
			failE2EEDevice(c, repository.ErrE2EEInvalid)
			return
		}
		peerID, idErr := uuid.Parse(values[0])
		if idErr != nil || peerID == uuid.Nil || peerID.String() != values[0] {
			failE2EEDevice(c, repository.ErrE2EEInvalid)
			return
		}
		if !requestE2EEPilotKeys(c).allows(values[0]) {
			response.Fail(c, http.StatusNotFound, "加密联系人未找到")
			return
		}
		result, err := repo.PeerDevices(c.Request.Context(), e2eeDeviceAccount(c), values[0])
		if err != nil {
			failE2EEDevice(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		response.OK(c, result)
	})
}

func e2eeDeviceAccount(c *gin.Context) repository.E2EEDeviceAccount {
	return repository.E2EEDeviceAccount{UserID: middleware.UserID(c), SessionID: middleware.SessionID(c), CredentialVersion: middleware.CredentialVersion(c)}
}

func failE2EEDevice(c *gin.Context, err error) {
	switch {
	case errors.Is(err, repository.ErrE2EESession):
		response.Fail(c, http.StatusForbidden, "当前登录态无法使用加密设备，请重新登录后再试")
	case errors.Is(err, repository.ErrE2EEInvalid):
		response.Fail(c, http.StatusBadRequest, "设备操作参数无效")
	case errors.Is(err, repository.ErrE2EEForbidden):
		response.Fail(c, http.StatusForbidden, "设备操作未授权")
	case errors.Is(err, repository.ErrE2EENotAvailable):
		response.Fail(c, http.StatusNotFound, "加密联系人未找到")
	case errors.Is(err, repository.ErrE2EEPackageUnavailable):
		response.Fail(c, http.StatusConflict, "对方设备暂无可用加密密钥包")
	case errors.Is(err, repository.ErrE2EEConflict):
		response.Fail(c, http.StatusConflict, "操作状态已变化或请求已失效")
	case errors.Is(err, repository.ErrE2EECapacity):
		response.Fail(c, http.StatusTooManyRequests, "操作已达试点限额")
	default:
		response.Fail(c, http.StatusInternalServerError, "暂时无法处理设备操作")
	}
}
