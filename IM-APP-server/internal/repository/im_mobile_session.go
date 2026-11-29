package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrMobileSessionInactive = errors.New("mobile IM session inactive or superseded")

type IMSessionRepo struct{ DB *pgxpool.Pool }

func (r *IMSessionRepo) Active(ctx context.Context, userID, sessionID string) (bool, error) {
	var active bool
	err := r.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auth_sessions
		WHERE user_id=$1::uuid AND id=$2::uuid AND revoked_at IS NULL AND expires_at > now())`, userID, sessionID).Scan(&active)
	return active, err
}

func (r *IMSessionRepo) ActiveMobilePush(ctx context.Context, userID, sessionID string) (bool, error) {
	var active bool
	err := r.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auth_sessions
		WHERE user_id=$1::uuid AND id=$2::uuid AND revoked_at IS NULL AND expires_at > now()
		AND im_mobile_platform=1 AND im_mobile_token_epoch IS NOT NULL)`, userID, sessionID).Scan(&active)
	return active, err
}

// WithMobileSession records the new business owner before cross-service work.
// Partial OpenIM failures leave the new session pending. A retry fences both
// platforms again and an older business session cannot resume issuance.
func (r *IMSessionRepo) WithMobileSession(ctx context.Context, userID, sessionID string, platform int,
	takeover func() error, issue func(epoch string) error) error {
	if sessionID == "" {
		return ErrMobileSessionInactive
	}
	if err := r.withAccountLock(ctx, userID, func(tx pgx.Tx) error {
		existing, _, err := readMobileOwner(ctx, tx, userID, sessionID, platform)
		if err != nil || existing != 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=now() WHERE user_id=$1::uuid
			AND id<>$2::uuid AND im_mobile_platform IS NOT NULL AND revoked_at IS NULL`, userID, sessionID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE auth_sessions SET im_mobile_platform=$3
			WHERE user_id=$1::uuid AND id=$2::uuid`, userID, sessionID, platform)
		return err
	}); err != nil {
		return err
	}
	return r.withAccountLock(ctx, userID, func(tx pgx.Tx) error {
		_, epoch, err := readMobileOwner(ctx, tx, userID, sessionID, platform)
		if err != nil {
			return err
		}
		if epoch == "" {
			if err := takeover(); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `UPDATE auth_sessions SET im_mobile_token_epoch=gen_random_uuid()
				WHERE id=$1::uuid RETURNING im_mobile_token_epoch::text`, sessionID).Scan(&epoch); err != nil {
				return err
			}
		}
		// Cache entries for a failed transaction belong to its unique epoch.
		// A retry of a pending takeover cannot reuse those credentials.
		return issue(epoch)
	})
}

func readMobileOwner(ctx context.Context, tx pgx.Tx, userID, sessionID string, platform int) (int, string, error) {
	var existing int
	var epoch string
	var superseded bool
	err := tx.QueryRow(ctx, `SELECT coalesce(s.im_mobile_platform, 0), coalesce(s.im_mobile_token_epoch::text, ''), EXISTS (
		SELECT 1 FROM auth_sessions n WHERE n.user_id = s.user_id AND n.im_mobile_platform IS NOT NULL
		AND (n.created_at, n.id) > (s.created_at, s.id))
		FROM auth_sessions s WHERE s.user_id=$1::uuid AND s.id=$2::uuid
		AND s.revoked_at IS NULL AND s.expires_at > clock_timestamp() FOR UPDATE OF s`, userID, sessionID).Scan(&existing, &epoch, &superseded)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (superseded || (existing != 0 && existing != platform))) {
		return 0, "", ErrMobileSessionInactive
	}
	return existing, epoch, err
}

func (r *IMSessionRepo) withAccountLock(ctx context.Context, userID string, work func(pgx.Tx) error) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 874113))`, userID); err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
