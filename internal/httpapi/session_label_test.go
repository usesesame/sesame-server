package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"usesesame.app/backend/internal/accounts"
)

func TestBrowserLabelNamesTheBrowserAndTheDevice(t *testing.T) {
	for agent, want := range map[string]string{
		"Mozilla/5.0 (X11; Linux x86_64; rv:145.0) Gecko/20100101 Firefox/145.0":                                                                                      "Firefox on Linux",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0":                               "Edge on Windows",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 OPR/125.0.0.0":                               "Opera on Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15":                                       "Safari on macOS",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36":                                             "Chrome on Android",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1":                     "Safari on iPhone",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/143.0.0.0 Mobile/15E148 Safari/604.1":                  "Chrome on iPhone",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36 EdgA/143.0.0.0":                              "Edge on Android",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 EdgiOS/143.0.0.0 Mobile/15E148 Safari/605.1.15": "Edge on iPhone",
		"Mozilla/5.0 (iPad; CPU OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/145.0 Mobile/15E148 Safari/605.1.15":                            "Firefox on iPad",
		"Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36":                                              "Chrome on ChromeOS",
		"":                          "Browser",
		"<script>alert(1)</script>": "Browser",
	} {
		request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
		request.Header.Set("User-Agent", agent)
		if got := browserLabel(request); got != want {
			t.Errorf("browserLabel(%q) = %q, want %q", agent, got, want)
		}
	}
}

func TestSigningInWithAPasswordNamesTheSession(t *testing.T) {
	env := newSignInRaceEnv(t)
	hash, err := accounts.HashPassword(raceSignInPassword)
	if err != nil {
		t.Fatal(err)
	}
	accountID, email := env.seed(hash)
	request := jsonRequest(http.MethodPost, "/v1/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, raceSignInPassword))
	request.RemoteAddr = "198.18.0.9:40000"
	request.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:145.0) Gecko/20100101 Firefox/145.0")
	response := httptest.NewRecorder()
	env.service.login(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("sign-in = %d %s", response.Code, response.Body.String())
	}
	assertSessionLabel(t, env.store, accountID, "Firefox on Linux")
}

func assertSessionLabel(t *testing.T, store *accounts.PostgresStore, accountID, want string) {
	t.Helper()
	var label string
	if err := store.DB().QueryRowContext(context.Background(), `SELECT label FROM sesame_sessions WHERE account_id = $1`, accountID).Scan(&label); err != nil {
		t.Fatal(err)
	}
	if label != want {
		t.Fatalf("session label = %q, want %q", label, want)
	}
}
