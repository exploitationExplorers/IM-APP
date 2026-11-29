package repository

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
)

// MobileDeliveryRange is inclusive at both ends. PostgreSQL stores it as a
// discrete range and merges adjacent or overlapping acknowledgements.
type MobileDeliveryRange struct {
	ConversationID string `json:"conversationId"`
	First          int64  `json:"first"`
	Last           int64  `json:"last"`
}

func (r *IMSessionRepo) withMobileDelivery(ctx context.Context, userID, sessionID string, work func(pgx.Tx) error) error {
	if sessionID == "" {
		return ErrMobileSessionInactive
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var active int
	err = tx.QueryRow(ctx, `SELECT 1 FROM auth_sessions
		WHERE user_id=$1::uuid AND id=$2::uuid AND revoked_at IS NULL AND expires_at > clock_timestamp()
		AND im_mobile_token_epoch IS NOT NULL FOR SHARE`, userID, sessionID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMobileSessionInactive
	}
	if err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *IMSessionRepo) AcknowledgeMobileDelivery(ctx context.Context, userID, sessionID string, ranges []MobileDeliveryRange) error {
	ordered := slices.Clone(ranges)
	slices.SortFunc(ordered, func(a, b MobileDeliveryRange) int { return cmp.Compare(a.ConversationID, b.ConversationID) })
	return r.withMobileDelivery(ctx, userID, sessionID, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, row := range ordered {
			batch.Queue(`INSERT INTO im_mobile_delivery (user_id, conversation_id, received)
				VALUES ($1::uuid, $2, int8multirange(int8range($3::bigint, $4::bigint, '[]')))
				ON CONFLICT (user_id, conversation_id) DO UPDATE
				SET received = im_mobile_delivery.received + excluded.received`,
				userID, row.ConversationID, row.First, row.Last)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
}

func (r *IMSessionRepo) MobileDeliveryPage(ctx context.Context, userID, sessionID string, after MobileDeliveryRange, limit int) ([]MobileDeliveryRange, error) {
	result := make([]MobileDeliveryRange, 0, limit)
	err := r.withMobileDelivery(ctx, userID, sessionID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT conversation_id, lower(span), upper(span)-1
			FROM im_mobile_delivery, LATERAL unnest(received) AS span
			WHERE user_id=$1::uuid AND conversation_id >= $2
			AND (conversation_id, lower(span)) > ($2, $3)
			ORDER BY conversation_id, lower(span) LIMIT $4`, userID, after.ConversationID, after.First, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row MobileDeliveryRange
			if err := rows.Scan(&row.ConversationID, &row.First, &row.Last); err != nil {
				return err
			}
			result = append(result, row)
		}
		return rows.Err()
	})
	return result, err
}
