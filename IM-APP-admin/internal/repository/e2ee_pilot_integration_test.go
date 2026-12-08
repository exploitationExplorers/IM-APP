package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"im-app-admin/internal/middleware"
	"im-app-admin/internal/models"
)

func TestE2EEPilotPostgresIntegration(t *testing.T) {
	pool := privacyConfigTestPool(t)
	ctx := context.Background()
	repo := &OpsRepo{DB: pool}
	if _, err := pool.Exec(ctx, `ALTER TABLE users ADD COLUMN status text NOT NULL DEFAULT 'active', ADD COLUMN canceled_at timestamptz`); err != nil {
		t.Fatal(err)
	}
	check := func(enabled bool, accountCount int) {
		t.Helper()
		got, err := repo.GetE2EEPilot(ctx)
		if err != nil || got.Enabled != enabled || len(got.Accounts) != accountCount {
			t.Fatalf("pilot enabled=%v accounts=%d error=%v", got.Enabled, len(got.Accounts), err)
		}
	}
	check(false, 0)
	audit := middleware.AuditLog{Action: "POST /api/admin/v1/e2ee/pilot", Resource: "e2ee", Reason: "pilot test", Result: "success"}
	pilot := models.E2EEPilot{Enabled: true, Accounts: []models.E2EEPilotAccount{
		{UserID: "11111111-1111-4111-8111-111111111111", Fingerprint: strings.Repeat("ab", 32)},
		{UserID: "22222222-2222-4222-8222-222222222222"},
	}}
	if err := repo.SetE2EEPilot(ctx, pilot, audit); err == nil {
		t.Fatal("settings committed without an audit table")
	}
	check(false, 0)
	for _, file := range []string{"003_admin_rbac.sql", "017_e2ee_pilot_permissions.sql"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", file))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SetE2EEPilot(ctx, pilot, audit); err != nil {
		t.Fatal(err)
	}
	check(true, 2)
	if _, err := pool.Exec(ctx, `UPDATE users SET status='banned' WHERE id=$1::uuid`, pilot.Accounts[0].UserID); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetE2EEPilot(ctx, pilot, audit); !errors.Is(err, ErrPilotAccountUnknown) {
		t.Fatalf("enabled pilot accepted unavailable account: %v", err)
	}
	pilot.Enabled = false
	if err := repo.SetE2EEPilot(ctx, pilot, audit); err != nil {
		t.Fatal(err)
	}
	check(false, 2)
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_logs WHERE resource_id=$1 AND result='success'`, e2eePilotKey).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("successful pilot writes audited=%d error=%v", rows, err)
	}
}
