package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type OfficialAnnouncementsRepo struct{ DB *pgxpool.Pool }

type OfficialAnnouncement struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"publishedAt"`
}

type OfficialAnnouncementPage struct {
	Items        []OfficialAnnouncement `json:"items"`
	NextBeforeID int64                  `json:"nextBeforeId"`
	Unread       int                    `json:"unread"`
	Pinned       bool                   `json:"pinned"`
}

func (r OfficialAnnouncementsRepo) List(ctx context.Context, userID string, before int64, limit int) (OfficialAnnouncementPage, error) {
	page := OfficialAnnouncementPage{Items: []OfficialAnnouncement{}}
	rows, err := r.DB.Query(ctx, `WITH unread AS (
		SELECT count(*) AS count FROM official_announcements WHERE withdrawn_at IS NULL AND id >
		COALESCE((SELECT through_id FROM official_announcement_reads WHERE user_id = $1), 0)
	)
	SELECT item.id, item.title, item.body, item.published_at, unread.count,
 COALESCE((SELECT value = 'true' FROM app_configs WHERE key = 'official-announcements.pinned'), false)
 FROM unread
	LEFT JOIN LATERAL (
		SELECT id, title, body, published_at FROM official_announcements
		WHERE withdrawn_at IS NULL AND ($2::bigint = 0 OR id < $2) ORDER BY id DESC LIMIT $3
	) item ON true ORDER BY item.id DESC`, userID, before, limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var id *int64
		var title, body *string
		var publishedAt *time.Time
		if err := rows.Scan(&id, &title, &body, &publishedAt, &page.Unread, &page.Pinned); err != nil {
			return page, err
		}
		if id != nil {
			page.Items = append(page.Items, OfficialAnnouncement{*id, *title, *body, *publishedAt})
		}
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.NextBeforeID = page.Items[limit-1].ID
	}
	return page, rows.Err()
}

func (r OfficialAnnouncementsRepo) MarkRead(ctx context.Context, userID string, throughID int64) (bool, error) {
	result, err := r.DB.Exec(ctx, `INSERT INTO official_announcement_reads (user_id, through_id)
		SELECT $1, id FROM official_announcements WHERE id = $2
		ON CONFLICT (user_id) DO UPDATE SET through_id = GREATEST(official_announcement_reads.through_id, excluded.through_id)`, userID, throughID)
	return result.RowsAffected() == 1, err
}
