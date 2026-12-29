package httpapi

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const lookupUnavailableMessage = "Sesame cannot check that right now. Try again shortly."

type lookupOutageStore struct {
	accounts.Store
	accounts.AccountSecurityStore
	findErr    error
	sessionErr error
	finds      int
	sessions   int
}

func (s *lookupOutageStore) FindByEmail(context.Context, string) (accounts.User, string, error) {
	s.finds++
	return accounts.User{}, "", s.findErr
}

func (s *lookupOutageStore) FindByID(context.Context, string) (accounts.User, string, error) {
	s.finds++
	return accounts.User{}, "", s.findErr
}

func (s *lookupOutageStore) SessionForToken(context.Context, []byte) (accounts.User, accounts.SessionInfo, error) {
	if s.sessionErr != nil {
		return accounts.User{}, accounts.SessionInfo{}, s.sessionErr
	}
	return accounts.User{ID: "acct-outage", Email: "outage@example.invalid", EmailVerified: true}, accounts.SessionInfo{AuthenticatedAt: time.Now()}, nil
}

func (s *lookupOutageStore) CreateSession(context.Context, string, int64, []byte, time.Time, string) error {
	s.sessions++
	return nil
}

type plainSessionStore struct {
	accounts.Store
	sessionErr error
}

func (s *plainSessionStore) UserBySession(context.Context, []byte) (accounts.User, error) {
	return accounts.User{}, s.sessionErr
}

type failingRateLimitStore struct {
	accounts.Store
}

func (failingRateLimitStore) ConsumeRateLimit(context.Context, string, int, time.Duration) (bool, time.Duration, error) {
	return false, 0, errFictionalStoreOutage
}

func newLookupTestAPI(store accounts.Store) *api {
	return &api{
		config: Config{Accounts: store, AllowedOrigin: "https://account.example.invalid", SessionDuration: time.Hour, RecentAuthDuration: time.Hour, AdminIPPepper: "fictional-pepper"},
		limits: &authLimiter{attempts: map[string]*limitEntry{}, recency: list.New()},
	}
}

type passwordWorkCalls struct {
	verifies int
	dummies  int
}

func countPasswordWork(t *testing.T) *passwordWorkCalls {
	t.Helper()
	calls := &passwordWorkCalls{}
	verify, dummy := verifyPasswordWork, dummyPasswordWork
	verifyPasswordWork = func(context.Context, string, string) (bool, error) {
		calls.verifies++
		return false, nil
	}
	dummyPasswordWork = func(context.Context) error {
		calls.dummies++
		return nil
	}
	t.Cleanup(func() { verifyPasswordWork, dummyPasswordWork = verify, dummy })
	return calls
}

func errorMessage(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", response.Body.String(), err)
	}
	return payload.Error.Message
}

func assertLookupUnavailable(t *testing.T, name string, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "service_unavailable" || errorMessage(t, response) != lookupUnavailableMessage || response.Header().Get("Retry-After") == "" {
		t.Fatalf("%s = %d %s retry %q, want 503 service_unavailable with Retry-After", name, response.Code, response.Body.String(), response.Header().Get("Retry-After"))
	}
	if cookies := response.Header().Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("%s changed cookies during an outage: %q", name, cookies)
	}
}

func clearedSessionCookie(response *httptest.ResponseRecorder) bool {
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == sessionCookieName && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

func TestSignInDuringAnOutageIsNotAWrongPassword(t *testing.T) {
	calls := countPasswordWork(t)
	store := &lookupOutageStore{findErr: errFictionalStoreOutage}
	service := newLookupTestAPI(store)
	var answers []string
	for _, email := range []string{"registered@example.invalid", "unregistered@example.invalid"} {
		request := jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"`+email+`","password":"fictional password"}`)
		response := httptest.NewRecorder()
		service.login(response, request)
		assertLookupUnavailable(t, "sign-in for "+email, response)
		answers = append(answers, fmt.Sprintf("%d %s %s", response.Code, response.Header().Get("Retry-After"), response.Body.String()))
		client := service.clientLimitKey(request)
		for _, key := range []string{
			clientBudgetKey("login", client, service.config.AdminIPPepper),
			identityBudgetKey("login-client", email+"\x00"+client, service.config.AdminIPPepper),
			identityBudgetKey("login", email, service.config.AdminIPPepper),
		} {
			entry := service.limits.attempts[key]
			if key == clientBudgetKey("login", client, service.config.AdminIPPepper) {
				if entry == nil || len(entry.attempts) != len(answers) {
					t.Fatalf("the client sign-in limit was not spent for %s", email)
				}
				continue
			}
			if entry == nil || len(entry.attempts) != 1 {
				t.Fatalf("the identity limit %q was not spent for %s", key, email)
			}
		}
	}
	if answers[0] != answers[1] {
		t.Fatalf("an outage answers differently for a registered and an unregistered email:\n%s\n%s", answers[0], answers[1])
	}
	if store.sessions != 0 || calls.verifies != 0 {
		t.Fatalf("an outage created %d sessions and ran %d password checks", store.sessions, calls.verifies)
	}
}

func TestSignInForAnUnknownEmailStillLooksLikeAWrongPassword(t *testing.T) {
	calls := countPasswordWork(t)
	store := &lookupOutageStore{findErr: accounts.ErrNotFound}
	service := newLookupTestAPI(store)
	response := httptest.NewRecorder()
	service.login(response, jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"unregistered@example.invalid","password":"fictional password"}`))
	if response.Code != http.StatusUnauthorized || errorCode(t, response) != "invalid_credentials" || response.Header().Get("Retry-After") != "" {
		t.Fatalf("unknown email = %d %s", response.Code, response.Body.String())
	}
	if calls.dummies != 1 {
		t.Fatalf("an unknown email ran %d dummy password checks, want 1", calls.dummies)
	}
}

func TestOutageRateLimitsRunBeforeTheLookup(t *testing.T) {
	countPasswordWork(t)
	store := &lookupOutageStore{findErr: errFictionalStoreOutage}
	service := newLookupTestAPI(store)
	for attempt := 0; attempt < 8; attempt++ {
		response := httptest.NewRecorder()
		service.login(response, jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"registered@example.invalid","password":"fictional password"}`))
		assertLookupUnavailable(t, "sign-in during an outage", response)
	}
	lookups := store.finds
	response := httptest.NewRecorder()
	service.login(response, jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"registered@example.invalid","password":"fictional password"}`))
	if response.Code != http.StatusTooManyRequests || store.finds != lookups {
		t.Fatalf("ninth sign-in during an outage = %d after %d lookups, want 429 with no new lookup", response.Code, store.finds-lookups)
	}
}

func TestSessionCheckKeepsTheCookieDuringAnOutage(t *testing.T) {
	cases := []struct {
		name    string
		store   func(error) accounts.Store
		handler func(*api) http.HandlerFunc
		request func() *http.Request
	}{
		{"account summary with session security", func(err error) accounts.Store { return &lookupOutageStore{sessionErr: err} }, func(a *api) http.HandlerFunc { return a.me }, func() *http.Request { return jsonRequest(http.MethodGet, "/v1/auth/me", "") }},
		{"account summary with a plain session store", func(err error) accounts.Store { return &plainSessionStore{sessionErr: err} }, func(a *api) http.HandlerFunc { return a.me }, func() *http.Request { return jsonRequest(http.MethodGet, "/v1/auth/me", "") }},
		{"reauthentication", func(err error) accounts.Store { return &lookupOutageStore{sessionErr: err} }, func(a *api) http.HandlerFunc { return a.reauthenticate }, func() *http.Request {
			return jsonRequest(http.MethodPost, "/v1/account/reauthenticate", `{"password":"fictional password"}`)
		}},
	}
	for _, tc := range cases {
		response := httptest.NewRecorder()
		tc.handler(newLookupTestAPI(tc.store(errFictionalStoreOutage)))(response, tc.request())
		assertLookupUnavailable(t, tc.name, response)

		response = httptest.NewRecorder()
		tc.handler(newLookupTestAPI(tc.store(accounts.ErrNotFound)))(response, tc.request())
		if response.Code != http.StatusUnauthorized || errorCode(t, response) != "session_expired" || !clearedSessionCookie(response) {
			t.Fatalf("%s with an expired session = %d %s cookies %q", tc.name, response.Code, response.Body.String(), response.Header().Values("Set-Cookie"))
		}
	}
}

func TestPasswordConfirmationsDuringAnOutageAreNotAWrongPassword(t *testing.T) {
	cases := []struct {
		name    string
		handler func(*api) http.HandlerFunc
		request func() *http.Request
	}{
		{"change password", func(a *api) http.HandlerFunc { return a.changePassword }, func() *http.Request {
			return jsonRequest(http.MethodPost, "/v1/account/password", `{"currentPassword":"fictional password","newPassword":"fictional new password"}`)
		}},
		{"delete the account", func(a *api) http.HandlerFunc { return a.deleteAccount }, func() *http.Request {
			return jsonRequest(http.MethodPost, "/v1/account/delete", `{"password":"fictional password"}`)
		}},
		{"reauthenticate", func(a *api) http.HandlerFunc { return a.reauthenticate }, func() *http.Request {
			return jsonRequest(http.MethodPost, "/v1/account/reauthenticate", `{"password":"fictional password"}`)
		}},
	}
	for _, tc := range cases {
		calls := countPasswordWork(t)
		response := httptest.NewRecorder()
		tc.handler(newLookupTestAPI(&lookupOutageStore{findErr: errFictionalStoreOutage}))(response, tc.request())
		assertLookupUnavailable(t, tc.name, response)
		if calls.verifies != 0 {
			t.Fatalf("%s checked a password without an account record", tc.name)
		}

		response = httptest.NewRecorder()
		tc.handler(newLookupTestAPI(&lookupOutageStore{findErr: accounts.ErrNotFound}))(response, tc.request())
		if response.Code != http.StatusUnauthorized || errorCode(t, response) != "invalid_credentials" {
			t.Fatalf("%s for a missing account = %d %s", tc.name, response.Code, response.Body.String())
		}
	}
}

func TestPasskeySignInDuringAnOutageIsNotAFailedPasskey(t *testing.T) {
	for _, call := range []int{1, 2} {
		for _, tc := range []struct {
			err    error
			status int
		}{
			{errFictionalStoreOutage, http.StatusServiceUnavailable},
			{accounts.ErrNotFound, http.StatusUnauthorized},
		} {
			c := newPasskeyTestClient(t)
			c.begin(false)
			c.store.findErr, c.store.findErrOnCall = tc.err, call
			response := c.request("/v1/auth/passkey/login/finish", c.body(false, 5, passkeyTestOrigin, false))
			if response.Code != tc.status {
				t.Fatalf("lookup %d failing with %v = %d %s, want %d", call, tc.err, response.Code, response.Body.String(), tc.status)
			}
			if tc.status == http.StatusServiceUnavailable {
				if errorCode(t, response) != "service_unavailable" || errorMessage(t, response) != lookupUnavailableMessage || response.Header().Get("Retry-After") == "" {
					t.Fatalf("lookup %d outage = %s retry %q", call, response.Body.String(), response.Header().Get("Retry-After"))
				}
			} else if errorCode(t, response) != "passkey_login_failed" {
				t.Fatalf("lookup %d missing account = %s", call, response.Body.String())
			}
			if c.store.sessions != 0 || c.cookies["sesame_session"] != nil {
				t.Fatalf("lookup %d failing with %v created a session", call, tc.err)
			}
		}
	}
}

func TestRateLimiterFailureCarriesRetryAfter(t *testing.T) {
	service := newLookupTestAPI(failingRateLimitStore{})
	response := httptest.NewRecorder()
	service.login(response, jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"registered@example.invalid","password":"fictional password"}`))
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "rate_limit_unavailable" || response.Header().Get("Retry-After") == "" {
		t.Fatalf("limiter failure = %d %s retry %q", response.Code, response.Body.String(), response.Header().Get("Retry-After"))
	}
}

func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &output
}

type fictionalPanicDetail struct {
	Secret string
}

func panickingAPI(handler http.HandlerFunc) http.Handler {
	service := newLookupTestAPI(nil)
	service.routes = newRouteRegistry()
	mux := http.NewServeMux()
	service.route(mux, routePolicy{audience: audiencePublicMetadata}, "GET /v1/fictional-panic/{name}", handler)
	return service.secureMux(mux)
}

func TestHostedAPIRecoversAPanicWithoutLoggingItsValue(t *testing.T) {
	const secret = "fictional-secret-correct-horse-battery"
	for _, value := range []any{secret, errors.New(secret), fictionalPanicDetail{Secret: secret}} {
		output := captureDefaultLog(t)
		var panicLine int
		handler := panickingAPI(func(response http.ResponseWriter, _ *http.Request) {
			http.SetCookie(response, &http.Cookie{Name: sessionCookieName, Value: "fictional-session-before-panic"})
			_, _, line, _ := runtime.Caller(0)
			panicLine = line + 2
			panic(value)
		})
		request := httptest.NewRequest(http.MethodGet, "/v1/fictional-panic/"+secret, nil)
		request.Header.Set(requestIDHeader, "fictional-request-id-0001")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusInternalServerError || errorCode(t, response) != "internal_error" {
			t.Fatalf("panic %T = %d %s", value, response.Code, response.Body.String())
		}
		if strings.Contains(response.Body.String(), secret) {
			t.Fatalf("the response repeats the panic value: %s", response.Body.String())
		}
		if cookies := response.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("the 500 answer carried a cookie the handler set before it panicked: %q", cookies)
		}
		logged := output.String()
		if strings.Contains(logged, secret) {
			t.Fatalf("the log holds the panic value:\n%s", logged)
		}
		for _, want := range []string{"GET /v1/fictional-panic/{name}", "fictional-request-id-0001", fmt.Sprintf("%T", value)} {
			if !strings.Contains(logged, want) {
				t.Fatalf("the panic log lacks %q:\n%s", want, logged)
			}
		}
		assertPanicLocation(t, logged, "TestHostedAPIRecoversAPanicWithoutLoggingItsValue", panicLine)
	}
}

func assertPanicLocation(t *testing.T, logged, function string, line int) {
	t.Helper()
	for _, want := range []string{"panicFunction=usesesame.app/backend/internal/httpapi." + function, "lookup_outage_test.go", fmt.Sprintf("panicLine=%d", line)} {
		if !strings.Contains(logged, want) {
			t.Fatalf("the panic log lacks the location %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "panicFunction=runtime.") {
		t.Fatalf("the panic location names a runtime frame:\n%s", logged)
	}
}

func TestHostedAPILocatesANilDereference(t *testing.T) {
	output := captureDefaultLog(t)
	var panicLine int
	handler := panickingAPI(func(response http.ResponseWriter, _ *http.Request) {
		var detail *fictionalPanicDetail
		_, _, line, _ := runtime.Caller(0)
		panicLine = line + 2
		_, _ = response.Write([]byte(detail.Secret))
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/fictional-panic/nil", nil))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("nil dereference = %d %s", response.Code, response.Body.String())
	}
	assertPanicLocation(t, output.String(), "TestHostedAPILocatesANilDereference", panicLine)
}

func TestHostedAPIPanicAnswerIsNeverCached(t *testing.T) {
	captureDefaultLog(t)
	handler := panickingAPI(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Cache-Control", "public, max-age=3600")
		response.Header().Set("ETag", `"fictional-etag"`)
		panic("fictional failure after caching headers")
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/fictional-panic/cached", nil))
	if response.Code != http.StatusInternalServerError || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("ETag") != "" {
		t.Fatalf("cached panic = %d cache %q etag %q", response.Code, response.Header().Get("Cache-Control"), response.Header().Get("ETag"))
	}
}

func TestHostedAPIPassesAbortHandlerThrough(t *testing.T) {
	captureDefaultLog(t)
	handler := panickingAPI(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	response := httptest.NewRecorder()
	recovered := func() (value any) {
		defer func() { value = recover() }()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/fictional-panic/abort", nil))
		return nil
	}()
	if !isAbortPanic(recovered) {
		t.Fatalf("an aborted handler surfaced %v, want http.ErrAbortHandler", recovered)
	}
	if response.Body.Len() != 0 {
		t.Fatalf("an aborted handler wrote a body: %s", response.Body.String())
	}
}

func TestHostedAPIAbortsAPanicAfterTheResponseStarted(t *testing.T) {
	const secret = "fictional-secret-partial-response"
	output := captureDefaultLog(t)
	handler := panickingAPI(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write([]byte("{"))
		panic(secret)
	})
	recovered := func() (value any) {
		defer func() { value = recover() }()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/fictional-panic/partial", nil))
		return nil
	}()
	if !isAbortPanic(recovered) {
		t.Fatalf("a panic after the response started surfaced %v, want http.ErrAbortHandler", recovered)
	}
	if strings.Contains(output.String(), secret) {
		t.Fatalf("the log holds the panic value:\n%s", output.String())
	}
}
