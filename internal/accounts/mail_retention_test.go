package accounts

import (
	"context"
	"testing"
	"time"
)

func TestPurgeExpiredRemovesExpiredPendingMailDomainsAndOldOutboundEvents(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	hash, err := HashPassword("fictional-mail-purge-pw-1234")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	_, tokenHash, err := NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	user, err := store.Register(ctx, "mail-purge-retention@example.test", hash, tokenHash, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, user.ID)
	})

	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes)
		VALUES ('mb_purge_00000000001', $1, 'sub_purge_0000000001', 'mail-purge@mail.example.test', 1048576)
	`, user.ID); err != nil {
		t.Fatalf("seed mailbox: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_custom_domains (id, mailbox_id, domain, verification_token, status, expires_at)
		VALUES
			('cd_purge_expired_001', 'mb_purge_00000000001', 'expired-purge.example.test', '0123456789abcdef0123456789abcdef', 'pending_dns', $1),
			('cd_purge_active_0001', 'mb_purge_00000000001', 'active-purge.example.test', 'abcdef0123456789abcdef0123456789', 'pending_dns', $2)
	`, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(24*time.Hour)); err != nil {
		t.Fatalf("seed custom domains: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_outbound_events (id, mailbox_id, event_type, recipient_count, occurred_at)
		VALUES
			('ev_purge_old_0000001', 'mb_purge_00000000001', 'sent', 1, $1),
			('ev_purge_fresh_00001', 'mb_purge_00000000001', 'sent', 1, $2)
	`, time.Now().UTC().Add(-31*24*time.Hour), time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("seed outbound events: %v", err)
	}

	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}

	var expiredDomains, activeDomains int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_custom_domains WHERE id = 'cd_purge_expired_001'`).Scan(&expiredDomains); err != nil || expiredDomains != 0 {
		t.Fatalf("expired pending domain count = %d err=%v, want 0", expiredDomains, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_custom_domains WHERE id = 'cd_purge_active_0001'`).Scan(&activeDomains); err != nil || activeDomains != 1 {
		t.Fatalf("active pending domain count = %d err=%v, want 1", activeDomains, err)
	}
	var oldEvents, freshEvents int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_outbound_events WHERE id = 'ev_purge_old_0000001'`).Scan(&oldEvents); err != nil || oldEvents != 0 {
		t.Fatalf("old outbound event count = %d err=%v, want 0", oldEvents, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_outbound_events WHERE id = 'ev_purge_fresh_00001'`).Scan(&freshEvents); err != nil || freshEvents != 1 {
		t.Fatalf("fresh outbound event count = %d err=%v, want 1", freshEvents, err)
	}
}
