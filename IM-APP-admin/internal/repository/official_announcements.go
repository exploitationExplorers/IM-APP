package repository

import (
	"context"
	"strconv"
	"time"

	"im-app-admin/internal/middleware"
)

type OfficialAnnouncement struct {
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	PublishedAt time.Time  `json:"publishedAt"`
	WithdrawnAt *time.Time `json:"withdrawnAt"`
}

func (r *OpsRepo) ListOfficialAnnouncements(ctx context.Context, before int64, limit int) ([]OfficialAnnouncement, error) {
	rows, err := r.DB.Query(ctx, `SELECT id, title, body, published_at, withdrawn_at
		FROM official_announcements WHERE ($1::bigint = 0 OR id < $1) ORDER BY id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []OfficialAnnouncement{}
	for rows.Next() {
		var item OfficialAnnouncement
		if err := rows.Scan(&item.ID, &item.Title, &item.Body, &item.PublishedAt, &item.WithdrawnAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *OpsRepo) PublishOfficialAnnouncement(ctx context.Context, key, title, body string, audit middleware.AuditLog) (int64, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Keep IDs in commit order so advancing a reader's cursor cannot skip a late commit.
	if _, err := tx.Exec(ctx, `LOCK TABLE official_announcements IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx, `WITH published AS (
		INSERT INTO official_announcements (published_by, request_key, title, body) VALUES ($1, $2, $3, $4)
		ON CONFLICT (published_by, request_key) DO NOTHING RETURNING id
	)
	SELECT id FROM published UNION ALL
	SELECT id FROM official_announcements WHERE published_by = $1 AND request_key = $2`, audit.AdminID, key, title, body).Scan(&id)
	if err != nil {
		return 0, err
	}
	audit.ResourceID = strconv.FormatInt(id, 10)
	if err := insertAudit(ctx, tx, &audit); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

func (r *OpsRepo) WithdrawOfficialAnnouncement(ctx context.Context, id int64, audit middleware.AuditLog) (bool, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `UPDATE official_announcements SET withdrawn_at = COALESCE(withdrawn_at, clock_timestamp()) WHERE id = $1`, id)
	if err != nil || result.RowsAffected() == 0 {
		return false, err
	}
	audit.ResourceID = strconv.FormatInt(id, 10)
	if err := insertAudit(ctx, tx, &audit); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

const officialAnnouncementsPinnedKey = "official-announcements.pinned"

func (r *OpsRepo) OfficialAnnouncementsPinned(ctx context.Context) (bool, error) {
	var pinned bool
	err := r.DB.QueryRow(ctx, `SELECT COALESCE((SELECT value = 'true' FROM app_configs WHERE key = $1), false)`, officialAnnouncementsPinnedKey).Scan(&pinned)
	return pinned, err
}

func (r *OpsRepo) SetOfficialAnnouncementsPinned(ctx context.Context, pinned bool, audit middleware.AuditLog) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	value := strconv.FormatBool(pinned)
	if _, err := tx.Exec(ctx, `INSERT INTO app_configs (key, value) VALUES ($1, $2)
  ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = now()`, officialAnnouncementsPinnedKey, value); err != nil {
		return err
	}
	audit.ResourceID = officialAnnouncementsPinnedKey
	audit.After = `{"pinned":` + value + `}`
	if err := insertAudit(ctx, tx, &audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
