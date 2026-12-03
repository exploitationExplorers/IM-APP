package repository_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"im-app-server/internal/repository"
)

func TestOfficialAnnouncementsKeepReadProgressPerAccount(t *testing.T) {
	pool := friendTestPool(t) // This fixture supplies two active accounts in an isolated schema.
	ctx := context.Background()
	for _, name := range []string{"059_app_configs_table.sql", "074_official_announcements.sql"} {
		migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := pool.Exec(ctx, string(migration)); err != nil {
				t.Fatal(err)
			}
		}
	}
	repo := repository.OfficialAnnouncementsRepo{DB: pool}
	publish := func(title string) int64 {
		t.Helper()
		var id int64
		const sql = `INSERT INTO official_announcements(title, body, published_by, request_key)
			VALUES ($1, '公告正文', $2, gen_random_uuid()) RETURNING id`
		if err := pool.QueryRow(ctx, sql, title, friendOther).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	list := func(user string, before int64, limit int) repository.OfficialAnnouncementPage {
		t.Helper()
		page, err := repo.List(ctx, user, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	mark := func(user string, id int64, want bool) {
		t.Helper()
		if result, err := repo.MarkRead(ctx, user, id); err != nil || result != want {
			t.Fatalf("mark read %d: got %v, %v, want %v", id, result, err, want)
		}
	}
	if page := list(friendCaller, 0, 1); page.Items == nil || len(page.Items) != 0 || page.Unread != 0 || page.Pinned {
		t.Fatalf("empty channel: %+v", page)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_configs (key, value) VALUES ('official-announcements.pinned', 'true')`); err != nil {
		t.Fatal(err)
	}
	if page := list(friendTarget, 0, 1); !page.Pinned {
		t.Fatalf("channel pin not returned without announcements: %+v", page)
	}
	first := publish("维护通知")
	second := publish("升级通知")
	page := list(friendCaller, 0, 1)
	if len(page.Items) != 1 || page.Items[0].ID != second || page.NextBeforeID != second || page.Unread != 2 || !page.Pinned {
		t.Fatalf("first page: %+v", page)
	}
	page = list(friendCaller, page.NextBeforeID, 1)
	if len(page.Items) != 1 || page.Items[0].ID != first || page.NextBeforeID != 0 {
		t.Fatalf("history: %+v", page)
	}
	third := publish("恢复通知")
	mark(friendCaller, second, true) // A publication after opening the channel stays unread.
	mark(friendCaller, first, true)  // An older request cannot move the cursor backwards.
	mark(friendCaller, third+100, false)
	if caller, target := list(friendCaller, 0, 3), list(friendTarget, 0, 3); caller.Unread != 1 || target.Unread != 3 {
		t.Fatalf("per-user unread: caller=%d target=%d", caller.Unread, target.Unread)
	}
	if _, err := pool.Exec(ctx, `UPDATE official_announcements SET withdrawn_at = now() WHERE id = $1`, third); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE app_configs SET value = 'false' WHERE key = 'official-announcements.pinned'`); err != nil {
		t.Fatal(err)
	}
	page = list(friendCaller, 0, 3)
	if page.Pinned || page.Unread != 0 || len(page.Items) != 2 || page.Items[0].ID != second {
		t.Fatalf("withdrawn announcement visible: %+v", page)
	}
}
