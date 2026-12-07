package admin

import (
	"context"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/authkit"
)

type setupLinkFixture struct {
	t     *testing.T
	store *Store
	purge func(context.Context) error
}

func (f setupLinkFixture) seed(id string, expiresAt time.Time, usedAt *time.Time) (string, string) {
	f.t.Helper()
	ctx := context.Background()
	secret, err := NewTOTPSecret()
	if err != nil {
		f.t.Fatal(err)
	}
	encrypted, err := encryptSecret(f.store.encryptionKey, []byte(secret))
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `DELETE FROM sesame_admin_accounts WHERE id = $1`, id); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_secret) VALUES ($1, $2, 'fictional-placeholder-hash', 'super', $3)`, id, id+"@example.invalid", encrypted); err != nil {
		f.t.Fatalf("seed admin %s: %v", id, err)
	}
	f.t.Cleanup(func() {
		_, _ = f.store.db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = $1`, id)
	})
	token, tokenHash, err := NewToken()
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `INSERT INTO sesame_admin_setup_tokens (token_hash, admin_id, expires_at, used_at) VALUES ($1, $2, $3, $4)`, tokenHash, id, expiresAt, usedAt); err != nil {
		f.t.Fatalf("seed setup link for %s: %v", id, err)
	}
	return token, secret
}

func (f setupLinkFixture) kept(token string) bool {
	f.t.Helper()
	var count int
	if err := f.store.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_admin_setup_tokens WHERE token_hash = $1`, HashToken(token)).Scan(&count); err != nil {
		f.t.Fatal(err)
	}
	return count == 1
}

func newSetupLinkFixture(t *testing.T) setupLinkFixture {
	t.Helper()
	store, accountStore := inviteTestStores(t)
	return setupLinkFixture{t: t, store: store, purge: accountStore.PurgeExpired}
}

func TestMaintenanceKeepsASetupLinkInsideItsGraceWindow(t *testing.T) {
	f := newSetupLinkFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	token, secret := f.seed("admin-setup-grace-open", now.Add(time.Hour), nil)
	if _, _, err := f.store.SetupDetails(ctx, HashToken(token), now); err != nil {
		t.Fatalf("open the setup link: %v", err)
	}
	if err := f.purge(ctx); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if _, _, err := f.store.SetupDetails(ctx, HashToken(token), time.Now().UTC()); err != nil {
		t.Fatalf("the setup link opened again after maintenance = %v, want it to open", err)
	}
	code, ok := authkit.TOTPCode(secret, time.Now().UTC())
	if !ok {
		t.Fatal("could not make a TOTP code")
	}
	counter, ok := VerifyTOTP(secret, code, time.Now().UTC())
	if !ok {
		t.Fatal("the TOTP code did not verify")
	}
	if _, err := f.store.CompleteSetup(ctx, HashToken(token), "fictional-admin-password-hash", time.Now().UTC(), "", counter); err != nil {
		t.Fatalf("finish setup after maintenance = %v, want it to complete", err)
	}
	if err := f.purge(ctx); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if f.kept(token) {
		t.Fatal("maintenance kept the link of an admin who finished setup")
	}
	if _, _, err := f.store.SetupDetails(ctx, HashToken(token), time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the link after setup finished = %v, want ErrNotFound", err)
	}
}

func TestMaintenanceRemovesOnlySetupLinksThatCanNoLongerBeUsed(t *testing.T) {
	f := newSetupLinkFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	openedLongAgo := now.Add(-adminSetupGrace - time.Minute)
	openedRecently := now.Add(-adminSetupGrace + time.Minute)
	stale, _ := f.seed("admin-setup-grace-stale", now.Add(time.Hour), &openedLongAgo)
	recent, _ := f.seed("admin-setup-grace-recent", now.Add(time.Hour), &openedRecently)
	expired, _ := f.seed("admin-setup-grace-expired", now.Add(-time.Minute), nil)
	unopened, _ := f.seed("admin-setup-grace-unopened", now.Add(time.Hour), nil)
	if err := f.purge(ctx); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	for name, want := range map[string]struct {
		token string
		kept  bool
	}{
		"a link opened more than the grace window ago": {stale, false},
		"a link opened inside the grace window":        {recent, true},
		"an expired link":                              {expired, false},
		"a link never opened":                          {unopened, true},
	} {
		if got := f.kept(want.token); got != want.kept {
			t.Fatalf("%s kept = %v, want %v", name, got, want.kept)
		}
	}
}
