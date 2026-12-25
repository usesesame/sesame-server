package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	backupPrintA  = "9F6114596CFFFFA1EB91DA41BB762CF9C989DBF2"
	backupPrintB  = "AD26B9A0CE3E6C1D393E8DB2199825E9D4C79D89"
	backupPublicA = `-----BEGIN PGP PUBLIC KEY BLOCK-----

xjMEaywOIBYJKwYBBAHaRw8BAQdA+rV9Yq2LNm1smdGSfZrRsFXVGnHluRyp
BGgNOY8JYDTNHUxlbmEgPGxlbmFAbWFpbC5leGFtcGxlLnRlc3Q+wsATBBMW
CgCFBYJrLA4gAwsJBwkQu3Ys+cmJ2/JFFAAAAAAAHAAgc2FsdEBub3RhdGlv
bnMub3BlbnBncGpzLm9yZ3E6aqbtoaW6WAk+HmPUxosYvooJeZMRqXbAYYjI
RLPNBRUKCA4MBBYAAgECGQECmwMCHgEWIQSfYRRZbP//oeuR2kG7diz5yYnb
8gAAbLYBANyyJRbNky6xCK6XEOMbcjrwLgQn0xvyTp6FMYYpu+VAAQCseVXn
g49jGuQB9vQPPYIeb3Yhe/mrQc8NFRdJAXvJBM44BGssDiASCisGAQQBl1UB
BQEBB0DzuKOUz9nl0zIKBiv1vhjBxEsFIktpOkz3dagu+oDqbwMBCAfCvgQY
FgoAcAWCaywOIAkQu3Ys+cmJ2/JFFAAAAAAAHAAgc2FsdEBub3RhdGlvbnMu
b3BlbnBncGpzLm9yZ4Hu7OCENimWZIyBgeqfvhPRkgr8NjvEaJCiKoJ2xosy
ApsMFiEEn2EUWWz//6HrkdpBu3Ys+cmJ2/IAAPLhAP4/QF+IlF357y4iScW5
5kvHuLDxjNC31UUWFvXqvxNZwgEAiYtR5nOS2EYlFdBhsC3zE5r3VsPGcJwD
Z+LiXwNeTws=
=5kWZ
-----END PGP PUBLIC KEY BLOCK-----`
	backupPublicB = `-----BEGIN PGP PUBLIC KEY BLOCK-----

xjMEaywOIBYJKwYBBAHaRw8BAQdADClJai6i9R9eioSyFLeJ8ViEVioMRz/F
j8zGNZN6AFHNHUxlbmEgPGxlbmFAbWFpbC5leGFtcGxlLnRlc3Q+wsATBBMW
CgCFBYJrLA4gAwsJBwkQGZgl6dTHnYlFFAAAAAAAHAAgc2FsdEBub3RhdGlv
bnMub3BlbnBncGpzLm9yZz8B5vBF/SsMCmaYo8u2Ou22jpFE/G+mv6kAgH+B
hRUbBRUKCA4MBBYAAgECGQECmwMCHgEWIQStJrmgzj5sHTk+jbIZmCXp1Med
iQAATBUA/jFBBiEQidScHmqnR0jLFUayptoDjt/n1Kc08PrJROXUAP4zd19g
IgncqAfdO3/8AzlUOdxKtKjGBd51hwKT4OtQCs44BGssDiASCisGAQQBl1UB
BQEBB0DEwDISWwYSdzRmCO1+WidNZnsCvIbxiYvqxY9jf740aQMBCAfCvgQY
FgoAcAWCaywOIAkQGZgl6dTHnYlFFAAAAAAAHAAgc2FsdEBub3RhdGlvbnMu
b3BlbnBncGpzLm9yZ1C3BzONnHoUwZmMozLeMLyQm7XgmSdx/XWz4c7LnGC2
ApsMFiEErSa5oM4+bB05Po2yGZgl6dTHnYkAAMVmAQCvn+UeedQS0iI+hHSH
/n5hLj3V65gu38wYYfK4lvYSXgEA8fLt8WsUkLEgZjbC5FlN164pNlJlhW86
9dbEeXtXYw8=
=6Rjq
-----END PGP PUBLIC KEY BLOCK-----`
	backupSealed = `-----BEGIN PGP MESSAGE-----

wzcECQTMUMBgndNCl8Nr/fRrftO7AwQQuHX0U3dFMyfk/yJOmb3g9lBkX2bC
6fy5DGyujhMgrU790kUBcdhOBA5FdTI0FukET6rBexwUgSjrP/VW3koG9HDD
UP5WGEiWG71i5leu6BcoK44MMUV9qH/JrchO9xDp4HxttN8Tby4=
=IXds
-----END PGP MESSAGE-----`
	backupWeaklySealed = `-----BEGIN PGP MESSAGE-----

wy4ECQMIH+Fur8qlQELgs2yqZ/Wrdf9Lc300HarqASxH1E4ZetQj0pz+QULG
5t8Z0kUBu72/1SsKtHyCUjv74VcMN83+x0Q1M8TKanrnatXNmHgGQYtLsM3/
OCPbWWVNdPtdIX57s6u/kI2IWPQr2MDTVcpWD1A=
=y+Uk
-----END PGP MESSAGE-----`
)

type keyBackupReply struct {
	Version     int64   `json:"version"`
	Fingerprint *string `json:"fingerprint"`
	Sealed      *string `json:"sealed"`
}

func backupRequest(t *testing.T, handler http.Handler, method, path, token, origin string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, isText := body.(string)
	if !isText && body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		raw = string(encoded)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(raw))
	req.RemoteAddr = prefsClientAddr(t)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func callBackup(t *testing.T, handler http.Handler, method, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return backupRequest(t, handler, method, "/v1/mail/key-backup", token, mailOriginForPins, body)
}

func putBody(version int64, fingerprint, sealed string) map[string]any {
	return map[string]any{"version": version, "fingerprint": fingerprint, "sealed": sealed}
}

func wantBackup(t *testing.T, rec *httptest.ResponseRecorder, version int64, fingerprint string) {
	t.Helper()
	var reply keyBackupReply
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if reply.Version != version {
		t.Fatalf("version=%d, want %d", reply.Version, version)
	}
	if fingerprint == "" {
		if reply.Fingerprint != nil || reply.Sealed != nil {
			t.Fatalf("a backup is still stored: %s", rec.Body.String())
		}
		return
	}
	if reply.Fingerprint == nil || *reply.Fingerprint != fingerprint || reply.Sealed == nil || *reply.Sealed != backupSealed {
		t.Fatalf("backup reply = %s", rec.Body.String())
	}
}

func publishBackupKey(t *testing.T, handler http.Handler, token, armored string) {
	t.Helper()
	rec := backupRequest(t, handler, http.MethodPut, "/v1/mail/pgp-key", token, mailOriginForPins, map[string]any{"publicKey": armored})
	if rec.Code != http.StatusOK {
		t.Fatalf("publish key status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func backupAccount(t *testing.T, name string) (http.Handler, string, string, func(string) int) {
	t.Helper()
	handler, store, _, _ := newMailHTTPTestEnv(t)
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, name)
	cleanupPrefsAccounts(t, store, accountID)
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	mailbox := activateMailboxForPrefs(t, handler, store, accountID, token, name+"-box")
	rows := func(statement string) int {
		t.Helper()
		if statement != "" {
			if _, err := store.DB().ExecContext(context.Background(), statement, accountID); err != nil {
				t.Fatalf("change account: %v", err)
			}
		}
		var count int
		if err := store.DB().QueryRowContext(context.Background(), "SELECT count(*) FROM sesame_mail_key_backups WHERE mailbox_id = $1", mailbox.ID).Scan(&count); err != nil {
			t.Fatalf("count backups: %v", err)
		}
		return count
	}
	return handler, token, accountID, rows
}

func TestMailKeyBackupSavesReadsAndRemovesWithVersionChecks(t *testing.T) {
	handler, token, _, _ := backupAccount(t, "backupver")
	publishBackupKey(t, handler, token, backupPublicA)
	first := callBackup(t, handler, http.MethodGet, token, nil)
	wantBackup(t, first, 0, "")
	if first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control=%q", first.Header().Get("Cache-Control"))
	}
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)
	for _, stale := range []int64{0, 2} {
		if rec := callBackup(t, handler, http.MethodPut, token, putBody(stale, backupPrintA, backupSealed)); rec.Code != http.StatusConflict || errorCode(t, rec) != "mail_key_backup_changed" {
			t.Fatalf("stale save %d = %d %s", stale, rec.Code, rec.Body.String())
		}
	}
	if rec := callBackup(t, handler, http.MethodDelete, token, map[string]any{"version": 2}); rec.Code != http.StatusConflict {
		t.Fatalf("stale removal status=%d", rec.Code)
	}
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 1, backupPrintA)
	wantBackup(t, callBackup(t, handler, http.MethodDelete, token, map[string]any{"version": 1}), 2, "")
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 2, "")
	for _, stale := range []int64{0, 1} {
		if rec := callBackup(t, handler, http.MethodPut, token, putBody(stale, backupPrintA, backupSealed)); rec.Code != http.StatusConflict {
			t.Fatalf("an old version %d matched after removal: %d", stale, rec.Code)
		}
	}
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(2, backupPrintA, backupSealed)), 3, backupPrintA)
}

func TestMailKeyBackupFollowsThePublishedKey(t *testing.T) {
	handler, token, _, _ := backupAccount(t, "backupkey")
	if rec := callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed)); rec.Code != http.StatusConflict || errorCode(t, rec) != "mail_key_backup_other_key" {
		t.Fatalf("backup without a published key = %d %s", rec.Code, rec.Body.String())
	}
	publishBackupKey(t, handler, token, backupPublicA)
	for _, other := range []string{backupPrintB, "", strings.ToLower(backupPrintA)} {
		if rec := callBackup(t, handler, http.MethodPut, token, putBody(0, other, backupSealed)); rec.Code != http.StatusConflict {
			t.Fatalf("backup for %q status=%d", other, rec.Code)
		}
	}
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)
	publishBackupKey(t, handler, token, backupPublicA)
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 1, backupPrintA)
	publishBackupKey(t, handler, token, backupPublicB)
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 2, "")
	publishBackupKey(t, handler, token, backupPublicB)
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(2, backupPrintB, backupSealed)), 3, backupPrintB)
}

func waitForLockedStatement(t *testing.T, db *sql.DB, text string) {
	t.Helper()
	for range 200 {
		var waiting int
		if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%' || $1 || '%' AND pid <> pg_backend_pid()`, text).Scan(&waiting); err != nil {
			t.Fatalf("read waiting statements: %v", err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no statement waited for the mailbox: %s", text)
}

func TestMailKeyBackupWaitsForAKeyChangeInProgress(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "backuprace")
	cleanupPrefsAccounts(t, store, accountID)
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	mailbox := activateMailboxForPrefs(t, handler, store, accountID, token, "backup-race")
	publishBackupKey(t, handler, token, backupPublicA)

	change, err := store.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin key change: %v", err)
	}
	defer change.Rollback()
	if _, err := change.ExecContext(context.Background(), `UPDATE sesame_mail_mailboxes SET pgp_fingerprint = $2 WHERE id = $1`, mailbox.ID, backupPrintB); err != nil {
		t.Fatalf("change key: %v", err)
	}
	saved := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		saved <- callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed))
	}()
	waitForLockedStatement(t, store.DB(), "FROM sesame_mail_mailboxes")
	if err := change.Commit(); err != nil {
		t.Fatalf("commit key change: %v", err)
	}
	if rec := <-saved; rec.Code != http.StatusConflict || errorCode(t, rec) != "mail_key_backup_other_key" {
		t.Fatalf("backup of the replaced key = %d %s", rec.Code, rec.Body.String())
	}
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 0, "")
}

func TestMailKeyChangeAndBackupRemovalHappenTogether(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "backuptx")
	cleanupPrefsAccounts(t, store, accountID)
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	mailbox := activateMailboxForPrefs(t, handler, store, accountID, token, "backup-tx")
	publishBackupKey(t, handler, token, backupPublicA)
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)

	hold, err := store.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin hold: %v", err)
	}
	defer hold.Rollback()
	if _, err := hold.ExecContext(context.Background(), `SELECT 1 FROM sesame_mail_key_backups WHERE mailbox_id = $1 FOR UPDATE`, mailbox.ID); err != nil {
		t.Fatalf("hold backup: %v", err)
	}
	published := make(chan int, 1)
	go func() {
		published <- backupRequest(t, handler, http.MethodPut, "/v1/mail/pgp-key", token, mailOriginForPins, map[string]any{"publicKey": backupPublicB}).Code
	}()
	waitForLockedStatement(t, store.DB(), "UPDATE sesame_mail_key_backups")
	var current string
	if err := store.DB().QueryRowContext(context.Background(), `SELECT pgp_fingerprint FROM sesame_mail_mailboxes WHERE id = $1`, mailbox.ID).Scan(&current); err != nil {
		t.Fatalf("read published key: %v", err)
	}
	if current != backupPrintA {
		t.Fatal("the new key was published before the old backup was removed")
	}
	if err := hold.Rollback(); err != nil {
		t.Fatalf("release backup: %v", err)
	}
	if code := <-published; code != http.StatusOK {
		t.Fatalf("publish status=%d", code)
	}
	wantBackup(t, callBackup(t, handler, http.MethodGet, token, nil), 2, "")
}

func TestMailKeyBackupAllowsOneWriterPerVersion(t *testing.T) {
	handler, token, _, _ := backupAccount(t, "backupone")
	publishBackupKey(t, handler, token, backupPublicA)
	for _, version := range []int64{0, 1} {
		codes := make(chan int, 6)
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes <- callBackup(t, handler, http.MethodPut, token, putBody(version, backupPrintA, backupSealed)).Code
			}()
		}
		wg.Wait()
		close(codes)
		saved := 0
		for code := range codes {
			if code == http.StatusOK {
				saved++
			} else if code != http.StatusConflict {
				t.Fatalf("concurrent save status=%d", code)
			}
		}
		if saved != 1 {
			t.Fatalf("version %d was written %d times", version, saved)
		}
	}
}

func TestMailKeyBackupRefusesAnythingNotLockedAsRequired(t *testing.T) {
	handler, token, _, rows := backupAccount(t, "backupbad")
	publishBackupKey(t, handler, token, backupPublicA)
	for name, item := range map[string]struct {
		body any
		code string
	}{
		"bare private key":  {putBody(0, backupPrintA, strings.ReplaceAll(backupSealed, "PGP MESSAGE", "PGP PRIVATE KEY BLOCK")), "mail_key_backup_invalid"},
		"public key":        {putBody(0, backupPrintA, backupPublicA), "mail_key_backup_invalid"},
		"for a public key":  {putBody(0, backupPrintA, keyPinsSealedFixture), "mail_key_backup_invalid"},
		"weaker derivation": {putBody(0, backupPrintA, backupWeaklySealed), "mail_key_backup_invalid"},
		"plain text":        {putBody(0, backupPrintA, "fictional"), "mail_key_backup_invalid"},
		"negative version":  {putBody(-1, backupPrintA, backupSealed), "invalid_mail_request"},
		"missing version":   {map[string]any{"fingerprint": backupPrintA, "sealed": backupSealed}, "invalid_mail_request"},
		"missing print":     {map[string]any{"version": 0, "sealed": backupSealed}, "invalid_mail_request"},
		"missing sealed":    {map[string]any{"version": 0, "fingerprint": backupPrintA}, "invalid_mail_request"},
		"unknown field":     {map[string]any{"version": 0, "fingerprint": backupPrintA, "sealed": backupSealed, "passphrase": "fictional"}, "invalid_mail_request"},
		"oversized":         {putBody(0, backupPrintA, strings.Repeat("a", 300*1024)), "invalid_mail_request"},
	} {
		if rec := callBackup(t, handler, http.MethodPut, token, item.body); rec.Code != http.StatusBadRequest || errorCode(t, rec) != item.code {
			t.Fatalf("%s = %d %s, want %s", name, rec.Code, rec.Body.String(), item.code)
		}
	}
	for _, body := range []any{"{}", map[string]any{"version": 0}, "null"} {
		if rec := callBackup(t, handler, http.MethodDelete, token, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("removal with %v status=%d", body, rec.Code)
		}
	}
	if count := rows(""); count != 0 {
		t.Fatalf("refused requests left %d rows", count)
	}
}

func TestMailKeyBackupStaysWithItsAccount(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "backupali")
	bobID, _, bobCookies, bobCSRF := seedSessionCookies(t, handler, store, "backupbob")
	cleanupPrefsAccounts(t, store, aliceID, bobID)
	alice := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	bob := mintOIDCAccessTokenForClient(t, handler, bobCookies, bobCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	other := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-other", "fictional-other-client-secret-12345", "https://other.example.invalid/auth/callback")
	bodies := map[string]any{http.MethodGet: nil, http.MethodPut: putBody(1, backupPrintA, backupSealed), http.MethodDelete: map[string]any{"version": 1}}
	for method, body := range bodies {
		if rec := callBackup(t, handler, method, bob, body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s without a mailbox status=%d", method, rec.Code)
		}
	}
	activateMailboxForPrefs(t, handler, store, aliceID, alice, "backup-ali")
	activateMailboxForPrefs(t, handler, store, bobID, bob, "backup-bob")
	publishBackupKey(t, handler, alice, backupPublicA)
	wantBackup(t, callBackup(t, handler, http.MethodPut, alice, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)
	for method, body := range bodies {
		if rec := callBackup(t, handler, method, other, body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s with another client token status=%d", method, rec.Code)
		}
		if rec := callBackup(t, handler, method, "", body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s without a token status=%d", method, rec.Code)
		}
		if rec := backupRequest(t, handler, method, "/v1/mail/key-backup", alice, "https://evil.example.invalid", body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s from another origin status=%d", method, rec.Code)
		}
	}
	wantBackup(t, callBackup(t, handler, http.MethodGet, bob, nil), 0, "")
	if rec := callBackup(t, handler, http.MethodDelete, bob, map[string]any{"version": 1}); rec.Code != http.StatusConflict {
		t.Fatalf("bob removed something: %d", rec.Code)
	}
	wantBackup(t, callBackup(t, handler, http.MethodGet, alice, nil), 1, backupPrintA)
}

func TestMailKeyBackupIsDeletedWithTheAccount(t *testing.T) {
	handler, token, _, rows := backupAccount(t, "backupgone")
	publishBackupKey(t, handler, token, backupPublicA)
	wantBackup(t, callBackup(t, handler, http.MethodPut, token, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)
	if count := rows("DELETE FROM sesame_accounts WHERE id = $1"); count != 0 {
		t.Fatalf("%d backups left after account deletion", count)
	}
}
