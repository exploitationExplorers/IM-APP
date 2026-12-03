package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

var ErrPasswordUnchanged = errors.New("new password matches current password")

// ResetPasswordAndRevoke serializes with IM issuance and commits the password and
// session changes together. The users row also serializes password login creation.
func (r *IMSessionRepo) ResetPasswordAndRevoke(ctx context.Context, userID, password string, disconnect func()) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return r.WithAccountLock(ctx, userID, func(tx pgx.Tx) error {
		var oldHash string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(password_hash, '') FROM users
			WHERE id=$1::uuid AND status <> 'cancelled' AND canceled_at IS NULL FOR UPDATE`, userID).Scan(&oldHash); err != nil {
			return err
		}
		if bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(password)) == nil {
			return ErrPasswordUnchanged
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$2, password_set=true,
			credential_version=gen_random_uuid(), updated_at=now() WHERE id=$1::uuid`, userID, string(hash)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=now()
			WHERE user_id=$1::uuid AND revoked_at IS NULL`, userID); err != nil {
			return err
		}
		// Hold the same lock used for IM issuance until the kick completes.
		if disconnect != nil {
			disconnect()
		}
		return nil
	})
}
