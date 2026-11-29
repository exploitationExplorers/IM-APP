package repository

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"
)

// GroupCacheSyncEnabled 读取后台「进群同步」开关。没有这项配置时默认开启。
func GroupCacheSyncEnabled(ctx context.Context, db *pgxpool.Pool) bool {
	if db == nil {
		return true
	}
	var raw string
	if err := db.QueryRow(ctx, `SELECT value FROM app_configs WHERE key = 'feature.flags'`).Scan(&raw); err != nil || raw == "" {
		return true
	}
	var flags struct {
		GroupCacheSync *bool `json:"groupCacheSync"`
	}
	if json.Unmarshal([]byte(raw), &flags) != nil || flags.GroupCacheSync == nil {
		return true
	}
	return *flags.GroupCacheSync
}
