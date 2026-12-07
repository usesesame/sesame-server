package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

type passwordWorkCount struct {
	mu      sync.Mutex
	dummies int
	checks  int
}

func countRealPasswordWork(t *testing.T) *passwordWorkCount {
	t.Helper()
	calls := &passwordWorkCount{}
	verify, dummy := verifyPasswordWork, dummyPasswordWork
	verifyPasswordWork = func(ctx context.Context, encoded, password string) (bool, error) {
		calls.mu.Lock()
		calls.checks++
		calls.mu.Unlock()
		return verify(ctx, encoded, password)
	}
	dummyPasswordWork = func(context.Context) error {
		calls.mu.Lock()
		calls.dummies++
		calls.mu.Unlock()
		return nil
	}
	t.Cleanup(func() { verifyPasswordWork, dummyPasswordWork = verify, dummy })
	return calls
}

func adminLoginFrom(client, email, password, code string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/admin/auth/login", strings.NewReader(fmt.Sprintf(`{"email":%q,"password":%q,"code":%q}`, email, password, code)))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = client
	return request
}

func TestAdminSignInFloodsCannotFillThePasswordSlots(t *testing.T) {
	floods := map[string]func(int) string{
		"malformed emails":         func(i int) string { return fmt.Sprintf("not-an-email-%d", i) },
		"well-formed unknown ones": func(i int) string { return fmt.Sprintf("nobody-%d@example.invalid", i) },
	}
	for name, email := range floods {
		t.Run(name, func(t *testing.T) {
			env := newAdminStepUpEnv(t)
			admin, secret := seedTOTPAdmin(t, env, "flood-admin@example.invalid")
			service := newAdminOutageAPI(env.adminStore)
			calls := countRealPasswordWork(t)
			refused := 0
			for i := range 60 {
				response := httptest.NewRecorder()
				service.adminLogin(response, adminLoginFrom("203.0.113.40:4000", email(i), "fictional flood password", "000000"))
				switch response.Code {
				case http.StatusUnauthorized:
				case http.StatusTooManyRequests:
					refused++
				default:
					t.Fatalf("flood request %d = %d %s", i, response.Code, response.Body.String())
				}
				if i == 30 {
					code, ok := authkit.TOTPCode(secret, time.Now().UTC())
					if !ok {
						t.Fatal("could not make a TOTP code")
					}
					signIn := httptest.NewRecorder()
					service.adminLogin(signIn, adminLoginFrom("198.51.100.77:4000", admin.Email, adminStepUpPassword, code))
					if signIn.Code != http.StatusOK {
						t.Fatalf("the real admin during the flood = %d %s", signIn.Code, signIn.Body.String())
					}
				}
			}
			calls.mu.Lock()
			dummies := calls.dummies
			calls.mu.Unlock()
			if dummies > 20 {
				t.Fatalf("one client ran %d dummy password computations, want at most 20", dummies)
			}
			if refused != 60-dummies {
				t.Fatalf("refused %d flood requests with %d dummy computations, want every other request refused", refused, dummies)
			}
		})
	}
}

func TestAdminSignInAnswersAMalformedAndAnUnknownEmailAlike(t *testing.T) {
	service := newAdminOutageAPI(newOpenAdminStore(t))
	calls := countPasswordWork(t)
	var answers []string
	for _, email := range []string{"not-an-email", "unregistered-admin@example.invalid"} {
		response := httptest.NewRecorder()
		service.adminLogin(response, adminLoginFrom("203.0.113.41:4000", email, "fictional admin password", "123456"))
		if response.Code != http.StatusUnauthorized || errorCode(t, response) != "invalid_admin_credentials" {
			t.Fatalf("admin sign-in for %q = %d %s", email, response.Code, response.Body.String())
		}
		answers = append(answers, fmt.Sprintf("%v %s", response.Header(), response.Body.String()))
	}
	if answers[0] != answers[1] {
		t.Fatalf("a malformed email answers differently from an unknown one:\n%s\n%s", answers[0], answers[1])
	}
	if calls.dummies != 2 || calls.verifies != 0 {
		t.Fatalf("password work = %+v, want one dummy computation per request", *calls)
	}
}

type verificationCountingStore struct {
	*passwordTestStore
	verifications int
}

func (s *verificationCountingStore) VerifyEmail(ctx context.Context, input accounts.TokenSessionRotation) (accounts.User, error) {
	s.verifications++
	return s.passwordTestStore.VerifyEmail(ctx, input)
}

func TestEveryPasswordRouteIsLimitedBeforeItsPasswordWork(t *testing.T) {
	recovery := `{"token":"` + strings.Repeat("a", 43) + `","newPassword":"fictional new password"}`
	routes := []struct {
		name         string
		passwordless bool
		handler      func(*api) http.HandlerFunc
		path, body   string
	}{
		{"login", false, func(a *api) http.HandlerFunc { return a.login }, "/v1/auth/login", `{"email":"capacity@example.invalid","password":"fictional password"}`},
		{"register", false, func(a *api) http.HandlerFunc { return a.register }, "/v1/auth/register", `{"email":"new@example.invalid","password":"fictional long password","termsAccepted":true,"privacyAcknowledged":true,"termsVersion":"` + termsVersion + `","privacyVersion":"` + privacyVersion + `"}`},
		{"reauthenticate", false, func(a *api) http.HandlerFunc { return a.reauthenticate }, "/v1/account/reauthenticate", `{"password":"fictional password"}`},
		{"change password", false, func(a *api) http.HandlerFunc { return a.changePassword }, "/v1/account/password", `{"currentPassword":"fictional password","newPassword":"fictional new password"}`},
		{"set up a password", true, func(a *api) http.HandlerFunc { return a.setupPassword }, "/v1/account/password/setup", `{"newPassword":"fictional new password"}`},
		{"delete the account", false, func(a *api) http.HandlerFunc { return a.deleteAccount }, "/v1/account/delete", `{"password":"fictional password"}`},
		{"recover a password", false, func(a *api) http.HandlerFunc { return a.confirmPasswordRecovery }, "/v1/auth/password/recovery/confirm", recovery},
		{"verify an email", false, func(a *api) http.HandlerFunc { return a.confirmEmailVerification }, "/v1/auth/email/verification/confirm", `{"token":"` + strings.Repeat("a", 43) + `","password":"fictional password"}`},
	}
	for _, route := range routes {
		calls := installBusyPasswordWork(t)
		store := &verificationCountingStore{passwordTestStore: &passwordTestStore{known: true, passwordless: route.passwordless, verifyErr: accounts.ErrPasswordWorkBusy}}
		service := newPasswordTestAPI(store.passwordTestStore)
		service.config.Accounts = store
		limited := false
		for range 40 {
			before := calls.verifies + calls.dummies + calls.hashes + store.verifications
			response := httptest.NewRecorder()
			route.handler(service)(response, jsonRequest(http.MethodPost, route.path, route.body))
			if response.Code == http.StatusTooManyRequests {
				if calls.verifies+calls.dummies+calls.hashes+store.verifications != before {
					t.Fatalf("%s ran password work on a refused request", route.name)
				}
				limited = true
				break
			}
		}
		if !limited {
			t.Fatalf("%s was never limited", route.name)
		}
	}
}

func TestAdminStepUpIsLimitedBeforeItsPasswordWork(t *testing.T) {
	env := newAdminStepUpEnv(t)
	actor, secret := seedTOTPAdmin(t, env, "step-up-flood-admin@example.invalid")
	token := stepUpSession(t, env, actor, time.Now().UTC().Add(-10*time.Minute), 2)
	calls := countRealPasswordWork(t)
	limited := false
	for attempt := range 40 {
		calls.mu.Lock()
		before := calls.checks + calls.dummies
		calls.mu.Unlock()
		response := adminSessionRequest(t, env, token, http.MethodPost, "/v1/admin/auth/step-up", map[string]any{"password": "fictional wrong admin password", "code": stepUpTOTPCode(t, secret, time.Now().UTC())})
		calls.mu.Lock()
		after := calls.checks + calls.dummies
		calls.mu.Unlock()
		if response.Code == http.StatusTooManyRequests {
			if after != before {
				t.Fatalf("refused step-up %d ran password work", attempt)
			}
			limited = true
			break
		}
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("step-up %d = %d %s", attempt, response.Code, response.Body.String())
		}
	}
	if !limited {
		t.Fatal("admin step-up was never limited")
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	if calls.checks > identityGuessLimit {
		t.Fatalf("admin step-up ran %d password checks, want at most %d", calls.checks, identityGuessLimit)
	}
}

func TestARefusedAdminSignInDoesNotSpendTheEmailBudget(t *testing.T) {
	env := newAdminStepUpEnv(t)
	admin, secret := seedTOTPAdmin(t, env, "budget-admin@example.invalid")
	service := newAdminOutageAPI(env.adminStore)
	countRealPasswordWork(t)
	flooder := "203.0.113.42:4000"
	for i := range 20 {
		response := httptest.NewRecorder()
		service.adminLogin(response, adminLoginFrom(flooder, fmt.Sprintf("not-an-email-%d", i), "fictional flood password", "000000"))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("flood request %d inside the client budget = %d %s", i, response.Code, response.Body.String())
		}
	}
	for i := range 10 {
		response := httptest.NewRecorder()
		service.adminLogin(response, adminLoginFrom(flooder, admin.Email, "fictional flood password", "000000"))
		if response.Code != http.StatusTooManyRequests {
			t.Fatalf("request %d for the admin's email past the client budget = %d, want 429", i, response.Code)
		}
	}
	code, ok := authkit.TOTPCode(secret, time.Now().UTC())
	if !ok {
		t.Fatal("could not make a TOTP code")
	}
	signIn := httptest.NewRecorder()
	service.adminLogin(signIn, adminLoginFrom("198.51.100.78:4000", admin.Email, adminStepUpPassword, code))
	if signIn.Code != http.StatusOK {
		t.Fatalf("the admin after refused requests for the same email = %d %s", signIn.Code, signIn.Body.String())
	}
}
