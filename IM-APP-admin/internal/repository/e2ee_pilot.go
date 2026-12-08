package repository

import (
	"context"
	"encoding/json"
	"errors"

	"im-app-admin/internal/middleware"
	"im-app-admin/internal/models"

	"github.com/jackc/pgx/v5"
)

const e2eePilotKey = "e2ee.pilot"

var ErrPilotAccountUnknown = errors.New("encryption pilot account does not exist")

func (r *OpsRepo) GetE2EEPilot(ctx context.Context) (models.E2EEPilot, error) {
	pilot := models.E2EEPilot{Accounts: []models.E2EEPilotAccount{}}
	var raw string
	err := r.DB.QueryRow(ctx, `SELECT value FROM app_configs WHERE key=$1`, e2eePilotKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return pilot, nil
	}
	if err != nil {
		return pilot, err
	}
	err = json.Unmarshal([]byte(raw), &pilot)
	return pilot, err
}

func (r *OpsRepo) SetE2EEPilot(ctx context.Context, pilot models.E2EEPilot, audit middleware.AuditLog) error {
	raw, err := json.Marshal(pilot)
	if err != nil {
		return err
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if pilot.Enabled {
		for _, account := range pilot.Accounts {
			var exists bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1::uuid AND status='active' AND canceled_at IS NULL)`, account.UserID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrPilotAccountUnknown
			}
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO app_configs (key, value) VALUES ($1,$2)
		ON CONFLICT (key) DO UPDATE SET value=excluded.value, updated_at=now()`, e2eePilotKey, string(raw)); err != nil {
		return err
	}
	audit.ResourceID = e2eePilotKey
	audit.After = string(raw)
	if err = insertAudit(ctx, tx, &audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
