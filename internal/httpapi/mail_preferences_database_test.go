package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
)

const (
	prefsMailClientSecret = "fictional-mail-client-secret-12345"
	prefsMailRedirect     = "https://mail.example.invalid/auth/callback"
)

var prefsClientAddrs sync.Map

func prefsClientAddr(t *testing.T) string {
	if addr, ok := prefsClientAddrs.Load(t.Name()); ok {
		return addr.(string)
	}
	raw := make([]byte, 3)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	addr := fmt.Sprintf("10.%d.%d.%d:40000", raw[0], raw[1], raw[2])
	prefsClientAddrs.Store(t.Name(), addr)
	return addr
}

func prefsRequest(t *testing.T, handler http.Handler, method, token, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, "/v1/mail/preferences", reader)
	req.RemoteAddr = prefsClientAddr(t)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Origin", "https://mail.example.invalid")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodePrefs(t *testing.T, rec *httptest.ResponseRecorder) maildir.Preferences {
	t.Helper()
	var prefs maildir.Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &prefs); err != nil {
		t.Fatalf("decode preferences: %v body=%s", err, rec.Body.String())
	}
	return prefs
}

func activateMailboxForPrefs(t *testing.T, handler http.Handler, store *accounts.PostgresStore, accountID, token, localPart string) maildir.Mailbox {
	t.Helper()
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET username = $2 WHERE id = $1`, accountID, localPart); err != nil {
		t.Fatalf("name the account: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/mail/mailbox", strings.NewReader(`{"localPart":"`+localPart+`"}`))
	req.RemoteAddr = prefsClientAddr(t)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://mail.example.invalid")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("activate status=%d body=%s", rec.Code, rec.Body.String())
	}
	var mb maildir.Mailbox
	if err := json.Unmarshal(rec.Body.Bytes(), &mb); err != nil {
		t.Fatalf("decode mailbox: %v", err)
	}
	return mb
}

func cleanupPrefsAccounts(t *testing.T, store *accounts.PostgresStore, ids ...string) {
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id)
		}
	})
}

func TestMailPreferencesRequireAValidMailToken(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "prefsauth")
	cleanupPrefsAccounts(t, store, aliceID)
	mailToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	otherToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-other", "fictional-other-client-secret-12345", "https://other.example.invalid/auth/callback")
	activateMailboxForPrefs(t, handler, store, aliceID, mailToken, "prefs-auth")

	body := `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`
	for name, token := range map[string]string{
		"no token":     "",
		"garbage":      "not-a-real-token",
		"other client": otherToken,
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			rec := prefsRequest(t, handler, method, token, "application/json", body)
			if name == "no token" {
				if rec.Code == http.StatusOK {
					t.Fatalf("%s %s status=200, want refusal", name, method)
				}
				continue
			}
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s status=%d, want 401 body=%s", name, method, rec.Code, rec.Body.String())
			}
		}
	}

	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_oidc_access_tokens SET expires_at = NOW() - INTERVAL '1 minute' WHERE account_id = $1`, aliceID); err != nil {
		t.Fatalf("expire tokens: %v", err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if rec := prefsRequest(t, handler, method, mailToken, "application/json", body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("expired token %s status=%d, want 401", method, rec.Code)
		}
	}

	var rows int
	if err := store.DB().QueryRowContext(context.Background(), `
		SELECT count(*) FROM sesame_mail_preferences p
		JOIN sesame_mail_mailboxes mb ON mb.id = p.mailbox_id
		WHERE mb.account_id = $1`, aliceID).Scan(&rows); err != nil {
		t.Fatalf("count preferences: %v", err)
	}
	if rows != 0 {
		t.Fatalf("refused requests stored %d preference rows", rows)
	}
}

func TestMailPreferencesNeedAMailboxAndAnActiveAccount(t *testing.T) {
	handler, store, _, mailSvc := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "prefsnomb")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)

	body := `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`
	if rec := prefsRequest(t, handler, http.MethodGet, token, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET without mailbox status=%d, want 404", rec.Code)
	}
	if rec := prefsRequest(t, handler, http.MethodPut, token, "application/json", body); rec.Code != http.StatusNotFound {
		t.Fatalf("PUT without mailbox status=%d, want 404", rec.Code)
	}

	activateMailboxForPrefs(t, handler, store, aliceID, token, "prefs-nomb")
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, aliceID); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		rec := prefsRequest(t, handler, method, token, "application/json", body)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusLocked {
			t.Fatalf("suspended %s status=%d, want 401 or 423 body=%s", method, rec.Code, rec.Body.String())
		}
	}
	ctx := context.Background()
	if _, err := mailSvc.GetPreferences(ctx, aliceID); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended GetPreferences err=%v", err)
	}
	if _, err := mailSvc.UpdatePreferences(ctx, aliceID, maildir.Preferences{RemoteImages: "never", ComposeMode: "docked", UndoSendSeconds: 10, Version: 0}); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended UpdatePreferences err=%v", err)
	}
	rec := httptest.NewRecorder()
	writeMailDirError(rec, maildir.ErrAccountSuspended)
	if rec.Code != http.StatusLocked {
		t.Fatalf("suspended maps to %d, want 423", rec.Code)
	}
}

func TestMailPreferencesSaveWithVersionChecks(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "prefsver")
	bobID, _, bobCookies, bobCSRF := seedSessionCookies(t, handler, store, "prefsbob")
	cleanupPrefsAccounts(t, store, aliceID, bobID)
	alice := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	bob := mintOIDCAccessTokenForClient(t, handler, bobCookies, bobCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	mb := activateMailboxForPrefs(t, handler, store, aliceID, alice, "prefs-alice")
	activateMailboxForPrefs(t, handler, store, bobID, bob, "prefs-bob")

	rec := prefsRequest(t, handler, http.MethodGet, alice, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET defaults status=%d", rec.Code)
	}
	if got := decodePrefs(t, rec); got != maildir.DefaultPreferences() {
		t.Fatalf("defaults = %+v", got)
	}

	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("first save status=%d body=%s", rec.Code, rec.Body.String())
	}
	first := decodePrefs(t, rec)
	if first != (maildir.Preferences{RemoteImages: "never", SummaryCards: false, ComposeMode: "docked", UndoSendSeconds: 10, Version: 1}) {
		t.Fatalf("first save = %+v", first)
	}

	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"ask","summaryCards":true,"composeMode":"docked","undoSendSeconds":10,"version":0}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "mail_preferences_changed") {
		t.Fatalf("second first-save status=%d body=%s, want 409", rec.Code, rec.Body.String())
	}

	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"ask","summaryCards":false,"composeMode":"expanded","undoSendSeconds":30,"version":1}`)
	if rec.Code != http.StatusOK || decodePrefs(t, rec).Version != 2 {
		t.Fatalf("tab one save status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"composeMode":"docked","undoSendSeconds":10,"version":1}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale tab save status=%d, want 409", rec.Code)
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"composeMode":"docked","undoSendSeconds":10,"version":99}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("future version status=%d, want 409", rec.Code)
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"composeMode":"docked","undoSendSeconds":10,"version":-1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative version status=%d, want 400", rec.Code)
	}

	want := maildir.Preferences{RemoteImages: "ask", SummaryCards: false, ComposeMode: "expanded", UndoSendSeconds: 30, Version: 2}
	if got := decodePrefs(t, prefsRequest(t, handler, http.MethodGet, alice, "", "")); got != want {
		t.Fatalf("after refused saves = %+v, want %+v", got, want)
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"version":2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save without compose fields status=%d body=%s", rec.Code, rec.Body.String())
	}
	older := maildir.Preferences{RemoteImages: "never", SummaryCards: true, ComposeMode: "expanded", UndoSendSeconds: 30, Version: 3}
	if got := decodePrefs(t, rec); got != older {
		t.Fatalf("save without compose fields = %+v, want %+v", got, older)
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"undoSendSeconds":0,"version":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save with one compose field status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := decodePrefs(t, rec); got.ComposeMode != "expanded" || got.UndoSendSeconds != 0 || got.Version != 4 {
		t.Fatalf("save with one compose field = %+v", got)
	}
	rec = prefsRequest(t, handler, http.MethodPut, alice, "application/json", `{"remoteImages":"never","summaryCards":true,"version":3}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale save without compose fields status=%d, want 409", rec.Code)
	}

	if got := decodePrefs(t, prefsRequest(t, handler, http.MethodGet, bob, "", "")); got != maildir.DefaultPreferences() {
		t.Fatalf("bob sees %+v, want his own defaults", got)
	}

	if _, err := store.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_mailboxes WHERE id = $1`, mb.ID); err != nil {
		t.Fatalf("delete mailbox: %v", err)
	}
	var rows int
	if err := store.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM sesame_mail_preferences WHERE mailbox_id = $1`, mb.ID).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Fatalf("preferences row outlived its mailbox")
	}
}

func TestMailPreferencesRefuseMalformedBodies(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "prefsbody")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "prefs-body")

	cases := map[string]struct {
		contentType string
		body        string
		status      int
	}{
		"unknown field":            {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0,"theme":"dark"}`, http.StatusBadRequest},
		"value not allowed":        {"application/json", `{"remoteImages":"always","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"wrong type":               {"application/json", `{"remoteImages":"never","summaryCards":"no","composeMode":"docked","undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"version as string":        {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":"0"}`, http.StatusBadRequest},
		"missing field":            {"application/json", `{"remoteImages":"never","version":0}`, http.StatusBadRequest},
		"null field":               {"application/json", `{"remoteImages":null,"summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"two documents":            {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}{}`, http.StatusBadRequest},
		"not an object":            {"application/json", `["never"]`, http.StatusBadRequest},
		"over the limit":           {"application/json", `{"remoteImages":"never",` + strings.Repeat(" ", 2048) + `"summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"not json":                 {"text/plain", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`, http.StatusUnsupportedMediaType},
		"empty":                    {"application/json", ``, http.StatusBadRequest},
		"compose mode not allowed": {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"floating","undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"undo not allowed":         {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":7,"version":0}`, http.StatusBadRequest},
		"undo negative":            {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":-5,"version":0}`, http.StatusBadRequest},
		"undo as string":           {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":"10","version":0}`, http.StatusBadRequest},
		"undo fraction":            {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10.5,"version":0}`, http.StatusBadRequest},
		"compose mode null":        {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":null,"undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"compose mode as number":   {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":1,"undoSendSeconds":10,"version":0}`, http.StatusBadRequest},
		"undo null":                {"application/json", `{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":null,"version":0}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		rec := prefsRequest(t, handler, http.MethodPut, token, tc.contentType, tc.body)
		if rec.Code != tc.status {
			t.Fatalf("%s status=%d, want %d body=%s", name, rec.Code, tc.status, rec.Body.String())
		}
	}
	if got := decodePrefs(t, prefsRequest(t, handler, http.MethodGet, token, "", "")); got != maildir.DefaultPreferences() {
		t.Fatalf("malformed bodies changed preferences to %+v", got)
	}
}

func TestMailPreferencesOverABrowserSessionNeedTheCSRFHeader(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "prefscookie")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "prefs-cookie")

	put := func(csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/v1/mail/preferences", strings.NewReader(`{"remoteImages":"never","summaryCards":false,"composeMode":"docked","undoSendSeconds":10,"version":0}`))
		req.RemoteAddr = prefsClientAddr(t)
		req.Header.Set("Origin", "https://account.example.invalid")
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set("X-Sesame-CSRF", csrf)
		}
		for _, cookie := range aliceCookies {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := put(""); rec.Code == http.StatusOK {
		t.Fatalf("cookie PUT without CSRF header was accepted")
	}
	if rec := put("not-the-token"); rec.Code == http.StatusOK {
		t.Fatalf("cookie PUT with a wrong CSRF header was accepted")
	}
	if got := decodePrefs(t, prefsRequest(t, handler, http.MethodGet, token, "", "")); got != maildir.DefaultPreferences() {
		t.Fatalf("refused cookie PUTs changed preferences to %+v", got)
	}
	rec := put(aliceCSRF)
	if rec.Code != http.StatusOK || decodePrefs(t, rec).Version != 1 {
		t.Fatalf("cookie PUT with CSRF status=%d body=%s", rec.Code, rec.Body.String())
	}
}
