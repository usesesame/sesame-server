package admin

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func seedAdminViewAccount(t *testing.T, db *sql.DB, id, username, email string, verified bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, id); err != nil {
		t.Fatalf("clear %s: %v", id, err)
	}
	var name, contact any
	if username != "" {
		name = username
	}
	if email != "" {
		contact = email
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_accounts (id, username, email, password_hash, beta_access, beta_granted_at, email_verified_at)
		VALUES ($1, $2, $3, 'fictional-admin-view-hash', TRUE, NOW(), CASE WHEN $4::boolean THEN NOW() ELSE NULL END)
	`, id, name, contact, verified); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id)
	})
}

func TestAdminSeesUsernameAccountsAsReady(t *testing.T) {
	store, db := ticketTestStore(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ('names-admin', 'names-admin@example.invalid', 'test', 'super', TRUE)`); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	actor := Account{ID: "names-admin", Email: "names-admin@example.invalid", Role: RoleSuper}

	before, err := store.Overview(ctx, actor.Role)
	if err != nil {
		t.Fatalf("overview before: %v", err)
	}
	seedAdminViewAccount(t, db, "acct-admin-name", "fictional-lark", "", false)
	seedAdminViewAccount(t, db, "acct-admin-legacy", "", "admin-legacy@example.invalid", false)
	after, err := store.Overview(ctx, actor.Role)
	if err != nil {
		t.Fatalf("overview after: %v", err)
	}
	if after.Users-before.Users != 2 || after.UnverifiedUsers-before.UnverifiedUsers != 1 {
		t.Fatalf("overview moved from %+v to %+v", before, after)
	}

	found, err := store.Users(ctx, "Fictional-Lark")
	if err != nil {
		t.Fatalf("users: %v", err)
	}
	if len(found) != 1 || found[0].ID != "acct-admin-name" || found[0].Username != "fictional-lark" || found[0].Email != "" || !found[0].Ready || found[0].EmailVerified {
		t.Fatalf("users = %+v", found)
	}
	detail, err := store.User(ctx, "acct-admin-name")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	if detail.Username != "fictional-lark" || detail.Email != "" || !detail.Ready {
		t.Fatalf("user detail = %+v", detail.UserSummary)
	}

	if err := store.SetOwnerReleaseRingMember(ctx, actor, "acct-admin-name", true, "test-ip"); err != nil {
		t.Fatalf("owner ring for a username account: %v", err)
	}
	if err := store.SetOwnerReleaseRingMember(ctx, actor, "acct-admin-legacy", true, "test-ip"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("owner ring for an unverified account = %v, want ErrNotAllowed", err)
	}
	if err := store.SetOwnerReleaseRingMember(ctx, actor, "acct-admin-name", false, "test-ip"); err != nil {
		t.Fatalf("leave owner ring: %v", err)
	}
}

func TestAdminNoticesToAUsernameAccountWithNoEmailStillApply(t *testing.T) {
	store, db := ticketTestStore(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ('names-notice-admin', 'names-notice@example.invalid', 'test', 'super', TRUE)`); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	actor := Account{ID: "names-notice-admin", Email: "names-notice@example.invalid", Role: RoleSuper}
	seedAdminViewAccount(t, db, "acct-admin-notice", "fictional-notice", "", false)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes)
		VALUES ('mailbox-admin-notice-0001', 'acct-admin-notice', 'sub-admin-notice', 'fictional-notice@mail.example.test', 1024)
	`); err != nil {
		t.Fatalf("seed mailbox: %v", err)
	}

	var sent []string
	send := func(_ *sql.Tx, email string) error {
		sent = append(sent, email)
		return nil
	}
	if err := store.WarnUser(ctx, actor, "acct-admin-notice", "fictional reason", "test-ip", send); err != nil {
		t.Fatalf("warn: %v", err)
	}
	if err := store.SetMailOutboundPausedWithNotice(ctx, actor, "acct-admin-notice", true, "spam", "test-ip", RestrictionNotice{Source: "staff", Send: send}); err != nil {
		t.Fatalf("pause mail: %v", err)
	}
	if err := store.SetSuspendedWithNotice(ctx, actor, "acct-admin-notice", true, "fictional reason", "test-ip", RestrictionNotice{Source: "staff", Send: send}); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if len(sent) != 3 || sent[0] != "" || sent[1] != "" || sent[2] != "" {
		t.Fatalf("notices went to %q, want three with no address", sent)
	}
}
