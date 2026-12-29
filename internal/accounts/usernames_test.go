package accounts

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func seedUsernameAccount(t *testing.T, db *sql.DB, id, username, email string, emailVerified bool) {
	t.Helper()
	clearFixtureAccount(t, db, id)
	var contact any
	if email != "" {
		contact = email
	}
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, username, email, password_hash, beta_access, email_verified_at)
		VALUES ($1, $2, $3, 'fictional-username-hash', TRUE, CASE WHEN $4::boolean THEN NOW() ELSE NULL END)
	`, id, username, contact, emailVerified); err != nil {
		t.Fatalf("seed username account %s: %v", id, err)
	}
}

func seedEmailAccount(t *testing.T, db *sql.DB, id, email string, verified bool) {
	t.Helper()
	clearFixtureAccount(t, db, id)
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, email, password_hash, beta_access, email_verified_at)
		VALUES ($1, $2, 'fictional-email-hash', TRUE, CASE WHEN $3::boolean THEN NOW() ELSE NULL END)
	`, id, email, verified); err != nil {
		t.Fatalf("seed email account %s: %v", id, err)
	}
}

func seedUsernameSession(t *testing.T, store *PostgresStore, accountID string, marker byte) []byte {
	t.Helper()
	tokenHash := bytes.Repeat([]byte{marker}, 32)
	if err := store.CreateSession(context.Background(), accountID, 0, tokenHash, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("create session for %s: %v", accountID, err)
	}
	return tokenHash
}

func sqlState(err error) string {
	var coded interface{ SQLState() string }
	if errors.As(err, &coded) {
		return coded.SQLState()
	}
	return ""
}

func TestUsernameAccountWithNoEmailLoadsOnEveryPath(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-only", "fictional-wren", "", false)

	user, hash, err := store.FindByID(ctx, "acct-name-only")
	if err != nil {
		t.Fatalf("find by id: %v", err)
	}
	if user.Username != "fictional-wren" || user.Email != "" || user.EmailVerified || !user.Ready || hash != "fictional-username-hash" {
		t.Fatalf("find by id = %+v with hash %q", user, hash)
	}

	session := seedUsernameSession(t, store, "acct-name-only", 41)
	bySession, err := store.UserBySession(ctx, session)
	if err != nil {
		t.Fatalf("user by session: %v", err)
	}
	if bySession.Username != "fictional-wren" || bySession.Email != "" || !bySession.Ready {
		t.Fatalf("user by session = %+v", bySession)
	}
	byToken, _, err := store.SessionForToken(ctx, session)
	if err != nil {
		t.Fatalf("session for token: %v", err)
	}
	if byToken.Username != "fictional-wren" || byToken.Email != "" || !byToken.Ready {
		t.Fatalf("session for token = %+v", byToken)
	}
	if got := byToken.SignInName(); got != "fictional-wren" {
		t.Fatalf("sign-in name = %q", got)
	}
}

func TestUsernameAccountIsReadyForEveryProduct(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-ready", "fictional-heron", "", false)
	seedSyncLicence(t, db, "acct-name-ready-l", "acct-name-ready", "manual", "active", nil, nil)

	access, err := store.SyncAccess(ctx, "acct-name-ready")
	if err != nil || !access.Allowed {
		t.Fatalf("sync access = %+v, %v", access, err)
	}
	products, err := store.ActiveProducts(ctx, "acct-name-ready")
	if err != nil || len(products) != 1 || products[0] != SyncProduct {
		t.Fatalf("active products = %v, %v", products, err)
	}
	downloads, err := store.AccountAccess(ctx, "acct-name-ready")
	if err != nil || !downloads.Ready || downloads.EmailVerified || !downloads.DownloadsAllowed {
		t.Fatalf("account access = %+v, %v", downloads, err)
	}
}

func TestUnverifiedEmailAccountStaysRefusedForEveryProduct(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-legacy-unverified", "legacy-unverified@example.invalid", false)
	seedSyncLicence(t, db, "acct-legacy-unverified-l", "acct-legacy-unverified", "manual", "active", nil, nil)

	user, _, err := store.FindByID(ctx, "acct-legacy-unverified")
	if err != nil || user.Ready || user.Username != "" {
		t.Fatalf("find by id = %+v, %v", user, err)
	}
	access, err := store.SyncAccess(ctx, "acct-legacy-unverified")
	if err != nil || access.Allowed || access.Denial != SyncDeniedEmailUnverified {
		t.Fatalf("sync access = %+v, %v", access, err)
	}
	products, err := store.ActiveProducts(ctx, "acct-legacy-unverified")
	if err != nil || len(products) != 0 {
		t.Fatalf("active products = %v, %v", products, err)
	}
	downloads, err := store.AccountAccess(ctx, "acct-legacy-unverified")
	if err != nil || downloads.Ready || downloads.DownloadsAllowed {
		t.Fatalf("account access = %+v, %v", downloads, err)
	}
}

func TestEmailLookupsNeverReachAUsernameAccount(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-contact", "fictional-plover", "plover-contact@example.invalid", false)
	seedUsernameAccount(t, db, "acct-name-blank", "fictional-tern", "", false)

	seedEmailAccount(t, db, "acct-blank-address", "", true)
	for _, email := range []string{"", "plover-contact@example.invalid"} {
		if _, _, err := store.FindByEmail(ctx, email); !errors.Is(err, ErrNotFound) {
			t.Fatalf("find by email %q = %v, want not found", email, err)
		}
	}
	tokenHash := bytes.Repeat([]byte{42}, 32)
	user, found, err := store.CreatePasswordRecovery(ctx, "plover-contact@example.invalid", tokenHash, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("create password recovery: %v", err)
	}
	if found || user.ID == "acct-name-contact" {
		t.Fatalf("recovery reached the username account through an unverified address: %+v", user)
	}
}

func TestDatabaseRefusesUsernamesThatAreNotLowercaseOrRepeatACase(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-lower", "fictional-kite", "", false)
	clearFixtureAccount(t, db, "acct-name-upper")

	_, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, password_hash) VALUES ('acct-name-upper', 'Fictional-Kite', 'x')`)
	if sqlState(err) != "23514" {
		t.Fatalf("capital username = %v, want a check violation", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, password_hash) VALUES ('acct-name-upper', 'fictional-kite', 'x')`)
	if sqlState(err) != "23505" {
		t.Fatalf("repeated username = %v, want a unique violation", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, password_hash) VALUES ('acct-name-upper', 'k', 'x')`)
	if sqlState(err) != "23514" {
		t.Fatalf("one character username = %v, want a check violation", err)
	}
}

func TestDatabaseRefusesAnAccountWithNoUsernameAndNoEmail(t *testing.T) {
	_, db := lifecycleTestStore(t)
	clearFixtureAccount(t, db, "acct-nameless")
	_, err := db.ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, password_hash) VALUES ('acct-nameless', 'x')`)
	if sqlState(err) != "23514" {
		t.Fatalf("account with no identity = %v, want a check violation", err)
	}
}

func TestOnlyAVerifiedOrSignInEmailIsUnique(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	const shared = "shared-contact@example.invalid"
	seedUsernameAccount(t, db, "acct-share-one", "fictional-share-one", shared, false)
	seedUsernameAccount(t, db, "acct-share-two", "fictional-share-two", shared, false)
	seedEmailAccount(t, db, "acct-share-legacy", shared, false)

	clearFixtureAccount(t, db, "acct-share-legacy-two")
	_, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ('acct-share-legacy-two', $1, 'x')`, shared)
	if sqlState(err) != "23505" {
		t.Fatalf("second email sign-in account = %v, want a unique violation", err)
	}
	_, err = db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = 'acct-share-one'`)
	if sqlState(err) != "23505" {
		t.Fatalf("verifying an address another account signs in with = %v, want a unique violation", err)
	}

	seedUsernameAccount(t, db, "acct-verified-one", "fictional-verified-one", "verified-contact@example.invalid", true)
	seedUsernameAccount(t, db, "acct-verified-two", "fictional-verified-two", "verified-contact@example.invalid", false)
	_, err = db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = 'acct-verified-two'`)
	if sqlState(err) != "23505" {
		t.Fatalf("second verified contact = %v, want a unique violation", err)
	}
}

func TestProjectTotalsCountUsernameAccountsAsReady(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	asOf := time.Now().UTC().Add(time.Minute)
	before, err := ProjectTotalsAt(ctx, db, asOf, asOf.Add(-time.Hour))
	if err != nil {
		t.Fatalf("totals before: %v", err)
	}
	seedUsernameAccount(t, db, "acct-total-name", "fictional-total-name", "", false)
	seedEmailAccount(t, db, "acct-total-legacy", "total-legacy@example.invalid", false)
	seedSyncLicence(t, db, "acct-total-name-l", "acct-total-name", "manual", "active", nil, nil)
	after, err := ProjectTotalsAt(ctx, db, asOf, asOf.Add(-time.Hour))
	if err != nil {
		t.Fatalf("totals after: %v", err)
	}
	if after.Accounts-before.Accounts != 2 || after.VerifiedAccounts-before.VerifiedAccounts != 1 || after.SyncLicences-before.SyncLicences != 1 {
		t.Fatalf("totals moved from %+v to %+v", before, after)
	}
}

func TestMailboxLinksNeverSignAnyoneInToAUsernameAccount(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-link", "fictional-link", "link-contact@example.invalid", false)
	session := seedUsernameSession(t, store, "acct-name-link", 43)

	verifyHash := bytes.Repeat([]byte{44}, 32)
	if err := store.CreateEmailVerification(ctx, "acct-name-link", verifyHash, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("create verification token: %v", err)
	}
	if _, err := store.VerifyEmail(ctx, rotationFor(verifyHash, "")); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("verify email = %v, want token expired", err)
	}
	var verified bool
	var passwordHash string
	var sessions int
	if err := db.QueryRowContext(ctx, `
		SELECT email_verified_at IS NOT NULL, password_hash, (SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1)
		FROM sesame_accounts WHERE id = $1
	`, "acct-name-link").Scan(&verified, &passwordHash, &sessions); err != nil {
		t.Fatalf("read account after link: %v", err)
	}
	if verified || passwordHash != "fictional-username-hash" || sessions != 1 {
		t.Fatalf("after link verified=%v hash=%q sessions=%d", verified, passwordHash, sessions)
	}
	if _, err := store.UserBySession(ctx, session); err != nil {
		t.Fatalf("original session stopped working: %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = 'acct-name-link'`); err != nil {
		t.Fatalf("mark contact verified: %v", err)
	}
	changeHash := bytes.Repeat([]byte{45}, 32)
	err := store.CreateEmailChange(ctx, "acct-name-link", 0, "link-new@example.invalid", changeHash, time.Now().UTC().Add(time.Hour))
	if !errors.Is(err, ErrEmailUnverified) {
		t.Fatalf("create email change = %v, want refused", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, payload, expires_at, security_generation)
		VALUES ($1, 'acct-name-link', $2, 'link-new@example.invalid', NOW() + INTERVAL '1 hour', 0)
	`, changeHash, TokenChangeEmail); err != nil {
		t.Fatalf("plant email change token: %v", err)
	}
	if _, err := store.ConfirmEmailChangeAndRotateSession(ctx, rotationFor(changeHash, "")); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("confirm email change = %v, want token expired", err)
	}
	var email string
	if err := db.QueryRowContext(ctx, `SELECT email, (SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1) FROM sesame_accounts WHERE id = $1`, "acct-name-link").Scan(&email, &sessions); err != nil {
		t.Fatalf("read account after change link: %v", err)
	}
	if email != "link-contact@example.invalid" || sessions != 1 {
		t.Fatalf("after change link email=%q sessions=%d", email, sessions)
	}

	seedUsernameAccount(t, db, "acct-name-nolink", "fictional-nolink", "", false)
	noEmailHash := bytes.Repeat([]byte{46}, 32)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, payload, expires_at, security_generation)
		VALUES ($1, 'acct-name-nolink', $2, 'nolink-new@example.invalid', NOW() + INTERVAL '1 hour', 0)
	`, noEmailHash, TokenChangeEmail); err != nil {
		t.Fatalf("plant email change token for an account with no email: %v", err)
	}
	if _, err := store.ConfirmEmailChangeAndRotateSession(ctx, rotationFor(noEmailHash, "")); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("confirm email change with no email = %v, want token expired", err)
	}
}

func TestSupportAttachWithNoAccountEmailIsRefused(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedUsernameAccount(t, db, "acct-name-ticket", "fictional-ticket", "", false)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_support_requests (id, email, subject, message) VALUES ('ticket-name', 'ticket-writer@example.invalid', 'Subject', 'Body')`); err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	if _, err := store.AttachSupportTicket(ctx, "acct-name-ticket", "ticket-name"); !errors.Is(err, ErrEmailUnverified) {
		t.Fatalf("attach = %v, want email unverified", err)
	}
}

func TestPasskeysAreNamedAfterTheUsername(t *testing.T) {
	for _, tc := range []struct {
		user User
		want string
	}{
		{User{ID: "0a0b", Username: "fictional-owl"}, "fictional-owl"},
		{User{ID: "0a0b", Username: "fictional-owl", Email: "owl-contact@example.invalid"}, "fictional-owl"},
		{User{ID: "0a0b", Email: "owl-legacy@example.invalid"}, "owl-legacy@example.invalid"},
	} {
		passkeyUser, err := NewWebAuthnUser(tc.user, nil)
		if err != nil {
			t.Fatalf("new passkey user: %v", err)
		}
		if passkeyUser.WebAuthnName() != tc.want || passkeyUser.WebAuthnDisplayName() != tc.want {
			t.Fatalf("passkey name for %+v = %q, want %q", tc.user, passkeyUser.WebAuthnName(), tc.want)
		}
	}
}

func TestAnUnverifiedContactAddressBlocksNoEmailChange(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-change-mover", "change-mover@example.invalid", true)
	seedUsernameAccount(t, db, "acct-change-contact", "fictional-change-contact", "change-target@example.invalid", false)
	seedUsernameAccount(t, db, "acct-change-owner", "fictional-change-owner", "change-owned@example.invalid", true)

	if err := store.CreateEmailChange(ctx, "acct-change-mover", 0, "change-target@example.invalid", bytes.Repeat([]byte{47}, 32), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("change to an unverified contact address = %v, want allowed", err)
	}
	if err := store.CreateEmailChange(ctx, "acct-change-mover", 0, "change-owned@example.invalid", bytes.Repeat([]byte{48}, 32), time.Now().UTC().Add(time.Hour)); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("change to a verified contact address = %v, want taken", err)
	}
}

func TestDeletingAUsernameAccountLeavesAnotherAccountsBetaRegistration(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	const shared = "beta-shared@example.invalid"
	clearEligibility := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_eligibility WHERE email = $1`, shared)
	}
	clearEligibility()
	t.Cleanup(clearEligibility)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_beta_eligibility (email, status, registered_at) VALUES ($1, 'registered', NOW())`, shared); err != nil {
		t.Fatalf("seed eligibility: %v", err)
	}
	seedEmailAccount(t, db, "acct-beta-email", shared, false)
	seedUsernameAccount(t, db, "acct-beta-name", "fictional-beta-name", shared, false)

	status := func() string {
		t.Helper()
		var value string
		if err := db.QueryRowContext(ctx, `SELECT status FROM sesame_beta_eligibility WHERE email = $1`, shared).Scan(&value); err != nil {
			t.Fatalf("read eligibility: %v", err)
		}
		return value
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = 'acct-beta-name'`); err != nil {
		t.Fatalf("delete username account: %v", err)
	}
	if got := status(); got != "registered" {
		t.Fatalf("after deleting the username account status = %q, want registered", got)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = 'acct-beta-email'`); err != nil {
		t.Fatalf("delete email account: %v", err)
	}
	if got := status(); got != "eligible" {
		t.Fatalf("after deleting the email account status = %q, want eligible", got)
	}
}
