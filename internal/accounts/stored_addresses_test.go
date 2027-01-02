package accounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/authkit"
)

const (
	walnut        = "walnut@example.invalid"
	walnutAccount = "acct-stored-address"
)

func addressStore(t *testing.T) (*PostgresStore, *sql.DB) {
	t.Helper()
	store, db := lifecycleTestStore(t)
	store.UseTextSealer(textSealerWith(t, 9))
	convertAddresses(t, store, "off")
	clear := func() {
		convertAddresses(t, store, "off")
		for _, statement := range []string{
			`DELETE FROM sesame_accounts WHERE id LIKE 'acct-stored-address%' OR email LIKE '%walnut%'`,
			`DELETE FROM sesame_beta_eligibility WHERE email LIKE '%walnut%'`,
			`DELETE FROM sesame_beta_invites WHERE email LIKE '%walnut%'`,
			`DELETE FROM sesame_email_outbox WHERE to_email LIKE '%walnut%'`,
			`DELETE FROM sesame_support_requests WHERE email ILIKE '%walnut%'`,
		} {
			if _, err := db.ExecContext(context.Background(), statement); err != nil {
				t.Error(err)
			}
		}
	}
	clear()
	t.Cleanup(clear)
	return store, db
}

func convertAddresses(t *testing.T, store *PostgresStore, setting string) {
	t.Helper()
	sealer := textSealerWith(t, 9)
	if setting == "on" {
		sealer.SealAddresses()
	}
	store.UseTextSealer(sealer)
	if _, err := store.ConvertStoredAddresses(context.Background()); err != nil {
		t.Fatalf("turn address encryption %s: %v", setting, err)
	}
}

func seedAddresses(t *testing.T, db *sql.DB) {
	t.Helper()
	seedEmailAccount(t, db, walnutAccount, walnut, true)
	for _, statement := range []string{
		`INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, payload, expires_at) VALUES ('\x5a01', 'acct-stored-address', 'change_email', 'new-walnut@example.invalid', NOW() + INTERVAL '1 hour')`,
		`INSERT INTO sesame_beta_eligibility (email, status) VALUES ('walnut@example.invalid', 'registered')`,
		`INSERT INTO sesame_beta_invites (code_hash, email, max_uses, expires_at) VALUES ('\x5a02', 'walnut@example.invalid', 1, NOW() + INTERVAL '1 hour')`,
		`INSERT INTO sesame_contact_codes (account_id, email, code_hash, security_generation, expires_at) VALUES ('acct-stored-address', 'walnut@example.invalid', sha256('fictional'), 0, NOW() + INTERVAL '1 hour')`,
		`INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at) VALUES ('verify-email', 'walnut@example.invalid', '', NOW() + INTERVAL '1 hour')`,
		`INSERT INTO sesame_support_requests (id, email, subject, message, app_version, diagnostic_code) VALUES ('ticket-stored-address', 'walnut@example.invalid', 'Fictional', 'Fictional', '', '')`,
		`INSERT INTO sesame_support_requests (id, email, subject, message, app_version, diagnostic_code) VALUES ('ticket-stored-address-typed', 'WALNUT@Example.invalid', 'Fictional', 'Fictional', '', '')`,
		`INSERT INTO sesame_support_access_links (token_hash, ticket_id, requester_email, expires_at) VALUES ('\x5a03', 'ticket-stored-address', 'walnut@example.invalid', NOW() + INTERVAL '1 hour')`,
	} {
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func everyRow(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	ctx := context.Background()
	names, err := db.QueryContext(ctx, `SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')`)
	if err != nil {
		t.Fatal(err)
	}
	defer names.Close()
	found := map[string]string{}
	for names.Next() {
		var table string
		if err := names.Scan(&table); err != nil {
			t.Fatal(err)
		}
		found[table] = ""
	}
	if err := names.Err(); err != nil {
		t.Fatal(err)
	}
	for table := range found {
		var rows string
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(string_agg(row::text, E'\n' ORDER BY row::text), '') FROM `+table+` row`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		found[table] = rows
	}
	return found
}

func TestNoTableHoldsAReadableAddressAndTurningItOffRestoresEveryRow(t *testing.T) {
	store, db := addressStore(t)
	seedAddresses(t, db)
	before := everyRow(t, db)
	for _, place := range addressColumns {
		if !strings.Contains(before[place.table], "walnut") {
			t.Fatalf("%s holds no address to encrypt", place.table)
		}
	}

	convertAddresses(t, store, "on")
	for table, rows := range everyRow(t, db) {
		if strings.Contains(rows, "walnut") {
			t.Errorf("%s holds a readable address", table)
		}
	}
	if err := store.CheckAddressesReadable(context.Background()); !errors.Is(err, ErrAddressesEncrypted) {
		t.Fatalf("encrypted addresses were not noticed: %v", err)
	}

	convertAddresses(t, store, "off")
	for table, rows := range everyRow(t, db) {
		if !strings.EqualFold(rows, before[table]) {
			t.Errorf("%s changed after turning encryption on and off", table)
		}
	}
	if err := store.CheckAddressesReadable(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPeopleFromBeforeAreStillFoundByTheirAddress(t *testing.T) {
	store, db := addressStore(t)
	seedAddresses(t, db)
	convertAddresses(t, store, "on")
	ctx := context.Background()

	user, _, err := store.FindByEmail(ctx, walnut)
	if err != nil || user.ID != walnutAccount || user.Email != walnut {
		t.Fatalf("sign-in found %+v, %v", user, err)
	}
	if user, found, err := store.CreatePasswordRecovery(ctx, walnut, HashSessionToken("fictional-reset"), time.Now().Add(time.Hour)); err != nil || !found || user.Email != walnut {
		t.Fatalf("password reset found %+v, %t, %v", user, found, err)
	}
	if _, err := store.Register(ctx, walnut, "fictional-hash", HashSessionToken("fictional-again"), time.Now().Add(time.Hour)); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("a second account with the same address: %v", err)
	}
	if delivery, err := store.VerificationEmailDelivery(ctx, walnutAccount); err != nil || delivery.State != VerificationEmailWaiting {
		t.Fatalf("queued confirmation = %+v, %v", delivery, err)
	}
	if _, err := store.AttachSupportTicket(ctx, walnutAccount, "ticket-stored-address"); err != nil {
		t.Fatalf("a ticket from the same address could not be added to the account: %v", err)
	}
}

func TestAChangedAddressIsStoredEncryptedAndUsed(t *testing.T) {
	store, db := addressStore(t)
	seedEmailAccount(t, db, walnutAccount, walnut, true)
	convertAddresses(t, store, "on")
	ctx := context.Background()
	token := HashSessionToken("fictional-change")
	if err := store.CreateEmailChange(ctx, walnutAccount, 0, "new-walnut@example.invalid", token, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	result, err := store.ConfirmEmailChangeAndRotateSession(ctx, TokenSessionRotation{
		TokenHash: token, AuthenticatedAt: now, SessionTokenHash: HashSessionToken("fictional-session"), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser",
	})
	if err != nil || result.PreviousEmail != walnut || result.User.Email != "new-walnut@example.invalid" {
		t.Fatalf("change = %+v, %v", result, err)
	}
	if user, _, err := store.FindByEmail(ctx, "new-walnut@example.invalid"); err != nil || user.ID != walnutAccount {
		t.Fatalf("sign-in with the new address found %+v, %v", user, err)
	}
	for table, rows := range everyRow(t, db) {
		if strings.Contains(rows, "walnut") {
			t.Errorf("%s holds a readable address", table)
		}
	}
}

func TestTheLongestRecoveryAddressFitsAndWorks(t *testing.T) {
	store, db := addressStore(t)
	convertAddresses(t, store, "on")
	seedUsernameAccount(t, db, walnutAccount, "keeper", "", false)
	longest := strings.Repeat("w", 64) + "@" + strings.Repeat("a", 320-65-len(".walnut.invalid")) + ".walnut.invalid"
	ctx, code := context.Background(), "123456"
	queued := func(*sql.Tx) error { return nil }
	if err := store.StartRecoveryEmail(ctx, walnutAccount, 0, longest, HashContactCode(walnutAccount, longest, code), time.Now().Add(time.Hour), queued); err != nil {
		t.Fatal(err)
	}
	notify := func(*sql.Tx, User, string) error { return nil }
	user, err := store.ConfirmRecoveryEmail(ctx, walnutAccount, 0, code, time.Now(), notify)
	if err != nil || user.Email != longest {
		t.Fatalf("recovery address = %q, %v", user.Email, err)
	}
	addresses, err := noticeAddressesForTest(ctx, db, store.text, walnutAccount)
	if err != nil || len(addresses) != 1 || addresses[0] != longest {
		t.Fatalf("notices go to %q, %v", addresses, err)
	}
}

func TestARecoveryAddressThatIsAlsoTheMailboxGetsOneNotice(t *testing.T) {
	store, db := addressStore(t)
	seedUsernameAccount(t, db, walnutAccount, "keeper", walnut, true)
	convertAddresses(t, store, "on")
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes) VALUES ($1, $1, $1, $2, 1)`, walnutAccount, walnut); err != nil {
		t.Fatal(err)
	}
	if addresses, err := noticeAddressesForTest(ctx, db, store.text, walnutAccount); err != nil || len(addresses) != 1 || addresses[0] != walnut {
		t.Fatalf("notices go to %q, %v", addresses, err)
	}
}

func noticeAddressesForTest(ctx context.Context, db *sql.DB, sealer *authkit.TextSealer, accountID string) ([]string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return NoticeAddresses(ctx, tx, sealer, accountID)
}

func TestAnInviteForOneAddressAdmitsOnlyThatAddress(t *testing.T) {
	store, db := addressStore(t)
	seedInvite(t, db, "fictional-walnut-invite", walnut, 0, time.Hour, false)
	convertAddresses(t, store, "on")
	register := func(email string) (User, error) {
		now := time.Now().UTC()
		return store.RegisterEligible(context.Background(), Registration{
			Email: email, PasswordHash: "fictional-hash", VerificationTokenHash: HashSessionToken("fictional-" + email), VerificationExpiresAt: now.Add(time.Hour),
			InviteHash: HashSessionToken("fictional-walnut-invite"), TermsAcceptedAt: now, TermsVersion: "fictional", PrivacyAcknowledgedAt: now, PrivacyVersion: "fictional",
		})
	}
	if _, err := register("other-walnut@example.invalid"); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("another address used the invite: %v", err)
	}
	if user, err := register(walnut); err != nil || user.Email != walnut {
		t.Fatalf("the invited address = %+v, %v", user, err)
	}
}

func TestDeletingAnAccountStillRemovesWhatItsAddressSent(t *testing.T) {
	store, db := addressStore(t)
	seedAddresses(t, db)
	convertAddresses(t, store, "on")
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, walnutAccount); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM sesame_support_requests WHERE id LIKE 'ticket-stored-address%')
			+ (SELECT COUNT(*) FROM sesame_beta_eligibility WHERE email = $1)`, store.text.StoredAddress(walnut)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows were left behind, %v", left, err)
	}
}

func TestAWrongKeyChangesNothingAndNeverShowsAnAddress(t *testing.T) {
	store, db := addressStore(t)
	seedAddresses(t, db)
	convertAddresses(t, store, "on")
	before := everyRow(t, db)
	wrong := textSealerWith(t, 8)
	wrong.SealAddresses()
	store.UseTextSealer(wrong)
	if _, err := store.ConvertStoredAddresses(context.Background()); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Fatalf("a wrong key was accepted: %v", err)
	}
	if user, _, err := store.FindByID(context.Background(), walnutAccount); !errors.Is(err, authkit.ErrTextUnreadable) || user.Email != "" {
		t.Fatalf("a wrong key gave %+v, %v", user, err)
	}
	for table, rows := range everyRow(t, db) {
		if rows != before[table] {
			t.Errorf("%s changed under a wrong key", table)
		}
	}
}

func TestAChangeThatStopsHalfwayLeavesEveryAddressAsItWas(t *testing.T) {
	store, db := addressStore(t)
	seedAddresses(t, db)
	ctx := context.Background()
	refuse := func(statement string) {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	refuse(`ALTER TABLE sesame_support_access_links ADD CONSTRAINT fictional_stop CHECK (requester_email LIKE '%@%')`)
	t.Cleanup(func() { refuse(`ALTER TABLE sesame_support_access_links DROP CONSTRAINT IF EXISTS fictional_stop`) })
	before := everyRow(t, db)
	sealer := textSealerWith(t, 9)
	sealer.SealAddresses()
	store.UseTextSealer(sealer)
	if _, err := store.ConvertStoredAddresses(ctx); err == nil {
		t.Fatal("the change went through")
	}
	for table, rows := range everyRow(t, db) {
		if rows != before[table] {
			t.Errorf("%s was changed by a change that failed", table)
		}
	}
}
