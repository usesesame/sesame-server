package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"usesesame.app/backend/internal/accounts"
)

const (
	canaryEmail       = "canary-owner-7f3a@example.invalid"
	canaryPassword    = "canary-password-correct-horse-91c2"
	canaryNewPassword = "canary-new-password-staple-4d8e"
	canarySession     = "canary-session-token-b62f0e19d4a7"
	canaryCSRF        = "canary-csrf-token-0a9c5e"
	canaryQueryValue  = "canary-query-value-e41b"
	canaryRequestID   = "fictional-outage-request-0001"
)

func canaryDriverError() error {
	return fmt.Errorf("account lookup for %s with session %s: %w", canaryEmail, canarySession, &pgconn.PgError{
		Severity: "FATAL",
		Code:     "57P01",
		Message:  "terminating connection while running SELECT id FROM sesame_accounts WHERE email = '" + canaryEmail + "'",
		Detail:   "Key (email)=(" + canaryEmail + ") and value " + canaryQueryValue,
	})
}

func canarySecrets() []string {
	return []string{canaryEmail, canaryPassword, canaryNewPassword, canarySession, canaryCSRF, canaryQueryValue, "terminating connection", "SELECT", "Key (email)"}
}

type canaryOutageStore struct {
	accounts.Store
	accounts.AccountSecurityStore
	findErr    error
	sessionErr error
}

func (s *canaryOutageStore) FindByEmail(context.Context, string) (accounts.User, string, error) {
	return accounts.User{}, "", s.findErr
}

func (s *canaryOutageStore) FindByID(context.Context, string) (accounts.User, string, error) {
	return accounts.User{}, "", s.findErr
}

func (s *canaryOutageStore) SessionForToken(context.Context, []byte) (accounts.User, accounts.SessionInfo, error) {
	if s.sessionErr != nil {
		return accounts.User{}, accounts.SessionInfo{}, s.sessionErr
	}
	return accounts.User{ID: "acct-canary", Email: canaryEmail, EmailVerified: true}, accounts.SessionInfo{AuthenticatedAt: time.Now()}, nil
}

type canaryPlainSessionStore struct {
	accounts.Store
}

func (canaryPlainSessionStore) UserBySession(context.Context, []byte) (accounts.User, error) {
	return accounts.User{}, canaryDriverError()
}

func canaryWebRequest(method, path, body string) *http.Request {
	request := httptest.NewRequest(method, path+"?email="+canaryEmail, strings.NewReader(body))
	request.RemoteAddr = "198.51.100.40:40000"
	request.Header.Set("Origin", "https://account.example.invalid")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Sesame-CSRF", canaryCSRF)
	request.Header.Set(requestIDHeader, canaryRequestID)
	request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: canaryCSRF})
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: canarySession})
	return request
}

func lookupFailureLines(t *testing.T, logged string) []string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(logged, "\n") {
		if strings.Contains(line, `msg="Sesame account lookup failed"`) {
			lines = append(lines, line)
		}
	}
	return lines
}

func assertCanaryLookupLog(t *testing.T, name, route, class, logged string) {
	t.Helper()
	for _, secret := range canarySecrets() {
		if strings.Contains(logged, secret) {
			t.Fatalf("%s logged %q:\n%s", name, secret, logged)
		}
	}
	lines := lookupFailureLines(t, logged)
	if len(lines) != 1 {
		t.Fatalf("%s wrote %d lookup failure lines, want 1:\n%s", name, len(lines), logged)
	}
	for _, want := range []string{"level=ERROR", `route="` + route + `"`, "requestId=" + canaryRequestID, "errorClass=" + class} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("%s lookup failure line lacks %q:\n%s", name, want, lines[0])
		}
	}
}

func TestLookupOutagesLogTheCauseWithoutRequestSecrets(t *testing.T) {
	cases := []struct {
		name  string
		store func() accounts.Store
		route string
		body  string
	}{
		{"sign-in", func() accounts.Store { return &canaryOutageStore{findErr: canaryDriverError()} }, "POST /v1/auth/login",
			`{"email":"` + canaryEmail + `","password":"` + canaryPassword + `"}`},
		{"session check", func() accounts.Store { return &canaryOutageStore{sessionErr: canaryDriverError()} }, "GET /v1/auth/me", ""},
		{"session check with a plain session store", func() accounts.Store { return canaryPlainSessionStore{} }, "GET /v1/auth/me", ""},
		{"session check before reauthentication", func() accounts.Store { return &canaryOutageStore{sessionErr: canaryDriverError()} }, "POST /v1/account/reauthenticate",
			`{"password":"` + canaryPassword + `"}`},
		{"reauthentication", func() accounts.Store { return &canaryOutageStore{findErr: canaryDriverError()} }, "POST /v1/account/reauthenticate",
			`{"password":"` + canaryPassword + `"}`},
		{"password change", func() accounts.Store { return &canaryOutageStore{findErr: canaryDriverError()} }, "POST /v1/account/password",
			`{"currentPassword":"` + canaryPassword + `","newPassword":"` + canaryNewPassword + `"}`},
		{"account deletion", func() accounts.Store { return &canaryOutageStore{findErr: canaryDriverError()} }, "POST /v1/account/delete",
			`{"password":"` + canaryPassword + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			countPasswordWork(t)
			output := captureDefaultLog(t)
			handler := New(Config{AllowedOrigin: "https://account.example.invalid", Accounts: tc.store()})
			method, path, _ := strings.Cut(tc.route, " ")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, canaryWebRequest(method, path, tc.body))
			assertLookupUnavailable(t, tc.name, response)
			if response.Header().Get(requestIDHeader) != canaryRequestID {
				t.Fatalf("%s answered with request id %q", tc.name, response.Header().Get(requestIDHeader))
			}
			assertCanaryLookupLog(t, tc.name, tc.route, "sqlstate_57P01", output.String())
		})
	}
}

func TestPasskeyLookupOutagesLogTheCauseWithoutRequestSecrets(t *testing.T) {
	for _, call := range []int{1, 2} {
		t.Run(fmt.Sprintf("lookup %d", call), func(t *testing.T) {
			c := newPasskeyTestClient(t)
			c.begin(false)
			c.store.findErr, c.store.findErrOnCall = canaryDriverError(), call
			c.cookies[sessionCookieName] = &http.Cookie{Name: sessionCookieName, Value: canarySession}
			output := captureDefaultLog(t)
			request := httptest.NewRequest(http.MethodPost, "/v1/auth/passkey/login/finish?email="+canaryEmail, bytes.NewReader(c.body(false, 5, passkeyTestOrigin, false)))
			request.RemoteAddr = c.peer
			request.Header.Set("Origin", passkeyTestOrigin)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Sesame-CSRF", canaryCSRF)
			request.Header.Set(requestIDHeader, canaryRequestID)
			request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: canaryCSRF})
			for _, cookie := range c.cookies {
				request.AddCookie(cookie)
			}
			response := httptest.NewRecorder()
			c.handler.ServeHTTP(response, request)
			if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "service_unavailable" {
				t.Fatalf("passkey lookup %d outage = %d %s", call, response.Code, response.Body.String())
			}
			assertCanaryLookupLog(t, fmt.Sprintf("passkey lookup %d", call), "POST /v1/auth/passkey/login/finish", "sqlstate_57P01", output.String())
		})
	}
}

func TestLookupOutageLineNamesTheRouteAndRequestID(t *testing.T) {
	logs := captureRequestLogs(t)
	handler := New(Config{AllowedOrigin: "https://account.example.invalid", Accounts: &canaryOutageStore{sessionErr: errFictionalStoreOutage}})
	request := httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
	request.Header.Set("Origin", "https://account.example.invalid")
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "fictional-session"})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	assertLookupUnavailable(t, "session check", response)

	id := response.Header().Get(requestIDHeader)
	lines := logs()
	if len(lines) != 2 {
		t.Fatalf("log lines = %v, want the lookup failure and the request line", lines)
	}
	failure := lines[0]
	if failure["msg"] != "Sesame account lookup failed" || failure["level"] != "ERROR" {
		t.Fatalf("first line = %v, want the lookup failure at ERROR", failure)
	}
	if !validRequestID(id) || failure["requestId"] != id || lines[1]["requestId"] != id {
		t.Fatalf("lines %v do not carry the generated request id %q", lines, id)
	}
	if failure["route"] != "GET /v1/auth/me" || failure["route"] != lines[1]["route"] {
		t.Fatalf("lookup failure route = %v, request line route = %v, want GET /v1/auth/me in both", failure["route"], lines[1]["route"])
	}
	if failure["errorClass"] != "*errors.errorString" {
		t.Fatalf("errorClass = %v, want the type of the store error", failure["errorClass"])
	}
}

type fictionalWrappedOutage struct{ detail string }

func (e fictionalWrappedOutage) Error() string { return e.detail }

func TestLookupErrorClassKeepsOnlyTheKindOfFailure(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, "none"},
		{context.DeadlineExceeded, "deadline_exceeded"},
		{fmt.Errorf("query %s: %w", canaryEmail, context.DeadlineExceeded), "deadline_exceeded"},
		{fmt.Errorf("query %s: %w", canaryEmail, context.Canceled), "canceled"},
		{canaryDriverError(), "sqlstate_57P01"},
		{&pgconn.PgError{Code: "08006", Message: canaryQueryValue}, "sqlstate_08006"},
		{errors.New(canaryEmail), "*errors.errorString"},
		{fmt.Errorf("lookup %s: %w", canaryEmail, fictionalWrappedOutage{detail: canaryPassword}), "httpapi.fictionalWrappedOutage"},
		{errors.Join(errors.New(canaryEmail), errors.New(canaryPassword)), "*errors.joinError"},
	}
	for _, tc := range cases {
		got := lookupErrorClass(tc.err)
		if got != tc.want {
			t.Fatalf("lookupErrorClass(%v) = %q, want %q", tc.err, got, tc.want)
		}
		for _, secret := range canarySecrets() {
			if strings.Contains(got, secret) {
				t.Fatalf("lookupErrorClass(%v) = %q repeats %q", tc.err, got, secret)
			}
		}
	}
}
