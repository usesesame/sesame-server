package accounts

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestAccountActivityIsGoneAfterNinetyDays(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	seedSecurityAccount(t, db, "acct-activity-age", true)
	for _, event := range []AccountEvent{
		{ID: "activity-age-recent", CreatedAt: now.Add(-89 * 24 * time.Hour)},
		{ID: "activity-age-old", CreatedAt: now.Add(-91 * 24 * time.Hour)},
		{ID: "activity-age-saved-for-longer", CreatedAt: now.Add(-91 * 24 * time.Hour), ExpiresAt: now.Add(89 * 24 * time.Hour)},
	} {
		event.AccountID, event.Type = "acct-activity-age", "sign_in"
		if err := store.RecordAccountEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_account_events WHERE account_id = 'acct-activity-age'`); got != 1 {
		t.Fatalf("%d events are stored, want only the recent one", got)
	}
	events, err := store.AccountEvents(ctx, "acct-activity-age", 10)
	if err != nil || len(events) != 1 || events[0].ID != "activity-age-recent" {
		t.Fatalf("activity after 90 days = %+v, %v", events, err)
	}
	if !events[0].ExpiresAt.Equal(events[0].CreatedAt.Add(90 * 24 * time.Hour)) {
		t.Fatalf("an event from %v is kept until %v", events[0].CreatedAt, events[0].ExpiresAt)
	}
}

func TestTheLastUseOfABrowserOrDesktopIsStoredAsADay(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const accountID = "acct-last-use"
	seedSecurityAccount(t, db, accountID, true)
	expires := time.Now().Add(time.Hour)
	session, inserted, desktop := bytes.Repeat([]byte{0x71}, 32), bytes.Repeat([]byte{0x72}, 32), bytes.Repeat([]byte{0x73}, 32)

	requireDay := func(after, query string, token []byte) {
		t.Helper()
		var onlyADay bool
		if err := db.QueryRowContext(ctx, query, token).Scan(&onlyADay); err != nil {
			t.Fatalf("%s: %v", after, err)
		}
		if !onlyADay {
			t.Errorf("%s stores the time of the last use", after)
		}
	}
	const sessionDay = `SELECT last_seen_at = date_trunc('day', NOW(), 'UTC') FROM sesame_sessions WHERE token_hash = $1`
	const desktopDay = `SELECT last_seen_at = date_trunc('day', NOW(), 'UTC') FROM sesame_desktop_connections WHERE token_hash = $1`

	if err := store.CreateSession(ctx, accountID, securityGenerationOf(t, db, accountID), session, expires, "Firefox on Linux"); err != nil {
		t.Fatal(err)
	}
	requireDay("signing in", sessionDay, session)
	if _, _, err := store.SessionForToken(ctx, session); err != nil {
		t.Fatal(err)
	}
	requireDay("using the account", sessionDay, session)
	if err := store.MarkSessionAuthenticated(ctx, session, time.Now()); err != nil {
		t.Fatal(err)
	}
	requireDay("entering the password again", sessionDay, session)
	if err := store.ConfirmSession(ctx, session, time.Now()); err != nil {
		t.Fatal(err)
	}
	requireDay("confirming for Mail", sessionDay, session)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := insertSessionTx(ctx, tx, accountID, inserted, expires, "Firefox on Linux", time.Now()); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	requireDay("signing in with a second step", sessionDay, inserted)

	code := issueDesktopLinkCode(t, store, db, accountID, 0x74)
	linked, err := store.RedeemDesktopLink(ctx, code, "Fictional desktop", desktop, expires)
	if err != nil {
		t.Fatal(err)
	}
	if linked.LastSeenAt.Hour() != 0 || linked.LastSeenAt.Minute() != 0 {
		t.Errorf("linking a desktop answers with %v", linked.LastSeenAt)
	}
	requireDay("linking a desktop", desktopDay, desktop)
	if _, err := store.HeartbeatDesktopConnection(ctx, desktop, DesktopHeartbeat{ProtocolVersion: 1, BrowserHelperObserved: true}); err != nil {
		t.Fatal(err)
	}
	requireDay("a desktop checking in", desktopDay, desktop)
	requireDay("a browser helper checking in", `SELECT browser_helper_last_observed_at = date_trunc('day', NOW(), 'UTC') FROM sesame_desktop_connections WHERE token_hash = $1`, desktop)
}

func TestCleanupKeepsOnlyTheDayOfEarlierLastUses(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const accountID = "acct-earlier-use"
	seedSecurityAccount(t, db, accountID, true)
	expires := time.Now().Add(time.Hour)
	session, desktop := bytes.Repeat([]byte{0x75}, 32), bytes.Repeat([]byte{0x76}, 32)
	if err := store.CreateSession(ctx, accountID, securityGenerationOf(t, db, accountID), session, expires, "Firefox on Linux"); err != nil {
		t.Fatal(err)
	}
	code := issueDesktopLinkCode(t, store, db, accountID, 0x77)
	if _, err := store.RedeemDesktopLink(ctx, code, "Fictional desktop", desktop, expires); err != nil {
		t.Fatal(err)
	}
	used := time.Date(2026, 11, 3, 21, 14, 9, 0, time.UTC)
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	for _, change := range []struct {
		query string
		args  []any
	}{
		{`UPDATE sesame_sessions SET last_seen_at = $2, authenticated_at = $2 WHERE token_hash = $1`, []any{session, used}},
		{`UPDATE sesame_desktop_connections SET last_seen_at = $2, browser_helper_last_observed_at = $2 WHERE token_hash = $1`, []any{desktop, used}},
		{`INSERT INTO sesame_mail_app_passwords (id, account_id, label, secret_hash, security_generation, last_used_at)
		  VALUES ('fictional-used-password', $1, 'Phone', 'fictional-secret-hash', 0, $2), ('fictional-unused-password', $1, 'Tablet', 'fictional-secret-hash', 0, NULL)`, []any{accountID, used}},
	} {
		if _, err := db.ExecContext(ctx, change.query, change.args...); err != nil {
			t.Fatal(err)
		}
	}

	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}

	for _, check := range []struct {
		name, query string
		arg         any
		want        time.Time
	}{
		{"a browser", `SELECT last_seen_at FROM sesame_sessions WHERE token_hash = $1`, session, day},
		{"a sign-in", `SELECT authenticated_at FROM sesame_sessions WHERE token_hash = $1`, session, used},
		{"a desktop", `SELECT last_seen_at FROM sesame_desktop_connections WHERE token_hash = $1`, desktop, day},
		{"a browser helper", `SELECT browser_helper_last_observed_at FROM sesame_desktop_connections WHERE token_hash = $1`, desktop, day},
		{"an app password", `SELECT last_used_at FROM sesame_mail_app_passwords WHERE id = $1`, "fictional-used-password", day},
	} {
		var stored time.Time
		if err := db.QueryRowContext(ctx, check.query, check.arg).Scan(&stored); err != nil {
			t.Fatalf("%s: %v", check.name, err)
		}
		if !stored.Equal(check.want) {
			t.Errorf("%s keeps %v, want %v", check.name, stored.UTC(), check.want)
		}
	}
	var unused bool
	if err := db.QueryRowContext(ctx, `SELECT last_used_at IS NULL FROM sesame_mail_app_passwords WHERE id = 'fictional-unused-password'`).Scan(&unused); err != nil {
		t.Fatal(err)
	}
	if !unused {
		t.Error("an app password nobody used now has a last use")
	}
}
