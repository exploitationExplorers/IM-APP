package handler

import (
	"time"

	"im-app-server/internal/infra"
	"im-app-server/internal/middleware"
	"im-app-server/internal/repository"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
)

func RegisterE2EEKeyPackageRoutes(auth *gin.RouterGroup, repo repository.E2EEDeviceRepo, pilot E2EEPilotSource, redis *infra.Redis) {
	if pilot == nil {
		return
	}
	packages := auth.Group("/e2ee/key-packages", middleware.RateLimitIP(redis, 90, time.Minute, "e2ee-key-packages"), requireE2EEPilot(pilot))
	packages.POST("/upload", func(c *gin.Context) {
		var request repository.E2EEPackageUpload
		if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil {
			failE2EEDevice(c, repository.ErrE2EEInvalid)
			return
		}
		stored, err := repo.UploadPackage(c.Request.Context(), e2eeDeviceAccount(c), request)
		if err != nil {
			failE2EEDevice(c, err)
			return
		}
		response.OK(c, gin.H{"packageHash": stored.PackageHash, "available": stored.Available})
	})
	packages.POST("/claim", func(c *gin.Context) {
		var request repository.E2EEPackageClaim
		if c.Request.URL.RawQuery != "" || bindBusinessJSON(c, &request) != nil {
			failE2EEDevice(c, repository.ErrE2EEInvalid)
			return
		}
		if !requestE2EEPilotKeys(c).allows(request.PeerUserID) {
			failE2EEDevice(c, repository.ErrE2EEForbidden)
			return
		}
		result, err := repo.ClaimPackage(c.Request.Context(), e2eeDeviceAccount(c), request)
		if err != nil {
			failE2EEDevice(c, err)
			return
		}
		response.OK(c, result)
	})
}
