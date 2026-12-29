package accounts

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"testing"
	"time"
)

type passkeyResetFixture struct {
	t     *testing.T
	store *PostgresStore
	db    *sql.DB
	id    string
	email string
}

func newPasskeyResetFixture(t *testing.T, id, passwordHash string, verified bool) *passkeyResetFixture {
	t.Helper()
	store, db := lifecycleTestStore(t)
	return seedPasskeyResetAccount(t, store, db, id, passwordHash, verified)
}

func seedPasskeyResetAccount(t *testing.T, store *PostgresStore, db *sql.DB, id, passwordHash string, verified bool) *passkeyResetFixture {
	t.Helper()
	clearFixtureAccount(t, db, id)
	verifiedAt := sql.NullTime{Time: time.Now().UTC().Add(-time.Hour), Valid: verified}
	if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at) VALUES ($1, $2, $3, $4)`, id, id+"@example.invalid", passwordHash, verifiedAt); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	return &passkeyResetFixture{t: t, store: store, db: db, id: id, email: id + "@example.invalid"}
}

func (f *passkeyResetFixture) addPasskey(fill byte) {
	f.t.Helper()
	addPasskeyThroughSession(f.t, f.store, f.id, bytes.Repeat([]byte{fill}, 16), []byte(`{"id":"ZmljdGlvbmFs"}`))
}

func (f *passkeyResetFixture) passkeys() int {
	f.t.Helper()
	var count int
	if err := f.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = $1`, f.id).Scan(&count); err != nil {
		f.t.Fatal(err)
	}
	return count
}

func (f *passkeyResetFixture) passwordHash() string {
	f.t.Helper()
	var hash string
	if err := f.db.QueryRowContext(context.Background(), `SELECT password_hash FROM sesame_accounts WHERE id = $1`, f.id).Scan(&hash); err != nil {
		f.t.Fatal(err)
	}
	return hash
}

func (f *passkeyResetFixture) requestReset(fill byte) []byte {
	f.t.Helper()
	tokenHash := bytes.Repeat([]byte{fill}, 32)
	if _, _, err := f.store.CreatePasswordRecovery(context.Background(), f.email, tokenHash, time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatalf("request a reset: %v", err)
	}
	return tokenHash
}

func (f *passkeyResetFixture) reset(tokenHash, sessionHash []byte) error {
	now := time.Now().UTC()
	_, err := f.store.ResetPasswordAndRotateSession(context.Background(), TokenPasswordRotation{
		TokenHash: tokenHash, PasswordHash: "fictional-reset-hash", SessionTokenHash: sessionHash,
		SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now,
	})
	return err
}

func TestAPasswordResetRemovesEveryPasskey(t *testing.T) {
	cases := []struct {
		name         string
		passwordHash string
		verified     bool
		passkeys     int
	}{
		{"a verified account with a password", "fictional-old-hash", true, 2},
		{"a passkey-only account", "", true, 2},
		{"an account with no password and no passkey", "", true, 0},
		{"an unverified account", "fictional-old-hash", false, 1},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPasskeyResetFixture(t, "acct-reset-passkeys-"+string(rune('a'+index)), tc.passwordHash, tc.verified)
			for key := range tc.passkeys {
				f.addPasskey(byte(10*index + key + 1))
			}
			token := f.requestReset(byte(60 + index))
			if err := f.reset(token, bytes.Repeat([]byte{byte(70 + index)}, 32)); err != nil {
				t.Fatalf("reset: %v", err)
			}
			if remaining := f.passkeys(); remaining != 0 {
				t.Fatalf("%d passkeys survived the reset", remaining)
			}
			if hash := f.passwordHash(); hash != "fictional-reset-hash" {
				t.Fatalf("password after the reset = %q", hash)
			}
			f.addPasskey(byte(10*index + 9))
			if remaining := f.passkeys(); remaining != 1 {
				t.Fatalf("a passkey added after the reset was not kept: %d", remaining)
			}
		})
	}
}

func TestAPasskeyAddedWhileTheResetLinkWasPendingIsRemoved(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-reset-pending-passkey", "fictional-old-hash", true)
	token := f.requestReset(81)
	f.addPasskey(82)
	if err := f.reset(token, bytes.Repeat([]byte{83}, 32)); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if remaining := f.passkeys(); remaining != 0 {
		t.Fatalf("a passkey added while the link was pending survived: %d", remaining)
	}
}

func TestAResetThatFailsOrIsRefusedKeepsThePasskeys(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-reset-failed-passkeys", "fictional-old-hash", true)
	f.addPasskey(91)
	other := seedPasskeyResetAccount(t, f.store, f.db, "acct-reset-failed-other", "fictional-old-hash", true)
	taken := bytes.Repeat([]byte{92}, 32)
	if err := other.store.CreateSession(context.Background(), other.id, securityGenerationOf(t, other.db, other.id), taken, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("seed a conflicting session: %v", err)
	}
	token := f.requestReset(93)
	if err := f.reset(token, taken); err == nil {
		t.Fatal("a reset whose session insert conflicts succeeded")
	}
	if f.passkeys() != 1 || f.passwordHash() != "fictional-old-hash" {
		t.Fatal("a reset that rolled back still changed the passkeys or the password")
	}
	if err := f.reset(bytes.Repeat([]byte{94}, 32), bytes.Repeat([]byte{95}, 32)); err == nil {
		t.Fatal("a reset with an unknown token succeeded")
	}
	if f.passkeys() != 1 {
		t.Fatal("a refused reset removed a passkey")
	}
}

func TestConfirmingAnEmailChangeRemovesEveryPasskey(t *testing.T) {
	ctx := context.Background()
	f := newPasskeyResetFixture(t, "acct-email-change-passkeys", "fictional-old-hash", true)
	f.addPasskey(101)
	f.addPasskey(102)
	now := time.Now().UTC()
	rotation := func(tokenFill, sessionFill byte) TokenSessionRotation {
		return TokenSessionRotation{TokenHash: bytes.Repeat([]byte{tokenFill}, 32), SessionTokenHash: bytes.Repeat([]byte{sessionFill}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now}
	}
	if _, err := f.store.ConfirmEmailChangeAndRotateSession(ctx, rotation(103, 104)); err == nil {
		t.Fatal("an email change with an unknown token was confirmed")
	}
	if f.passkeys() != 2 {
		t.Fatal("a refused email change removed a passkey")
	}
	if err := f.store.CreateEmailChange(ctx, f.id, securityGenerationOf(t, f.db, f.id), "acct-email-change-passkeys-stale@example.invalid", bytes.Repeat([]byte{108}, 32), now.Add(time.Hour)); err != nil {
		t.Fatalf("request an email change: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, f.id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ConfirmEmailChangeAndRotateSession(ctx, rotation(108, 109)); err == nil {
		t.Fatal("a stale email change was confirmed")
	}
	if f.passkeys() != 2 {
		t.Fatal("a stale email change removed a passkey")
	}
	if err := f.store.CreateEmailChange(ctx, f.id, securityGenerationOf(t, f.db, f.id), "acct-email-change-passkeys-new@example.invalid", bytes.Repeat([]byte{105}, 32), now.Add(time.Hour)); err != nil {
		t.Fatalf("request an email change: %v", err)
	}
	f.addPasskey(106)
	if _, err := f.store.ConfirmEmailChangeAndRotateSession(ctx, rotation(105, 107)); err != nil {
		t.Fatalf("confirm the email change: %v", err)
	}
	if remaining := f.passkeys(); remaining != 0 {
		t.Fatalf("%d passkeys survived the email change", remaining)
	}
}

func TestAPasskeyOnlyAccountNeedsANewCredentialAfterAnEmailChange(t *testing.T) {
	ctx := context.Background()
	f := newPasskeyResetFixture(t, "acct-email-change-passkey-only", "", true)
	f.addPasskey(111)
	if required, err := f.store.CredentialSetupRequired(ctx, f.id); err != nil || required {
		t.Fatalf("before the change: required=%v err=%v", required, err)
	}
	now := time.Now().UTC()
	if err := f.store.CreateEmailChange(ctx, f.id, securityGenerationOf(t, f.db, f.id), "acct-email-change-passkey-only-new@example.invalid", bytes.Repeat([]byte{112}, 32), now.Add(time.Hour)); err != nil {
		t.Fatalf("request an email change: %v", err)
	}
	if _, err := f.store.ConfirmEmailChangeAndRotateSession(ctx, TokenSessionRotation{TokenHash: bytes.Repeat([]byte{112}, 32), SessionTokenHash: bytes.Repeat([]byte{113}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now}); err != nil {
		t.Fatalf("confirm the email change: %v", err)
	}
	if required, err := f.store.CredentialSetupRequired(ctx, f.id); err != nil || !required {
		t.Fatalf("after the change: required=%v err=%v", required, err)
	}
}

func addPasskeyThroughSession(t *testing.T, store *PostgresStore, accountID string, credentialID, credential []byte) {
	t.Helper()
	ctx := context.Background()
	sessionHash := make([]byte, 32)
	if _, err := rand.Read(sessionHash); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(ctx, accountID, securityGenerationOf(t, store.DB(), accountID), sessionHash, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("create the session that adds the passkey: %v", err)
	}
	if err := store.AddCredential(ctx, accountID, sessionHash, credentialID, credential, "Fictional passkey"); err != nil {
		t.Fatalf("add passkey: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_sessions WHERE token_hash = $1`, sessionHash); err != nil {
		t.Fatalf("remove the session that added the passkey: %v", err)
	}
}
