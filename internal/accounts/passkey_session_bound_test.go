package accounts

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func (f *passkeyResetFixture) signIn(fill byte, expiresAt time.Time) []byte {
	f.t.Helper()
	sessionHash := bytes.Repeat([]byte{fill}, 32)
	if err := f.store.CreateSession(context.Background(), f.id, securityGenerationOf(f.t, f.db, f.id), sessionHash, expiresAt, "Browser"); err != nil {
		f.t.Fatalf("create session: %v", err)
	}
	return sessionHash
}

func (f *passkeyResetFixture) finishPasskey(sessionHash []byte, fill byte) error {
	return f.store.AddCredential(context.Background(), f.id, sessionHash, bytes.Repeat([]byte{fill}, 16), []byte(`{"id":"ZmljdGlvbmFs"}`), "Fictional passkey")
}

func TestAPasskeyIsSavedOnlyFromALiveSessionOfTheSameAccount(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-passkey-live-session", "fictional-old-hash", true)
	other := seedPasskeyResetAccount(t, f.store, f.db, "acct-passkey-other-session", "fictional-old-hash", true)
	live := f.signIn(121, time.Now().UTC().Add(time.Hour))
	expired := f.signIn(122, time.Now().UTC().Add(-time.Minute))
	foreign := other.signIn(123, time.Now().UTC().Add(time.Hour))
	for name, session := range map[string][]byte{
		"an unknown session":        bytes.Repeat([]byte{124}, 32),
		"an expired session":        expired,
		"another account's session": foreign,
		"no session":                nil,
	} {
		if err := f.finishPasskey(session, 125); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a passkey finished from %s = %v, want ErrNotFound", name, err)
		}
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey from a session that is not live was saved")
	}
	if err := f.finishPasskey(live, 126); err != nil {
		t.Fatalf("a passkey from a live session: %v", err)
	}
	if f.passkeys() != 1 {
		t.Fatal("a passkey from a live session was not saved")
	}
}

func TestAPasskeyFinishedAfterAResetIsNotSaved(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-passkey-after-reset", "fictional-old-hash", true)
	stolen := f.signIn(131, time.Now().UTC().Add(time.Hour))
	token := f.requestReset(132)
	if err := f.reset(token, bytes.Repeat([]byte{133}, 32)); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if err := f.finishPasskey(stolen, 134); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a passkey finished from a session the reset ended = %v, want ErrNotFound", err)
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey finished after the reset was saved")
	}
}

func TestAPasskeyFinishedAfterAnEmailChangeIsNotSaved(t *testing.T) {
	ctx := context.Background()
	f := newPasskeyResetFixture(t, "acct-passkey-after-email-change", "fictional-old-hash", true)
	stolen := f.signIn(141, time.Now().UTC().Add(time.Hour))
	now := time.Now().UTC()
	if err := f.store.CreateEmailChange(ctx, f.id, securityGenerationOf(t, f.db, f.id), "acct-passkey-after-email-change-new@example.invalid", bytes.Repeat([]byte{142}, 32), now.Add(time.Hour)); err != nil {
		t.Fatalf("request an email change: %v", err)
	}
	if _, err := f.store.ConfirmEmailChangeAndRotateSession(ctx, TokenSessionRotation{TokenHash: bytes.Repeat([]byte{142}, 32), SessionTokenHash: bytes.Repeat([]byte{143}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now}); err != nil {
		t.Fatalf("confirm the email change: %v", err)
	}
	if err := f.finishPasskey(stolen, 144); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a passkey finished from a session the email change ended = %v, want ErrNotFound", err)
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey finished after the email change was saved")
	}
}

func TestAPasskeyFinishingDuringAResetWaitsForItAndIsRefused(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-passkey-during-reset", "fictional-old-hash", true)
	stolen := f.signIn(151, time.Now().UTC().Add(time.Hour))
	recovery := holdAccountLock(t, f.db, f.id, `SELECT id FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE`)
	finished := make(chan error, 1)
	go func() { finished <- f.finishPasskey(stolen, 152) }()
	waitForBlockedCount(t, f.db, 1)
	if _, err := recovery.ExecContext(context.Background(), `DELETE FROM sesame_sessions WHERE account_id = $1`, f.id); err != nil {
		t.Fatalf("end the sessions inside the recovery: %v", err)
	}
	if err := deletePasskeysTx(context.Background(), recovery, f.id); err != nil {
		t.Fatalf("remove the passkeys inside the recovery: %v", err)
	}
	if err := recovery.Commit(); err != nil {
		t.Fatalf("commit the recovery: %v", err)
	}
	if err := awaitResult(t, finished); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a passkey that finished while the recovery held the account = %v, want ErrNotFound", err)
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey that finished during the recovery survived it")
	}
}

func TestAUsedOrExpiredResetTokenKeepsThePasskeys(t *testing.T) {
	ctx := context.Background()
	f := newPasskeyResetFixture(t, "acct-reset-stale-token", "fictional-old-hash", true)
	f.addPasskey(163)
	for _, tc := range []struct {
		name   string
		fill   byte
		update string
	}{
		{"a used token", 161, `UPDATE sesame_account_tokens SET used_at = NOW() WHERE token_hash = $1`},
		{"an expired token", 162, `UPDATE sesame_account_tokens SET expires_at = NOW() - INTERVAL '1 minute' WHERE token_hash = $1`},
	} {
		token := f.requestReset(tc.fill)
		result, err := f.db.ExecContext(ctx, tc.update, token)
		if err != nil {
			t.Fatalf("make %s: %v", tc.name, err)
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			t.Fatalf("make %s changed %d tokens, want 1", tc.name, changed)
		}
		if err := f.reset(token, bytes.Repeat([]byte{164}, 32)); !errors.Is(err, ErrTokenExpired) {
			t.Fatalf("a reset with %s = %v, want ErrTokenExpired", tc.name, err)
		}
		if f.passkeys() != 1 || f.passwordHash() != "fictional-old-hash" {
			t.Fatalf("a reset with %s changed the passkeys or the password", tc.name)
		}
	}
}

func TestAPasskeyFinishingWhileItsSessionIsSignedOutIsRefused(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-passkey-during-sign-out", "fictional-old-hash", true)
	stolen := f.signIn(171, time.Now().UTC().Add(time.Hour))
	signOut, err := f.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signOut.Rollback() })
	if _, err := signOut.ExecContext(context.Background(), `DELETE FROM sesame_sessions WHERE token_hash = $1`, stolen); err != nil {
		t.Fatalf("sign the session out: %v", err)
	}
	finished := make(chan error, 1)
	go func() { finished <- f.finishPasskey(stolen, 172) }()
	waitForBlockedCount(t, f.db, 1)
	if err := signOut.Commit(); err != nil {
		t.Fatalf("commit the sign out: %v", err)
	}
	if err := awaitResult(t, finished); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a passkey that finished while its session was signed out = %v, want ErrNotFound", err)
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey from a signed out session was saved")
	}
}

func TestAPasskeyWhoseSessionExpiresDuringTheLockWaitIsRefused(t *testing.T) {
	f := newPasskeyResetFixture(t, "acct-passkey-expires-while-waiting", "fictional-old-hash", true)
	expiresAt := time.Now().UTC().Add(1500 * time.Millisecond)
	session := f.signIn(181, expiresAt)
	holder := holdAccountLock(t, f.db, f.id, `SELECT id FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE`)
	finished := make(chan error, 1)
	go func() { finished <- f.finishPasskey(session, 182) }()
	waitForBlockedCount(t, f.db, 1)
	time.Sleep(time.Until(expiresAt) + 300*time.Millisecond)
	if err := holder.Commit(); err != nil {
		t.Fatalf("release the account: %v", err)
	}
	if err := awaitResult(t, finished); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a passkey whose session expired during the wait = %v, want ErrNotFound", err)
	}
	if f.passkeys() != 0 {
		t.Fatal("a passkey from a session that expired during the wait was saved")
	}
}
