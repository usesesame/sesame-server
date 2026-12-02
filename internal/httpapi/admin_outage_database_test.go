package httpapi

import (
	"bytes"
	"container/list"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
)

func newOpenAdminStore(t *testing.T) *adminstore.Store {
	t.Helper()
	testdb.Open(t, accounts.Open)
	store, err := adminstore.Open(context.Background(), testdb.URL(t), bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatalf("open admin store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newAdminOutageAPI(store *adminstore.Store) *api {
	return &api{
		config: Config{Admin: store, AdminIPPepper: "fictional-pepper", AdminOrigin: "https://admin.example.invalid", AdminSessionTTL: time.Hour},
		limits: &authLimiter{attempts: map[string]*limitEntry{}, recency: list.New()},
	}
}

func adminLoginTestRequest(email string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/admin/auth/login", strings.NewReader(`{"email":"`+email+`","password":"fictional admin password","code":"123456"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "198.51.100.30:40000"
	return request
}

func adminSessionTestRequest() *http.Request {
	request := httptest.NewRequest(http.MethodGet, "/v1/admin/me", nil)
	request.RemoteAddr = "198.51.100.31:40000"
	request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: "fictional-admin-session"})
	return request
}

func clearedAdminSessionCookie(response *httptest.ResponseRecorder) bool {
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == adminSessionCookie && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

func TestAdminSignInDuringAnOutageIsNotAWrongPassword(t *testing.T) {
	calls := countPasswordWork(t)
	service := newAdminOutageAPI(newClosedAdminStore(t))
	var answers []string
	for _, email := range []string{"registered-admin@example.invalid", "unregistered-admin@example.invalid"} {
		request := adminLoginTestRequest(email)
		response := httptest.NewRecorder()
		service.adminLogin(response, request)
		assertLookupUnavailable(t, "admin sign-in for "+email, response)
		answers = append(answers, fmt.Sprintf("%d %s %s", response.Code, response.Header().Get("Retry-After"), response.Body.String()))
		if entry := service.limits.attempts["admin-login:"+adminstore.HashIP(email, service.config.AdminIPPepper)]; entry == nil || len(entry.attempts) != 1 {
			t.Fatalf("the per-email admin sign-in limit was not spent for %s", email)
		}
		if entry := service.limits.attempts[clientBudgetKey("admin-login-peer", service.clientLimitKey(request), service.config.AdminIPPepper)]; entry == nil || len(entry.attempts) != len(answers) {
			t.Fatalf("the peer admin sign-in limit was not spent for %s", email)
		}
	}
	if answers[0] != answers[1] {
		t.Fatalf("an outage answers differently for a registered and an unregistered admin email:\n%s\n%s", answers[0], answers[1])
	}
	if calls.verifies != 0 {
		t.Fatalf("an outage ran %d admin password checks", calls.verifies)
	}
}

func TestAdminSignInForAnUnknownEmailStillLooksLikeAWrongPassword(t *testing.T) {
	calls := countPasswordWork(t)
	service := newAdminOutageAPI(newOpenAdminStore(t))
	response := httptest.NewRecorder()
	service.adminLogin(response, adminLoginTestRequest("unregistered-admin@example.invalid"))
	if response.Code != http.StatusUnauthorized || errorCode(t, response) != "invalid_admin_credentials" || response.Header().Get("Retry-After") != "" {
		t.Fatalf("unknown admin email = %d %s", response.Code, response.Body.String())
	}
	if calls.dummies != 1 {
		t.Fatalf("an unknown admin email ran %d dummy password checks, want 1", calls.dummies)
	}
}

func TestAdminSessionCheckKeepsTheCookieDuringAnOutage(t *testing.T) {
	response := httptest.NewRecorder()
	if _, ok := newAdminOutageAPI(newClosedAdminStore(t)).adminForRequest(response, adminSessionTestRequest()); ok {
		t.Fatal("an admin was signed in without a readable session")
	}
	assertLookupUnavailable(t, "admin session check", response)

	response = httptest.NewRecorder()
	if _, ok := newAdminOutageAPI(newOpenAdminStore(t)).adminForRequest(response, adminSessionTestRequest()); ok {
		t.Fatal("an unknown admin session was accepted")
	}
	if response.Code != http.StatusUnauthorized || errorCode(t, response) != "admin_not_authenticated" || !clearedAdminSessionCookie(response) {
		t.Fatalf("unknown admin session = %d %s cookies %q", response.Code, response.Body.String(), response.Header().Values("Set-Cookie"))
	}
}

func TestAdminSignInWithAnUnreadableSecretStillLooksLikeAWrongPassword(t *testing.T) {
	env := newAdminStepUpEnv(t)
	seedTOTPAdmin(t, env, "unreadable-admin@example.invalid")
	wrongKey, err := adminstore.Open(context.Background(), testdb.URL(t), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("open admin store: %v", err)
	}
	t.Cleanup(func() { _ = wrongKey.Close() })
	countPasswordWork(t)
	service := newAdminOutageAPI(wrongKey)
	var answers []string
	for _, email := range []string{"unreadable-admin@example.invalid", "unregistered-admin@example.invalid"} {
		response := httptest.NewRecorder()
		service.adminLogin(response, adminLoginTestRequest(email))
		if response.Code != http.StatusUnauthorized || errorCode(t, response) != "invalid_admin_credentials" {
			t.Fatalf("admin sign-in for %s with the wrong key = %d %s", email, response.Code, response.Body.String())
		}
		answers = append(answers, fmt.Sprintf("%d %v %s", response.Code, response.Header(), response.Body.String()))
	}
	if answers[0] != answers[1] {
		t.Fatalf("an unreadable secret reveals that the admin email exists:\n%s\n%s", answers[0], answers[1])
	}
}

func TestAdminLookupOutagesLogTheCauseWithoutRequestSecrets(t *testing.T) {
	const adminOrigin = "https://admin.example.invalid"
	const canaryAdminCode = "918273"
	cases := []struct {
		name  string
		route string
		body  string
	}{
		{"admin sign-in", "POST /v1/admin/auth/login", `{"email":"` + canaryEmail + `","password":"` + canaryPassword + `","code":"` + canaryAdminCode + `"}`},
		{"admin session check", "GET /v1/admin/auth/me", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			countPasswordWork(t)
			handler := New(Config{Admin: newClosedAdminStore(t), AdminOrigin: adminOrigin, AdminIPPepper: "fictional-pepper"})
			output := captureDefaultLog(t)
			method, path, _ := strings.Cut(tc.route, " ")
			request := httptest.NewRequest(method, path+"?email="+canaryEmail, strings.NewReader(tc.body))
			request.RemoteAddr = "198.51.100.41:40000"
			request.Header.Set("Origin", adminOrigin)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Sesame-CSRF", canaryCSRF)
			request.Header.Set(requestIDHeader, canaryRequestID)
			request.AddCookie(&http.Cookie{Name: adminCSRFCookie, Value: canaryCSRF})
			request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: canarySession})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			assertLookupUnavailable(t, tc.name, response)
			logged := output.String()
			if strings.Contains(logged, canaryAdminCode) {
				t.Fatalf("%s logged the MFA code:\n%s", tc.name, logged)
			}
			assertCanaryLookupLog(t, tc.name, tc.route, "*errors.errorString", logged)
		})
	}
}
