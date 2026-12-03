package repository

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"im-app-admin/internal/middleware"
)

func TestOfficialAnnouncementsPinPostgresIntegration(t *testing.T) {
	pool := privacyConfigTestPool(t)
	ctx := context.Background()
	repo := &OpsRepo{DB: pool}
	checkPinned := func(want bool) {
		t.Helper()
		if got, err := repo.OfficialAnnouncementsPinned(ctx); err != nil || got != want {
			t.Fatalf("pinned = %t, err = %v, want %t", got, err, want)
		}
	}
	checkPinned(false)

	audit := middleware.AuditLog{Action: "POST /official-announcements/pin", Resource: "official-announcements", Result: "success"}
	if err := repo.SetOfficialAnnouncementsPinned(ctx, true, audit); err == nil {
		t.Fatal("a missing audit table should fail the write")
	}
	checkPinned(false)

	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "003_admin_rbac.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	for _, pinned := range []bool{true, false} {
		if err := repo.SetOfficialAnnouncementsPinned(ctx, pinned, audit); err != nil {
			t.Fatal(err)
		}
		checkPinned(pinned)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_logs
		WHERE resource_id = $1 AND after_value IN ('{"pinned":true}', '{"pinned":false}')`, officialAnnouncementsPinnedKey).Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit entry count = %d, err = %v", count, err)
	}
}
