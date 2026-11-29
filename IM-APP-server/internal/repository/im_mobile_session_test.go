package repository

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMobileIMSessionPostgres(t *testing.T) {
	dsn := os.Getenv("IM_APP_MOBILE_SESSION_TEST_DSN")
	if dsn == "" {
		t.Skip("set IM_APP_MOBILE_SESSION_TEST_DSN to a fresh isolated local PostgreSQL database")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgres" || u.Hostname() != "127.0.0.1" || u.Port() == "" ||
		u.User == nil || u.User.Username() != "mobile_test" || u.Path != "/imapp_mobile_session" || u.RawQuery != "sslmode=disable" {
		t.Fatal("isolated local mobile_test database required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE auth_sessions (id UUID PRIMARY KEY, user_id UUID NOT NULL, platform TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL, expires_at TIMESTAMPTZ NOT NULL, revoked_at TIMESTAMPTZ)`)
	migration, err := os.ReadFile("../../migrations/071_mobile_im_sessions.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(`CREATE TABLE users (id UUID PRIMARY KEY)`)
	deliveryMigration, err := os.ReadFile("../../migrations/072_mobile_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(deliveryMigration))

	const user = "00000000-0000-4000-8000-000000000001"
	const phoneA = "00000000-0000-4000-8000-000000000002"
	const phoneB = "00000000-0000-4000-8000-000000000003"
	const browser = "00000000-0000-4000-8000-000000000004"
	const delayed = "00000000-0000-4000-8000-000000000005"
	exec(`INSERT INTO users VALUES ($1)`, user)
	for i, sid := range []string{phoneA, browser, delayed, phoneB} {
		// The browser imitates the old UA-based iPhone classification.
		exec(`INSERT INTO auth_sessions VALUES ($1,$2,'ios',now()+$3*interval '1 minute',now()+interval '1 day',NULL)`, sid, user, i)
	}
	r := &IMSessionRepo{DB: pool}
	kicks := 0
	kick := func() error { kicks++; return nil }
	var iosEpoch string
	if err := r.WithMobileSession(ctx, user, phoneA, 1, kick, func(epoch string) error { iosEpoch = epoch; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := r.WithMobileSession(ctx, user, phoneA, 1, kick, func(epoch string) error {
		if epoch != iosEpoch {
			t.Fatalf("repeated bootstrap changed epoch %q", epoch)
		}
		return nil
	}); err != nil || kicks != 1 {
		t.Fatalf("repeat: kicks=%d err=%v", kicks, err)
	}

	if active, err := r.ActiveMobilePush(ctx, user, phoneA); !active || err != nil {
		t.Fatalf("iOS current push registration active=%v err=%v", active, err)
	}

	const chat = "sg_11111111111111111111111111111111"
	ack := []MobileDeliveryRange{{chat, 1, 2}, {chat, 5, 5}, {chat, 2, 3}}
	if err := r.AcknowledgeMobileDelivery(ctx, user, phoneA, ack); err != nil {
		t.Fatal(err)
	}
	if err := r.AcknowledgeMobileDelivery(ctx, user, browser, []MobileDeliveryRange{{chat, 4, 4}}); !errors.Is(err, ErrMobileSessionInactive) {
		t.Fatalf("browser modified mobile delivery: %v", err)
	}

	partial := errors.New("gateway unavailable")
	if err := r.WithMobileSession(ctx, user, phoneB, 2, func() error { return partial }, func(string) error {
		t.Fatal("pending takeover issued a credential")
		return nil
	}); !errors.Is(err, partial) {
		t.Fatalf("expected pending takeover, got %v", err)
	}
	for sid, expected := range map[string]bool{phoneA: false, phoneB: true, browser: true} {
		active, err := r.Active(ctx, user, sid)
		if active != expected || err != nil {
			t.Fatalf("session %s active=%v err=%v", sid, active, err)
		}
	}
	if active, err := r.ActiveMobilePush(ctx, user, phoneA); active || err != nil {
		t.Fatalf("superseded iOS push registration active=%v err=%v", active, err)
	}

	for _, old := range []string{phoneA, delayed} {
		if err := r.WithMobileSession(ctx, user, old, 1, kick, func(string) error { return nil }); !errors.Is(err, ErrMobileSessionInactive) {
			t.Fatalf("stale session %s: %v", old, err)
		}
	}
	var failedEpoch string
	if err := r.WithMobileSession(ctx, user, phoneB, 2, kick, func(epoch string) error { failedEpoch = epoch; return partial }); !errors.Is(err, partial) {
		t.Fatalf("expected signing failure, got %v", err)
	}
	if err := r.WithMobileSession(ctx, user, phoneB, 2, kick, func(epoch string) error {
		if epoch == "" || epoch == iosEpoch || epoch == failedEpoch {
			t.Fatalf("takeover reused epoch %q", epoch)
		}
		return nil
	}); err != nil || kicks != 3 {
		t.Fatalf("retry: kicks=%d err=%v", kicks, err)
	}
	if err := r.AcknowledgeMobileDelivery(ctx, user, phoneA, []MobileDeliveryRange{{chat, 4, 4}}); !errors.Is(err, ErrMobileSessionInactive) {
		t.Fatalf("old phone modified delivery after takeover: %v", err)
	}
	page, err := r.MobileDeliveryPage(ctx, user, phoneB, MobileDeliveryRange{}, 1)
	if err != nil || len(page) != 1 || page[0] != (MobileDeliveryRange{chat, 1, 3}) {
		t.Fatalf("first delivery page = %v, err = %v", page, err)
	}
	page, err = r.MobileDeliveryPage(ctx, user, phoneB, page[0], 1)
	if err != nil || len(page) != 1 || page[0] != (MobileDeliveryRange{chat, 5, 5}) {
		t.Fatalf("second delivery page = %v, err = %v", page, err)
	}

}
