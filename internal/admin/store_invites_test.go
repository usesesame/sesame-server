package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/testdb"
)

func inviteTestStores(t *testing.T) (*Store, *accounts.PostgresStore) {
	t.Helper()
	databaseURL := testdb.URL(t)
	accountStore := testdb.Open(t, accounts.Open)
	lockReleaseTests(t, accountStore.DB())
	store, err := Open(context.Background(), databaseURL, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatalf("open admin store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, accountStore
}

func registrationWithInvite(email, code string) accounts.Registration {
	now := time.Now().UTC()
	return accounts.Registration{
		Email:                 email,
		PasswordHash:          "fictional-unused-hash",
		VerificationTokenHash: accounts.HashSessionToken("fictional-verify-" + email),
		VerificationExpiresAt: now.Add(time.Hour),
		InviteHash:            accounts.HashSessionToken(code),
		TermsAcceptedAt:       now,
		TermsVersion:          "2026-08-18",
		PrivacyAcknowledgedAt: now,
		PrivacyVersion:        "2026-08-18",
	}
}

func TestBetaInviteIsSingleUseExpiringAndAudited(t *testing.T) {
	store, accountStore := inviteTestStores(t)
	ctx := context.Background()
	db := accountStore.DB()
	actor := Account{
		ID:    fmt.Sprintf("invite-admin-%d", time.Now().UnixNano()),
		Email: "invite-admin@example.invalid",
		Role:  RoleSuper,
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'test', 'super', TRUE)`, actor.ID, actor.Email); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	emails := []string{"invite-one@example.invalid", "invite-expired@example.invalid", "invite-bound@example.invalid", "invite-none@example.invalid"}
	t.Cleanup(func() {
		for _, email := range emails {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE email = $1`, email)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE email = $1`, email)
		}
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = $1`, actor.ID)
	})

	code, err := store.CreateBetaInvite(ctx, actor, emails[0], time.Now().UTC().Add(time.Hour), "fictional-ip")
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	if code == "" {
		t.Fatal("create invite returned an empty code")
	}
	var email string
	var maxUses, uses int
	var expires time.Time
	if err := db.QueryRowContext(ctx, `SELECT email, max_uses, uses, expires_at FROM sesame_beta_invites WHERE code_hash = $1`, accounts.HashSessionToken(code)).Scan(&email, &maxUses, &uses, &expires); err != nil {
		t.Fatalf("read invite: %v", err)
	}
	if email != emails[0] || maxUses != 1 || uses != 0 || !expires.After(time.Now()) {
		t.Fatalf("invite = email %q maxUses %d uses %d expires %v", email, maxUses, uses, expires)
	}
	var audited int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE admin_id = $1 AND action = 'user.invite.create' AND target_type = 'invite'`, actor.ID).Scan(&audited); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	if audited != 1 {
		t.Fatalf("audit rows = %d, want 1", audited)
	}
	var detail string
	if err := db.QueryRowContext(ctx, `SELECT detail::text FROM sesame_admin_audit_log WHERE admin_id = $1 AND action = 'user.invite.create'`, actor.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail, "invite-one") || strings.Contains(detail, "@") {
		t.Fatalf("the invite audit entry holds the invitee's email: %s", detail)
	}

	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[0], code)); err != nil {
		t.Fatalf("register with a fresh invite: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT uses FROM sesame_beta_invites WHERE code_hash = $1`, accounts.HashSessionToken(code)).Scan(&uses); err != nil {
		t.Fatalf("read used invite: %v", err)
	}
	if uses != 1 {
		t.Fatalf("invite uses = %d, want 1", uses)
	}
	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[0], code)); err == nil {
		t.Fatal("a replayed invite code registered a second account")
	}

	expiredCode, err := store.CreateBetaInvite(ctx, actor, emails[1], time.Now().UTC().Add(time.Hour), "fictional-ip")
	if err != nil {
		t.Fatalf("create expiring invite: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_beta_invites SET expires_at = NOW() - INTERVAL '1 minute' WHERE code_hash = $1`, accounts.HashSessionToken(expiredCode)); err != nil {
		t.Fatalf("expire invite: %v", err)
	}
	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[1], expiredCode)); !errors.Is(err, accounts.ErrNotEligible) {
		t.Fatalf("an expired invite code = %v", err)
	}
	if err := accountStore.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_beta_invites WHERE code_hash = $1`, accounts.HashSessionToken(expiredCode)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the expired invite was kept: %d %v", left, err)
	}
	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[1], expiredCode)); !errors.Is(err, accounts.ErrNotEligible) {
		t.Fatalf("a purged invite code = %v, want the same answer as an expired one", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_beta_invites WHERE code_hash = $1`, accounts.HashSessionToken(code)).Scan(&left); err != nil || left != 1 {
		t.Fatalf("the used invite that has not expired was purged: %d %v", left, err)
	}
	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[0], code)); !errors.Is(err, accounts.ErrRegistrationNotCreated) {
		t.Fatalf("a used invite after the purge = %v, want the uniform answer", err)
	}

	boundCode, err := store.CreateBetaInvite(ctx, actor, emails[2], time.Now().UTC().Add(time.Hour), "fictional-ip")
	if err != nil {
		t.Fatalf("create bound invite: %v", err)
	}
	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[3], boundCode)); err == nil {
		t.Fatal("an invite bound to another email registered an account")
	}

	if _, err := accountStore.RegisterEligible(ctx, registrationWithInvite(emails[3], "")); err == nil {
		t.Fatal("registration without an invite registered an account in invite mode")
	}
}

func TestAnInviteWithNoAddressAdmitsOneUsernameSignUp(t *testing.T) {
	store, accountStore := inviteTestStores(t)
	ctx := context.Background()
	db := accountStore.DB()
	actor := Account{
		ID:    fmt.Sprintf("invite-admin-open-%d", time.Now().UnixNano()),
		Email: "invite-admin-open@example.invalid",
		Role:  RoleSuper,
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'test', 'super', TRUE)`, actor.ID, actor.Email); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = $1`, actor.ID)
	})
	code, err := store.CreateBetaInvite(ctx, actor, "", time.Now().UTC().Add(time.Hour), "fictional-ip")
	if err != nil || code == "" {
		t.Fatalf("create an invite with no address: %q, %v", code, err)
	}
	hash := accounts.HashSessionToken(code)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE code_hash = $1`, hash)
	})
	var bound bool
	if err := db.QueryRowContext(ctx, `SELECT email IS NOT NULL FROM sesame_beta_invites WHERE code_hash = $1`, hash).Scan(&bound); err != nil || bound {
		t.Fatalf("the invite is bound to an address: %v, %v", bound, err)
	}
	claims, err := names.Open(ctx, db, "fictional-name-pepper-shared-by-database-tests")
	if err != nil || !claims.Ready() {
		t.Fatalf("open claims: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE username LIKE 'fictional-invited-%'`)
	})
	_, codeHash, err := accounts.NewRecoveryCode()
	if err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	now := time.Now().UTC()
	signUp := func(hash []byte, username string, marker byte) error {
		_, err := accountStore.RegisterWithUsername(ctx, accounts.UsernameRegistration{
			Username: username, PasswordHash: "fictional-unused-hash", RecoveryCodeHash: codeHash,
			InviteHash: hash, TermsAcceptedAt: now, TermsVersion: "2026-08-18",
			PrivacyAcknowledgedAt: now, PrivacyVersion: "2026-08-18", Names: claims,
			SessionTokenHash: bytes.Repeat([]byte{marker}, 32), SessionExpiresAt: now.Add(time.Hour), Now: now,
		})
		return err
	}
	if err := signUp(hash, fmt.Sprintf("fictional-invited-%d", now.UnixNano()%100000), 201); err != nil {
		t.Fatalf("sign-up with the invite: %v", err)
	}
	if err := signUp(hash, fmt.Sprintf("fictional-invited-%d", now.UnixNano()%100000+1), 202); !errors.Is(err, accounts.ErrNotEligible) {
		t.Fatalf("a second sign-up with the invite: %v, want ErrNotEligible", err)
	}
	var detail string
	if err := db.QueryRowContext(ctx, `SELECT detail::text FROM sesame_admin_audit_log WHERE admin_id = $1 AND action = 'user.invite.create'`, actor.ID).Scan(&detail); err != nil || !strings.Contains(detail, `"bound": false`) {
		t.Fatalf("audit detail = %q, %v", detail, err)
	}

	reference := func(hash []byte) string { return fmt.Sprintf("%x", sha256.Sum256(hash)) }
	if err := store.RevokeBetaInvite(ctx, actor, reference(hash), ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("revoked a redeemed invitation")
	}
	issue := func(t *testing.T) []byte {
		t.Helper()
		code, err := store.CreateBetaInvite(ctx, actor, "", now.Add(time.Hour), "")
		if err != nil {
			t.Fatal(err)
		}
		key := HashToken(code)
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DELETE FROM sesame_beta_invites WHERE code_hash=$1", key) })
		return key
	}
	t.Run("audit failure rolls back", func(t *testing.T) {
		key := issue(t)
		if err := store.RevokeBetaInvite(ctx, actor, reference(key), "invalid\x00audit"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatal("expected an audit write failure")
		}
		if err := store.RevokeBetaInvite(ctx, actor, reference(key), ""); err != nil {
			t.Fatal("failed audit consumed the grant")
		}
		if err := signUp(key, "fictional-invited-revoked", 203); !errors.Is(err, accounts.ErrNotEligible) {
			t.Fatal("revocation did not prevent registration")
		}
	})
	t.Run("expiry while waiting for the lock", func(t *testing.T) {
		key := issue(t)
		if _, err := db.ExecContext(ctx, `UPDATE sesame_beta_invites SET expires_at=clock_timestamp()+interval '1 second' WHERE code_hash=$1`, key); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `SELECT code_hash FROM sesame_beta_invites WHERE code_hash=$1 FOR UPDATE`, key); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- store.RevokeBetaInvite(ctx, actor, reference(key), "") }()
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			var blocked bool
			if _, err := tx.ExecContext(wait, "SELECT pg_stat_clear_snapshot()"); err != nil {
				t.Fatal(err)
			}
			if err := tx.QueryRowContext(wait, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			time.Sleep(time.Millisecond * 10)
		}
		if _, err := tx.ExecContext(wait, `SELECT pg_sleep_until(expires_at + interval '10 milliseconds') FROM sesame_beta_invites WHERE code_hash=$1`, key); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(<-result, ErrNotFound) {
			t.Fatal("revoked an expired invitation")
		}
		var changed bool
		if err := db.QueryRowContext(ctx, `SELECT revoked_at IS NOT NULL OR EXISTS (
			SELECT 1 FROM sesame_admin_audit_log WHERE action='user.invite.revoke' AND target_id=$2
		) FROM sesame_beta_invites WHERE code_hash=$1`, key, reference(key)).Scan(&changed); err != nil || changed {
			t.Fatal("expired invitation changed or acquired a revocation audit entry")
		}
	})
	t.Run("simultaneous registration and revocation", func(t *testing.T) {
		for i := range 5 {
			key := issue(t)
			start := make(chan struct{})
			result := make(chan error, 1)
			go func() { <-start; result <- store.RevokeBetaInvite(ctx, actor, reference(key), "") }()
			close(start)
			registration := signUp(key, fmt.Sprintf("fictional-invited-race-%d", i), byte(210+i))
			revoke := <-result
			if !(registration == nil && errors.Is(revoke, ErrNotFound) || errors.Is(registration, accounts.ErrNotEligible) && revoke == nil) {
				t.Fatalf("expected one winner, registration %v, revocation %v", registration, revoke)
			}
		}
	})
}
