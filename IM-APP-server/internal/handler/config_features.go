package handler

import (
	"im-app-server/internal/repository"
	"im-app-server/internal/response"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ConfigHandler 把后台功能开关读给已登录客户端。
type ConfigHandler struct {
	DB *pgxpool.Pool
}

func (h *ConfigHandler) Features(c *gin.Context) {
	response.OK(c, gin.H{"groupCacheSync": repository.GroupCacheSyncEnabled(c.Request.Context(), h.DB)})
}
