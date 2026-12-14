package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"usesesame.app/backend/internal/unsubscribe"
)

type fakeUnsubscriber struct {
	mu   sync.Mutex
	urls []string
	err  error
}

func (f *fakeUnsubscriber) Send(_ context.Context, rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, rawURL)
	return f.err
}

func (f *fakeUnsubscriber) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.urls...)
}

func unsubscribeRequest(t *testing.T, handler http.Handler, token, remote, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/mail/unsubscribe", strings.NewReader(body))
	req.RemoteAddr = remote
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Origin", "https://mail.example.invalid")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestMailUnsubscribeNeedsAMailTokenAndAMailbox(t *testing.T) {
	sender := &fakeUnsubscriber{}
	handler, store, _, _ := newMailHTTPTestEnv(t, func(config *Config) { config.MailUnsubscribe = sender })
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "unsubauth")
	cleanupPrefsAccounts(t, store, aliceID)
	mailToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	otherToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-other", "fictional-other-client-secret-12345", "https://other.example.invalid/auth/callback")
	body := `{"url":"https://list.example.test/u?id=1"}`
	remote := prefsClientAddr(t)

	if rec := unsubscribeRequest(t, handler, "", remote, body); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "origin_not_allowed") {
		t.Fatalf("no token from a foreign origin status=%d body=%s", rec.Code, rec.Body.String())
	}
	session := httptest.NewRequest(http.MethodPost, "/v1/mail/unsubscribe", strings.NewReader(body))
	session.RemoteAddr = remote
	session.Header.Set("Content-Type", "application/json")
	session.Header.Set("Origin", "https://account.example.invalid")
	session.Header.Set("X-Sesame-CSRF", aliceCSRF)
	for _, cookie := range aliceCookies {
		session.AddCookie(cookie)
	}
	sessionRec := httptest.NewRecorder()
	handler.ServeHTTP(sessionRec, session)
	if sessionRec.Code != http.StatusNotFound || !strings.Contains(sessionRec.Body.String(), "mail_not_found") {
		t.Fatalf("browser session without a mailbox status=%d body=%s", sessionRec.Code, sessionRec.Body.String())
	}
	for _, token := range []string{"not-a-real-token", otherToken} {
		if rec := unsubscribeRequest(t, handler, token, remote, body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("token status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	if rec := unsubscribeRequest(t, handler, mailToken, remote, body); rec.Code != http.StatusNotFound {
		t.Fatalf("no mailbox status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := sender.sent(); len(got) != 0 {
		t.Fatalf("refused requests sent %v", got)
	}
}

func TestMailUnsubscribeSendsOnlyValidLinksAndHidesFailures(t *testing.T) {
	sender := &fakeUnsubscriber{}
	handler, store, _, _ := newMailHTTPTestEnv(t, func(config *Config) { config.MailUnsubscribe = sender })
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "unsubsend")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "unsub-send")
	remote := prefsClientAddr(t)

	for _, body := range []string{
		`{"url":"http://list.example.test/u"}`,
		`{"url":"https://127.0.0.1/u"}`,
		`{"url":"https://list.example.test:8443/u"}`,
		`{"url":"https://user@list.example.test/u"}`,
		`{"url":"https://localhost/u"}`,
		`{"url":""}`,
		`{"url":"https://list.example.test/u","extra":true}`,
		`{"link":"https://list.example.test/u"}`,
		`not json`,
	} {
		rec := unsubscribeRequest(t, handler, token, remote, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", body, rec.Code, rec.Body.String())
		}
	}
	if got := sender.sent(); len(got) != 0 {
		t.Fatalf("invalid links sent %v", got)
	}

	rec := unsubscribeRequest(t, handler, token, remote, `{"url":"https://list.example.test/u?id=1"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("send status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := sender.sent(); len(got) != 1 || got[0] != "https://list.example.test/u?id=1" {
		t.Fatalf("sent %v", got)
	}

	sender.err = fmt.Errorf("%w: https://list.example.test/u?token=fictional-secret", unsubscribe.ErrRejected)
	rec = unsubscribeRequest(t, handler, token, remote, `{"url":"https://list.example.test/u?token=fictional-secret"}`)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "fictional-secret") {
		t.Fatalf("failure status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMailUnsubscribeHasAnHourlyLimitPerAccount(t *testing.T) {
	sender := &fakeUnsubscriber{}
	handler, store, _, _ := newMailHTTPTestEnv(t, func(config *Config) { config.MailUnsubscribe = sender })
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "unsublimit")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "unsub-limit")
	base := prefsClientAddr(t)
	prefix := base[:strings.LastIndex(base[:strings.LastIndex(base, ":")], ".")]

	for i := 0; i < mailUnsubscribePerHour; i++ {
		remote := fmt.Sprintf("%s.%d:40000", prefix, i+1)
		if rec := unsubscribeRequest(t, handler, token, remote, `{"url":"https://list.example.test/u"}`); rec.Code != http.StatusNoContent {
			t.Fatalf("request %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	rec := unsubscribeRequest(t, handler, token, prefix+".250:40000", `{"url":"https://list.example.test/u"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit status=%d", rec.Code)
	}
	if got := len(sender.sent()); got != mailUnsubscribePerHour {
		t.Fatalf("sent %d", got)
	}
}

func TestMailUnsubscribeIsUnavailableWithoutASender(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "unsubnone")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "unsub-none")
	rec := unsubscribeRequest(t, handler, token, prefsClientAddr(t), `{"url":"https://list.example.test/u"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d", rec.Code)
	}
}
