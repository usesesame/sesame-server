package accounts

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/names"
)

const signupNameKey = "fictional-name-pepper-shared-by-database-tests"

func signupClaims(t *testing.T, db *sql.DB) *names.Claims {
	t.Helper()
	claims, err := names.Open(context.Background(), db, signupNameKey)
	if err != nil || !claims.Ready() {
		t.Fatalf("open name claims: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
	})
	return claims
}

func signupInput(t *testing.T, claims NameClaimer, username string, marker byte) UsernameRegistration {
	t.Helper()
	_, codeHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	now := time.Now().UTC()
	return UsernameRegistration{
		Username: username, PasswordHash: "fictional-signup-hash", RecoveryCodeHash: codeHash,
		AllowPublic: true, TermsAcceptedAt: now, TermsVersion: "fictional-terms",
		PrivacyAcknowledgedAt: now, PrivacyVersion: "fictional-privacy",
		Names: claims, SessionTokenHash: bytes.Repeat([]byte{marker}, 32),
		SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Fictional browser", Now: now,
	}
}

func deleteUsernameOnCleanup(t *testing.T, db *sql.DB, username string) {
	t.Helper()
	clear := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE username = $1`, username)
	}
	clear()
	t.Cleanup(clear)
}

func countAccountsNamed(t *testing.T, db *sql.DB, username string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_accounts WHERE username = $1`, username).Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	return count
}

func nameTaken(t *testing.T, claims *names.Claims, name string) bool {
	t.Helper()
	taken, err := claims.Taken(context.Background(), name)
	if err != nil {
		t.Fatalf("check %s: %v", name, err)
	}
	return taken
}

func seedInvite(t *testing.T, db *sql.DB, code string, email any, uses int, expiresIn time.Duration, revoked bool) []byte {
	t.Helper()
	hash := HashSessionToken(code)
	clear := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE code_hash = $1`, hash)
	}
	clear()
	t.Cleanup(clear)
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_beta_invites (code_hash, email, max_uses, uses, expires_at, revoked_at)
		VALUES ($1, $2, 1, $3, NOW() + $4::interval, CASE WHEN $5::boolean THEN NOW() ELSE NULL END)
	`, hash, email, uses, expiresIn.String(), revoked); err != nil {
		t.Fatalf("seed invite: %v", err)
	}
	return hash
}

func TestRecoveryCodesReadTheWayPeopleTypeThem(t *testing.T) {
	code, hash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("new code: %v", err)
	}
	groups := strings.Split(code, "-")
	if len(groups) != 5 {
		t.Fatalf("code %q has %d groups, want 5", code, len(groups))
	}
	for _, group := range groups {
		if len(group) != 5 || strings.Trim(group, recoveryCodeAlphabet) != "" {
			t.Fatalf("code %q has a malformed group %q", code, group)
		}
	}
	for _, typed := range []string{code, strings.ToLower(code), strings.ReplaceAll(code, "-", " "), strings.ReplaceAll(code, "-", "")} {
		got, ok := HashRecoveryCode(typed)
		if !ok || !bytes.Equal(got, hash) {
			t.Fatalf("typed %q did not match the code", typed)
		}
	}
	plain := strings.ReplaceAll(code, "-", "")
	const fixed = "0123456789ABCDEFGHJKMNPQR"
	fixedHash, ok := HashRecoveryCode(fixed)
	if !ok {
		t.Fatalf("code %q was refused", fixed)
	}
	for _, typed := range []string{
		"O123456789ABCDEFGHJKMNPQR", "o123456789ABCDEFGHJKMNPQR",
		"0I23456789ABCDEFGHJKMNPQR", "0i23456789ABCDEFGHJKMNPQR",
		"0L23456789ABCDEFGHJKMNPQR", "0l23456789ABCDEFGHJKMNPQR",
		strings.Repeat("-", 64-len(fixed)) + fixed,
	} {
		if got, ok := HashRecoveryCode(typed); !ok || !bytes.Equal(got, fixedHash) {
			t.Fatalf("typed %q did not match %q", typed, fixed)
		}
	}
	if _, ok := HashRecoveryCode(strings.Repeat("-", 65-len(fixed)) + fixed); ok {
		t.Fatal("an input of 65 characters was accepted")
	}
	for _, bad := range []string{"", plain[:24], plain + "0", plain[:24] + "U", plain[:24] + "!", strings.Repeat("0", 65), plain[:24] + "é"} {
		if _, ok := HashRecoveryCode(bad); ok {
			t.Fatalf("malformed code %q was accepted", bad)
		}
	}
	other, otherHash, err := NewRecoveryCode()
	if err != nil || other == code || bytes.Equal(otherHash, hash) {
		t.Fatalf("two codes matched: %q and %q, %v", code, other, err)
	}
	seen := map[rune]bool{}
	for i := 0; i < 40; i++ {
		next, _, err := NewRecoveryCode()
		if err != nil {
			t.Fatalf("new code: %v", err)
		}
		for _, r := range strings.ReplaceAll(next, "-", "") {
			seen[r] = true
		}
	}
	if len(seen) != len(recoveryCodeAlphabet) {
		t.Fatalf("1,000 code characters used %d of the %d letters", len(seen), len(recoveryCodeAlphabet))
	}
}

func TestUsernameSignUpCreatesAReadyAccountWithASession(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	deleteUsernameOnCleanup(t, db, "fictional-signup")

	input := signupInput(t, claims, "fictional-signup", 61)
	user, err := store.RegisterWithUsername(ctx, input)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if user.Username != "fictional-signup" || user.Email != "" || !user.Ready || !user.BetaAccess {
		t.Fatalf("registered user = %+v", user)
	}
	session, err := store.UserBySession(ctx, input.SessionTokenHash)
	if err != nil || session.ID != user.ID {
		t.Fatalf("session after sign-up: %+v, %v", session, err)
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, `SELECT recovery_code_hash FROM sesame_accounts WHERE id = $1`, user.ID).Scan(&stored); err != nil || !bytes.Equal(stored, input.RecoveryCodeHash) {
		t.Fatalf("stored recovery code hash = %x, %v", stored, err)
	}
	if !nameTaken(t, claims, "fictional-signup") {
		t.Fatal("sign-up did not claim its name")
	}
	if found, _, err := store.FindByUsername(ctx, "fictional-signup"); err != nil || found.ID != user.ID {
		t.Fatalf("find by username: %+v, %v", found, err)
	}
}

func TestUsernameSignUpRefusesTakenNamesAndCreatesNothing(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	for _, name := range []string{"fictional-first", "fictional-held", "admin", "fictional-closed"} {
		deleteUsernameOnCleanup(t, db, name)
	}

	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "fictional-first", 62)); err != nil {
		t.Fatalf("first sign-up: %v", err)
	}
	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "fictional-first", 63)); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("second sign-up with the same name: %v, want ErrTaken", err)
	}
	if got := countAccountsNamed(t, db, "fictional-first"); got != 1 {
		t.Fatalf("%d accounts hold the name, want 1", got)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := claims.Claim(ctx, tx, "fictional-held", time.Now()); err != nil {
		t.Fatalf("claim as a mailbox would: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "fictional-held", 64)); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("sign-up with a claimed name: %v, want ErrTaken", err)
	}
	if got := countAccountsNamed(t, db, "fictional-held"); got != 0 {
		t.Fatalf("a claimed name made %d accounts", got)
	}
	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "admin", 65)); !errors.Is(err, names.ErrInvalid) {
		t.Fatalf("sign-up with a reserved name: %v, want ErrInvalid", err)
	}
	if _, err := store.RegisterWithUsername(ctx, signupInput(t, &names.Claims{}, "fictional-closed", 66)); !errors.Is(err, names.ErrUnavailable) {
		t.Fatalf("sign-up with closed claims: %v, want ErrUnavailable", err)
	}
	if got := countAccountsNamed(t, db, "fictional-closed"); got != 0 {
		t.Fatalf("closed claims made %d accounts", got)
	}
}

func TestARefusedUsernameSignUpLeavesTheNameFree(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	seedUsernameAccount(t, db, "acct-unclaimed", "fictional-unclaimed", "", false)

	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "fictional-unclaimed", 67)); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("sign-up over an existing username: %v, want ErrTaken", err)
	}
	if nameTaken(t, claims, "fictional-unclaimed") {
		t.Fatal("the refused sign-up left its claim behind")
	}

	input := signupInput(t, claims, "fictional-invited", 68)
	input.AllowPublic = false
	input.InviteHash = HashSessionToken("fictional-missing-invite")
	deleteUsernameOnCleanup(t, db, "fictional-invited")
	if _, err := store.RegisterWithUsername(ctx, input); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("sign-up with an unknown invite: %v, want ErrNotEligible", err)
	}
	if nameTaken(t, claims, "fictional-invited") {
		t.Fatal("an ineligible sign-up claimed its name")
	}
}

func TestTwoSignUpsRacingForOneNameMakeOneAccount(t *testing.T) {
	store, db := lifecycleTestStore(t)
	claims := signupClaims(t, db)
	deleteUsernameOnCleanup(t, db, "fictional-race")

	inputs := []UsernameRegistration{
		signupInput(t, claims, "fictional-race", 69),
		signupInput(t, claims, "fictional-race", 70),
		signupInput(t, claims, "fictional-race", 71),
		signupInput(t, claims, "fictional-race", 72),
	}
	var wg sync.WaitGroup
	results := make([]error, len(inputs))
	start := make(chan struct{})
	for i := range inputs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, results[i] = store.RegisterWithUsername(context.Background(), inputs[i])
		}(i)
	}
	close(start)
	wg.Wait()
	created := 0
	for _, err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, names.ErrTaken):
		default:
			t.Fatalf("racing sign-up failed with %v", err)
		}
	}
	if created != 1 || countAccountsNamed(t, db, "fictional-race") != 1 {
		t.Fatalf("%d sign-ups succeeded, want exactly 1", created)
	}
}

func TestUsernameSignUpInInviteModeNeedsAnUnboundUnusedInvite(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)

	cases := []struct {
		name      string
		email     any
		uses      int
		expiresIn time.Duration
		revoked   bool
	}{
		{name: "fictional-bound", email: "invited@example.invalid", expiresIn: time.Hour},
		{name: "fictional-used", uses: 1, expiresIn: time.Hour},
		{name: "fictional-expired", expiresIn: -time.Hour},
		{name: "fictional-revoked", expiresIn: time.Hour, revoked: true},
	}
	for i, tc := range cases {
		deleteUsernameOnCleanup(t, db, tc.name)
		input := signupInput(t, claims, tc.name, byte(73+i))
		input.AllowPublic = false
		input.InviteHash = seedInvite(t, db, "code-"+tc.name, tc.email, tc.uses, tc.expiresIn, tc.revoked)
		if _, err := store.RegisterWithUsername(ctx, input); !errors.Is(err, ErrNotEligible) {
			t.Fatalf("%s: %v, want ErrNotEligible", tc.name, err)
		}
		if countAccountsNamed(t, db, tc.name) != 0 || nameTaken(t, claims, tc.name) {
			t.Fatalf("%s: the refused sign-up left an account or a claim", tc.name)
		}
	}
	deleteUsernameOnCleanup(t, db, "fictional-noinvite")
	input := signupInput(t, claims, "fictional-noinvite", 78)
	input.AllowPublic = false
	if _, err := store.RegisterWithUsername(ctx, input); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("invite mode with no invite: %v, want ErrNotEligible", err)
	}

	deleteUsernameOnCleanup(t, db, "fictional-welcome")
	deleteUsernameOnCleanup(t, db, "fictional-second")
	input = signupInput(t, claims, "fictional-welcome", 79)
	input.AllowPublic = false
	input.InviteHash = seedInvite(t, db, "code-welcome", nil, 0, time.Hour, false)
	if _, err := store.RegisterWithUsername(ctx, input); err != nil {
		t.Fatalf("sign-up with an unbound invite: %v", err)
	}
	var uses int
	if err := db.QueryRowContext(ctx, `SELECT uses FROM sesame_beta_invites WHERE code_hash = $1`, input.InviteHash).Scan(&uses); err != nil || uses != 1 {
		t.Fatalf("invite uses = %d, %v; want 1", uses, err)
	}
	second := signupInput(t, claims, "fictional-second", 80)
	second.AllowPublic = false
	second.InviteHash = input.InviteHash
	if _, err := store.RegisterWithUsername(ctx, second); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("second sign-up with a used invite: %v, want ErrNotEligible", err)
	}
}

func seedRecoverableAccount(t *testing.T, store *PostgresStore, db *sql.DB, claims *names.Claims, username string, marker byte) (User, string) {
	t.Helper()
	deleteUsernameOnCleanup(t, db, username)
	code, codeHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	input := signupInput(t, claims, username, marker)
	input.RecoveryCodeHash = codeHash
	user, err := store.RegisterWithUsername(context.Background(), input)
	if err != nil {
		t.Fatalf("register %s: %v", username, err)
	}
	return user, code
}

func codeRecovery(t *testing.T, username, code string, marker byte) CodeRecovery {
	t.Helper()
	codeHash, ok := HashRecoveryCode(code)
	if !ok {
		t.Fatalf("code %q does not parse", code)
	}
	_, nextHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("next code: %v", err)
	}
	now := time.Now().UTC()
	return CodeRecovery{
		Username: username, CodeHash: codeHash, NextCodeHash: nextHash, PasswordHash: "fictional-recovered-hash",
		SessionTokenHash: bytes.Repeat([]byte{marker}, 32), SessionExpiresAt: now.Add(time.Hour),
		SessionLabel: "Fictional browser", AuthenticatedAt: now,
	}
}

func TestARecoveryCodeResetsEveryCredentialOnce(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	user, code := seedRecoverableAccount(t, store, db, claims, "fictional-recover", 81)
	other, otherCode := seedRecoverableAccount(t, store, db, claims, "fictional-bystander", 82)

	oldSession := seedUsernameSession(t, store, user.ID, 83)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_webauthn_credentials (credential_id, account_id, credential, name)
		VALUES ('\xf1f2f3f4'::bytea, $1, '{}'::jsonb, 'Fictional key')
	`, user.ID); err != nil {
		t.Fatalf("seed passkey: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, expires_at)
		VALUES ($1, $2, $3, NOW() + INTERVAL '1 hour'), ($4, $2, $5, NOW() + INTERVAL '1 hour')
	`, bytes.Repeat([]byte{84}, 32), user.ID, TokenRecoverPassword, bytes.Repeat([]byte{85}, 32), TokenChangeEmail); err != nil {
		t.Fatalf("seed pending links: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_desktop_connections (token_hash, account_id, device_id, device_name, expires_at)
		VALUES ($1, $2, 'fictional-recover-desktop', 'Fictional desktop', NOW() + INTERVAL '1 day')
	`, bytes.Repeat([]byte{97}, 32), user.ID); err != nil {
		t.Fatalf("seed desktop: %v", err)
	}
	var generation int64
	if err := db.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, user.ID).Scan(&generation); err != nil {
		t.Fatalf("read generation: %v", err)
	}

	if _, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, otherCode)); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("another account's code: %v, want ErrRecoveryCodeInvalid", err)
	}
	if _, err := store.RecoverWithCode(ctx, codeRecovery(t, user.Username, otherCode, 86)); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("recovery with another account's code: %v, want ErrRecoveryCodeInvalid", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, "fictional-nobody", mustHashCode(t, code)); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("an unknown name: %v, want ErrRecoveryCodeInvalid", err)
	}

	input := codeRecovery(t, user.Username, code, 87)
	recovered, err := store.RecoverWithCode(ctx, input)
	if err != nil || recovered.ID != user.ID {
		t.Fatalf("recover: %+v, %v", recovered, err)
	}
	if _, err := store.UserBySession(ctx, oldSession); err == nil {
		t.Fatal("the old session survived the recovery")
	}
	if session, err := store.UserBySession(ctx, input.SessionTokenHash); err != nil || session.ID != user.ID {
		t.Fatalf("the new session: %+v, %v", session, err)
	}
	var passwordHash string
	var storedCode []byte
	var newGeneration int64
	var passkeys, links, desktops int
	if err := db.QueryRowContext(ctx, `
		SELECT password_hash, recovery_code_hash, security_generation,
			(SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = $1),
			(SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1 AND used_at IS NULL),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE account_id = $1)
		FROM sesame_accounts WHERE id = $1
	`, user.ID).Scan(&passwordHash, &storedCode, &newGeneration, &passkeys, &links, &desktops); err != nil {
		t.Fatalf("read account: %v", err)
	}
	if passwordHash != "fictional-recovered-hash" || !bytes.Equal(storedCode, input.NextCodeHash) || newGeneration <= generation || passkeys != 0 || links != 0 || desktops != 0 {
		t.Fatalf("after recovery: hash %q, code replaced %v, generation %d to %d, %d passkeys, %d pending links, %d desktops",
			passwordHash, bytes.Equal(storedCode, input.NextCodeHash), generation, newGeneration, passkeys, links, desktops)
	}
	if _, err := store.RecoverWithCode(ctx, codeRecovery(t, user.Username, code, 88)); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("the used code again: %v, want ErrRecoveryCodeInvalid", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, other.Username, mustHashCode(t, otherCode)); err != nil {
		t.Fatalf("the other account's code stopped working: %v", err)
	}
}

func mustHashCode(t *testing.T, code string) []byte {
	t.Helper()
	hash, ok := HashRecoveryCode(code)
	if !ok {
		t.Fatalf("code %q does not parse", code)
	}
	return hash
}

func TestOneRecoveryCodeUsedTwiceAtOnceSucceedsOnce(t *testing.T) {
	store, db := lifecycleTestStore(t)
	claims := signupClaims(t, db)
	user, code := seedRecoverableAccount(t, store, db, claims, "fictional-twice", 89)

	inputs := []CodeRecovery{codeRecovery(t, user.Username, code, 90), codeRecovery(t, user.Username, code, 91), codeRecovery(t, user.Username, code, 92)}
	var wg sync.WaitGroup
	results := make([]error, len(inputs))
	start := make(chan struct{})
	for i := range inputs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, results[i] = store.RecoverWithCode(context.Background(), inputs[i])
		}(i)
	}
	close(start)
	wg.Wait()
	succeeded := 0
	for _, err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrRecoveryCodeInvalid):
		default:
			t.Fatalf("racing recovery failed with %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d recoveries succeeded with one code, want 1", succeeded)
	}
}

func TestASuspendedAccountCannotRecoverWithItsCode(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	user, code := seedRecoverableAccount(t, store, db, claims, "fictional-suspended", 93)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	found, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, code))
	if err != nil || !found.Suspended {
		t.Fatalf("lookup of a suspended account: %+v, %v", found, err)
	}
	input := codeRecovery(t, user.Username, code, 94)
	if _, err := store.RecoverWithCode(ctx, input); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("recovery of a suspended account: %v, want ErrRecoveryCodeInvalid", err)
	}
	var passwordHash string
	if err := db.QueryRowContext(ctx, `SELECT password_hash FROM sesame_accounts WHERE id = $1`, user.ID).Scan(&passwordHash); err != nil || passwordHash != "fictional-signup-hash" {
		t.Fatalf("a suspended account's password changed to %q, %v", passwordHash, err)
	}
	if _, err := store.UserBySession(ctx, input.SessionTokenHash); err == nil {
		t.Fatal("a suspended account got a session")
	}
}

func TestReplacingTheRecoveryCodeEndsTheOldOne(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	user, code := seedRecoverableAccount(t, store, db, claims, "fictional-replace", 95)

	next, nextHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if err := store.ReplaceRecoveryCode(ctx, user.ID, user.SecurityGeneration+1, nextHash); !errors.Is(err, ErrSecurityStateChanged) {
		t.Fatalf("replace with a stale generation: %v, want ErrSecurityStateChanged", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, code)); err != nil {
		t.Fatalf("a refused replacement ended the code: %v", err)
	}
	if err := store.ReplaceRecoveryCode(ctx, user.ID, user.SecurityGeneration, nextHash); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, code)); !errors.Is(err, ErrRecoveryCodeInvalid) {
		t.Fatalf("the old code after a replacement: %v, want ErrRecoveryCodeInvalid", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, next)); err != nil {
		t.Fatalf("the new code: %v", err)
	}
	if set, err := store.HasRecoveryCode(ctx, user.ID); err != nil || !set {
		t.Fatalf("has recovery code = %v, %v", set, err)
	}
	if err := store.ChangePasswordAndRotateSession(ctx, PasswordRotation{
		AccountID: user.ID, ExpectedPasswordHash: "fictional-signup-hash", PasswordHash: "fictional-changed-hash",
		SessionTokenHash: bytes.Repeat([]byte{96}, 32), SessionExpiresAt: time.Now().Add(time.Hour),
		SessionLabel: "Fictional browser", AuthenticatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if _, err := store.AccountForRecoveryCode(ctx, user.Username, mustHashCode(t, next)); err != nil {
		t.Fatalf("a password change ended the recovery code: %v", err)
	}
	var generation int64
	if err := db.QueryRowContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1 RETURNING security_generation`, user.ID).Scan(&generation); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	_, suspendedHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if err := store.ReplaceRecoveryCode(ctx, user.ID, generation, suspendedHash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replace for a suspended account: %v, want ErrNotFound", err)
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, `SELECT recovery_code_hash FROM sesame_accounts WHERE id = $1`, user.ID).Scan(&stored); err != nil || !bytes.Equal(stored, mustHashCode(t, next)) {
		t.Fatalf("a refused replacement for a suspended account changed the code: %v", err)
	}
}

func usernameChoice(t *testing.T, claims NameClaimer, accountID, username string, generation int64) UsernameChoice {
	t.Helper()
	_, codeHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	return UsernameChoice{AccountID: accountID, ExpectedGeneration: generation, Username: username, RecoveryCodeHash: codeHash, Names: claims, Now: time.Now().UTC()}
}

func TestAnOlderAccountChoosesAUsernameOnceWithAVerifiedEmail(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	seedEmailAccount(t, db, "acct-choose", "choose@example.invalid", true)
	seedEmailAccount(t, db, "acct-choose-unverified", "choose-unverified@example.invalid", false)

	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-choose-unverified", "fictional-unproven", 0)); !errors.Is(err, ErrEmailUnverified) {
		t.Fatalf("an unverified account chose a name: %v, want ErrEmailUnverified", err)
	}
	if nameTaken(t, claims, "fictional-unproven") {
		t.Fatal("a refused choice claimed its name")
	}
	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-choose", "fictional-chosen", 7)); !errors.Is(err, ErrSecurityStateChanged) {
		t.Fatalf("a choice with a stale generation: %v, want ErrSecurityStateChanged", err)
	}
	choice := usernameChoice(t, claims, "acct-choose", "fictional-chosen", 0)
	user, err := store.ChooseUsername(ctx, choice)
	if err != nil {
		t.Fatalf("choose: %v", err)
	}
	if user.Username != "fictional-chosen" || user.Email != "choose@example.invalid" || !user.EmailVerified || !user.Ready {
		t.Fatalf("after the choice: %+v", user)
	}
	if !nameTaken(t, claims, "fictional-chosen") {
		t.Fatal("the choice did not claim its name")
	}
	if _, _, err := store.FindByEmail(ctx, "choose@example.invalid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sign-in lookup by email after the choice: %v, want ErrNotFound", err)
	}
	if found, _, err := store.FindByUsername(ctx, "fictional-chosen"); err != nil || found.ID != "acct-choose" {
		t.Fatalf("sign-in lookup by username: %+v, %v", found, err)
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, `SELECT recovery_code_hash FROM sesame_accounts WHERE id = 'acct-choose'`).Scan(&stored); err != nil || !bytes.Equal(stored, choice.RecoveryCodeHash) {
		t.Fatalf("the choice did not store a recovery code: %v", err)
	}
	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-choose", "fictional-again", 0)); !errors.Is(err, ErrUsernameAlreadySet) {
		t.Fatalf("a second choice: %v, want ErrUsernameAlreadySet", err)
	}
	if nameTaken(t, claims, "fictional-again") {
		t.Fatal("a refused second choice claimed its name")
	}
	seedEmailAccount(t, db, "acct-choose-suspended", "choose-suspended@example.invalid", true)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = 'acct-choose-suspended'`); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-choose-suspended", "fictional-suspended-choice", 0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a suspended account chose a name: %v, want ErrNotFound", err)
	}
	if nameTaken(t, claims, "fictional-suspended-choice") {
		t.Fatal("a suspended account's refused choice claimed its name")
	}
	seedEmailAccount(t, db, "acct-choose-late", "choose-late@example.invalid", true)
	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-choose-late", "fictional-chosen", 0)); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("choosing a taken name: %v, want ErrTaken", err)
	}
}

func TestAnAccountWithAMailboxKeepsItsMailboxName(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	seedEmailAccount(t, db, "acct-mailbox-owner", "mailbox-owner@example.invalid", true)
	clear := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_mail_mailboxes WHERE account_id = 'acct-mailbox-owner'`)
	}
	clear()
	t.Cleanup(clear)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, mail_shard, quota_bytes)
		VALUES ('fictional-mailbox-0001', 'acct-mailbox-owner', 'fictional-sub-mailbox-owner', 'Kept-Box@mail.example.test', 'shard-a', 1024)
	`); err != nil {
		t.Fatalf("seed mailbox: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := claims.Claim(ctx, tx, "kept-box", time.Now()); err != nil {
		t.Fatalf("claim the mailbox name: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	user, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-mailbox-owner", "fictional-other-name", 0))
	if err != nil || user.Username != "kept-box" {
		t.Fatalf("choice with a mailbox: %+v, %v; want kept-box", user, err)
	}
	if nameTaken(t, claims, "fictional-other-name") {
		t.Fatal("the asked-for name was claimed although the mailbox name was used")
	}
}

func TestAnEmailAccountCannotStoreARecoveryCode(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-email-code", "email-code@example.invalid", true)
	_, codeHash, err := NewRecoveryCode()
	if err != nil {
		t.Fatalf("code: %v", err)
	}
	if err := store.ReplaceRecoveryCode(ctx, "acct-email-code", 0, codeHash); !errors.Is(err, ErrNotUsernameAccount) {
		t.Fatalf("a recovery code for an email account: %v, want ErrNotUsernameAccount", err)
	}
	if set, err := store.HasRecoveryCode(ctx, "acct-email-code"); err != nil || set {
		t.Fatalf("an email account has a recovery code = %v, %v", set, err)
	}
}

func TestALegacyMailboxNameOutsideTheNameRulesIsNotGivenAsAUsername(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	seedEmailAccount(t, db, "acct-legacy-box", "legacy-box@example.invalid", true)
	clear := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_mail_mailboxes WHERE account_id = 'acct-legacy-box'`)
	}
	clear()
	t.Cleanup(clear)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, mail_shard, quota_bytes)
		VALUES ('fictional-mailbox-0002', 'acct-legacy-box', 'fictional-sub-legacy-box', 'account@mail.example.test', 'shard-a', 1024)
	`); err != nil {
		t.Fatalf("seed mailbox: %v", err)
	}
	if _, err := store.ChooseUsername(ctx, usernameChoice(t, claims, "acct-legacy-box", "fictional-legacy-name", 0)); !errors.Is(err, names.ErrInvalid) {
		t.Fatalf("choice with a reserved legacy mailbox name: %v, want names.ErrInvalid", err)
	}
	var username sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT username FROM sesame_accounts WHERE id = 'acct-legacy-box'`).Scan(&username); err != nil || username.Valid {
		t.Fatalf("username after the refusal = %v, %v", username, err)
	}
}

func TestAStatementRecordedAfterWaitingForTheAccountBelongsToItsSuspension(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-late-statement", "late-statement@example.invalid", true)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var started time.Time
	if err := tx.QueryRowContext(ctx, `SELECT now()`).Scan(&started); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = clock_timestamp(), suspended_reason = 'abuse' WHERE id = 'acct-late-statement'`); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if _, err := RecordNotice(ctx, tx, NoticeEntry{
		AccountID: "acct-late-statement", Kind: "statement-of-reasons", Subject: "Fictional late statement",
		Body: "Fictional statement body.", SuspensionReason: "abuse",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	statement, found, err := store.LatestSuspensionStatement(ctx, "acct-late-statement")
	if err != nil || !found || statement.Subject != "Fictional late statement" {
		t.Fatalf("a statement recorded after the suspension committed = %+v %v %v", statement, found, err)
	}
}

func TestAContactCodeExpiresByTheClockAfterTheLock(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	user, _ := seedRecoverableAccount(t, store, db, claims, "fictional-stale-clock", 97)
	email := "stale-clock@example.invalid"
	expiresAt := time.Now().Add(-time.Second)
	if err := store.StartRecoveryEmail(ctx, user.ID, user.SecurityGeneration, email, HashContactCode(user.ID, email, "123456"), expiresAt, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.ConfirmRecoveryEmail(ctx, user.ID, user.SecurityGeneration, "123456", expiresAt.Add(-time.Minute), nil); !errors.Is(err, ErrContactCodeInvalid) {
		t.Fatalf("a code past its expiry with an earlier clock reading: %v, want ErrContactCodeInvalid", err)
	}
	var recovery sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT email FROM sesame_accounts WHERE id = $1`, user.ID).Scan(&recovery); err != nil || recovery.Valid {
		t.Fatalf("recovery email after an expired code = %v, %v", recovery, err)
	}
}

func mailInvited(t *testing.T, db *sql.DB, column, value string) bool {
	t.Helper()
	var invited bool
	if err := db.QueryRowContext(context.Background(), `SELECT mail_invited FROM sesame_accounts WHERE `+column+` = $1`, value).Scan(&invited); err != nil {
		t.Fatalf("read the Mail invitation of %s: %v", value, err)
	}
	return invited
}

func TestPublicSignUpGivesMailOnlyToInvitedPeople(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)

	deleteUsernameOnCleanup(t, db, "fictional-passerby")
	if _, err := store.RegisterWithUsername(ctx, signupInput(t, claims, "fictional-passerby", 91)); err != nil {
		t.Fatal(err)
	}
	if mailInvited(t, db, "username", "fictional-passerby") {
		t.Fatal("a sign-up without an invite was given Mail")
	}

	deleteUsernameOnCleanup(t, db, "fictional-guest")
	guest := signupInput(t, claims, "fictional-guest", 92)
	guest.InviteHash = seedInvite(t, db, "code-guest", nil, 0, time.Hour, false)
	if _, err := store.RegisterWithUsername(ctx, guest); err != nil {
		t.Fatal(err)
	}
	if !mailInvited(t, db, "username", "fictional-guest") {
		t.Fatal("an invited sign-up was not given Mail")
	}

	for index, name := range []string{"fictional-reuse", "fictional-late"} {
		deleteUsernameOnCleanup(t, db, name)
		input := signupInput(t, claims, name, byte(93+index))
		input.InviteHash = guest.InviteHash
		if name == "fictional-late" {
			input.InviteHash = seedInvite(t, db, "code-late", nil, 0, -time.Hour, false)
		}
		if _, err := store.RegisterWithUsername(ctx, input); !errors.Is(err, ErrNotEligible) {
			t.Fatalf("%s: %v, want ErrNotEligible", name, err)
		}
		if countAccountsNamed(t, db, name) != 0 || nameTaken(t, claims, name) {
			t.Fatalf("%s: the refused sign-up left an account or a claim", name)
		}
	}

	for index, invited := range []bool{false, true} {
		email := []string{"passerby@example.invalid", "guest@example.invalid"}[index]
		clear := func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE email = $1`, email)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_eligibility WHERE email = $1`, email)
		}
		clear()
		t.Cleanup(clear)
		now := time.Now().UTC()
		input := Registration{
			Email: email, PasswordHash: "fictional-signup-hash", AllowPublic: true,
			VerificationTokenHash: HashSessionToken("fictional-verification-" + email), VerificationExpiresAt: now.Add(time.Hour),
			TermsAcceptedAt: now, TermsVersion: "fictional-terms", PrivacyAcknowledgedAt: now, PrivacyVersion: "fictional-privacy",
		}
		if invited {
			input.InviteHash = seedInvite(t, db, "code-email-guest", email, 0, time.Hour, false)
		}
		if _, err := store.RegisterEligible(ctx, input); err != nil {
			t.Fatalf("%s: %v", email, err)
		}
		if got := mailInvited(t, db, "email", email); got != invited {
			t.Fatalf("%s: Mail invitation = %v, want %v", email, got, invited)
		}
	}
}

func TestAWithdrawnInvitationStaysWithdrawnAfterTheAccountIsDeleted(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const email = "withdrawn@example.invalid"
	deleteAccount := func() {
		if _, err := db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE email = $1`, email); err != nil {
			t.Fatal(err)
		}
	}
	clear := func() {
		deleteAccount()
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_beta_eligibility WHERE email = $1`, email)
	}
	clear()
	t.Cleanup(clear)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_beta_eligibility (email, status) VALUES ($1, 'revoked')`, email); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		now := time.Now().UTC()
		if _, err := store.RegisterEligible(ctx, Registration{
			Email: email, PasswordHash: "fictional-signup-hash", AllowPublic: true,
			VerificationTokenHash: HashSessionToken([]string{"fictional-withdrawn-1", "fictional-withdrawn-2"}[attempt]), VerificationExpiresAt: now.Add(time.Hour),
			TermsAcceptedAt: now, TermsVersion: "fictional-terms", PrivacyAcknowledgedAt: now, PrivacyVersion: "fictional-privacy",
		}); err != nil {
			t.Fatalf("sign-up %d: %v", attempt+1, err)
		}
		if mailInvited(t, db, "email", email) {
			t.Fatalf("sign-up %d gave Mail to someone whose invitation was withdrawn", attempt+1)
		}
		deleteAccount()
	}
}

func TestMailRegistrationRechecksThePauseInBothTransactions(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	claims := signupClaims(t, db)
	input := signupInput(t, claims, "fictional-paused", 173)
	deleteUsernameOnCleanup(t, db, input.Username)
	input.AllowPublic = false
	input.RequireInviteMode = true
	input.InviteHash = seedInvite(t, db, "fictional-paused", nil, 0, time.Hour, false)
	email := Registration{Email: "paused@example.invalid", InviteHash: input.InviteHash, RequireInviteMode: true}
	var before string
	err := db.QueryRowContext(ctx, `SELECT value FROM sesame_feature_flags WHERE key='registration_mode'`).Scan(&before)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if before == "" {
			_, _ = db.ExecContext(ctx, `DELETE FROM sesame_feature_flags WHERE key='registration_mode'`)
		} else {
			_, _ = db.ExecContext(ctx, `UPDATE sesame_feature_flags SET value=$1 WHERE key='registration_mode'`, before)
		}
	})
	for _, mode := range []string{"closed", "public", "invite"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_feature_flags(key,value) VALUES ('registration_mode',$1) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, mode); err != nil {
			t.Fatal(err)
		}
		if mode == "invite" {
			if _, err := store.RegisterWithUsername(ctx, input); err != nil {
				t.Fatalf("resume: %v", err)
			}
			break
		}
		if _, err := store.RegisterWithUsername(ctx, input); !errors.Is(err, ErrRegistrationClosed) {
			t.Fatal("username registration ignored pause")
		}
		if _, err := store.RegisterEligible(ctx, email); !errors.Is(err, ErrRegistrationClosed) {
			t.Fatal("email registration ignored pause")
		}
	}
}
