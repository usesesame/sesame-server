package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

func TestPasskeyVerificationWithDatabaseSessions(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	wa, err := webauthn.New(&webauthn.Config{RPID: passkeyTestRP, RPDisplayName: "Fictional account", RPOrigins: []string{passkeyTestOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		flags     byte
		oldPolicy bool
		expired   bool
		status    int
	}{
		{"verified", 5, false, false, http.StatusOK},
		{"unverified", 1, false, false, http.StatusUnauthorized},
		{"old policy", 5, true, false, http.StatusBadRequest},
		{"expired", 5, false, true, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handle := make([]byte, 16)
			if _, err := rand.Read(handle); err != nil {
				t.Fatal(err)
			}
			accountID := hex.EncodeToString(handle)
			_, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, security_generation) VALUES ($1, $2, $3, 3)`, accountID, accountID+"@example.invalid", "fictional-unused-hash")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID); err != nil {
					t.Error(err)
				}
			})
			c := newPasskeyTestClient(t)
			service := New(Config{AllowedOrigin: passkeyTestOrigin, Accounts: store, Passkeys: wa})
			c.handler = http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				request.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36")
				service.ServeHTTP(response, request)
			})
			c.store.credential.ID = handle
			credential, err := json.Marshal(c.store.credential)
			if err != nil {
				t.Fatal(err)
			}
			addTestPasskey(t, store, accountID, handle, credential)
			begin := c.request("/v1/auth/passkey/login/begin", nil)
			if begin.Code != http.StatusOK {
				t.Fatalf("begin status %d", begin.Code)
			}
			cookie := c.cookies["sesame_wan"]
			if cookie == nil {
				t.Fatal("ceremony cookie missing")
			}
			ceremonyID, err := base64.RawURLEncoding.DecodeString(cookie.Value)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID); err != nil {
					t.Error(err)
				}
			})
			var data []byte
			if err := store.DB().QueryRowContext(ctx, `SELECT data FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID).Scan(&data); err != nil {
				t.Fatal(err)
			}
			var session webauthn.SessionData
			if err := json.Unmarshal(data, &session); err != nil {
				t.Fatal(err)
			}
			if session.UserVerification != "required" {
				t.Fatal("stored ceremony must require user verification")
			}
			c.challenge = session.Challenge
			if tc.oldPolicy {
				session.UserVerification = "preferred"
				data, err = json.Marshal(session)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_webauthn_sessions SET data = $2 WHERE id = $1`, ceremonyID, data); err != nil {
					t.Fatal(err)
				}
			}
			if tc.expired {
				if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_webauthn_sessions SET expires_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, ceremonyID); err != nil {
					t.Fatal(err)
				}
			}
			var body map[string]any
			if err := json.Unmarshal(c.body(false, tc.flags, passkeyTestOrigin, false), &body); err != nil {
				t.Fatal(err)
			}
			body["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(handle)
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			response := c.request("/v1/auth/passkey/login/finish", encoded)
			if response.Code != tc.status {
				t.Fatalf("finish status %d, want %d", response.Code, tc.status)
			}
			var sessions int
			if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1`, accountID).Scan(&sessions); err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.status == http.StatusOK {
				want = 1
			}
			if sessions != want {
				t.Fatalf("stored %d account sessions, want %d", sessions, want)
			}
			if want == 1 {
				assertSessionLabel(t, store, accountID, "Chrome on Android")
			}
			if tc.status != http.StatusOK && c.cookies["sesame_session"] != nil {
				t.Fatal("rejected login set a session cookie")
			}
			if !tc.expired {
				if _, _, err := store.TakeWebAuthnSession(ctx, ceremonyID); err == nil {
					t.Fatal("ceremony survived its first use")
				}
			}
		})
	}
}

func TestPasskeyLoginCloneWarningWithDatabaseSessions(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	wa, err := webauthn.New(&webauthn.Config{RPID: passkeyTestRP, RPDisplayName: "Fictional account", RPOrigins: []string{passkeyTestOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		name              string
		storedCount       uint32
		storedWarning     bool
		assertionCount    uint32
		status            int
		errorCode         string
		wantStoredCount   uint32
		wantStoredWarning bool
	}{
		{"zero count authenticator", 0, false, 0, http.StatusOK, "", 0, false},
		{"stored count regresses to zero", 3, false, 0, http.StatusUnauthorized, "passkey_clone_warning", 3, false},
		{"stored count regresses", 4, false, 1, http.StatusUnauthorized, "passkey_clone_warning", 4, false},
		{"stale clone warning clears", 2, true, 3, http.StatusOK, "", 3, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			handle := make([]byte, 16)
			if _, err := rand.Read(handle); err != nil {
				t.Fatal(err)
			}
			accountID := hex.EncodeToString(handle)
			if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, $2, $3)`, accountID, accountID+"@example.invalid", "fictional-unused-hash"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID); err != nil {
					t.Error(err)
				}
			})
			c := newPasskeyTestClient(t)
			c.handler = New(Config{AllowedOrigin: passkeyTestOrigin, Accounts: store, Passkeys: wa})
			c.store.credential.ID = handle
			c.store.credential.Authenticator.SignCount = testCase.storedCount
			c.store.credential.Authenticator.CloneWarning = testCase.storedWarning
			credential, err := json.Marshal(c.store.credential)
			if err != nil {
				t.Fatal(err)
			}
			addTestPasskey(t, store, accountID, handle, credential)
			begin := c.request("/v1/auth/passkey/login/begin", nil)
			if begin.Code != http.StatusOK {
				t.Fatalf("begin status %d", begin.Code)
			}
			cookie := c.cookies["sesame_wan"]
			if cookie == nil {
				t.Fatal("ceremony cookie missing")
			}
			ceremonyID, err := base64.RawURLEncoding.DecodeString(cookie.Value)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID); err != nil {
					t.Error(err)
				}
			})
			var data []byte
			if err := store.DB().QueryRowContext(ctx, `SELECT data FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID).Scan(&data); err != nil {
				t.Fatal(err)
			}
			var session webauthn.SessionData
			if err := json.Unmarshal(data, &session); err != nil {
				t.Fatal(err)
			}
			c.challenge = session.Challenge
			var body map[string]any
			if err := json.Unmarshal(c.bodyWithCounter(false, 5, passkeyTestOrigin, false, testCase.assertionCount), &body); err != nil {
				t.Fatal(err)
			}
			body["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(handle)
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			response := c.request("/v1/auth/passkey/login/finish", encoded)
			if response.Code != testCase.status {
				t.Fatalf("finish status %d, want %d", response.Code, testCase.status)
			}
			var sessions int
			if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1`, accountID).Scan(&sessions); err != nil {
				t.Fatal(err)
			}
			wantSessions := 0
			if testCase.status == http.StatusOK {
				wantSessions = 1
			}
			if sessions != wantSessions {
				t.Fatalf("stored %d account sessions, want %d", sessions, wantSessions)
			}
			if testCase.status == http.StatusOK {
				if c.cookies["sesame_session"] == nil {
					t.Fatal("accepted login set no session cookie")
				}
			} else {
				if c.cookies["sesame_session"] != nil {
					t.Fatal("refused login set a session cookie")
				}
				var errorBody struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &errorBody); err != nil {
					t.Fatal(err)
				}
				if errorBody.Error.Code != testCase.errorCode {
					t.Fatalf("error code = %q, want %q", errorBody.Error.Code, testCase.errorCode)
				}
				var events int
				if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_account_events WHERE account_id = $1 AND event_type = 'passkey_clone_warning'`, accountID).Scan(&events); err != nil {
					t.Fatal(err)
				}
				if events != 1 {
					t.Fatalf("clone warning events = %d, want 1", events)
				}
			}
			var stored webauthn.Credential
			var raw []byte
			if err := store.DB().QueryRowContext(ctx, `SELECT credential FROM sesame_webauthn_credentials WHERE credential_id = $1`, handle).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &stored); err != nil {
				t.Fatal(err)
			}
			if stored.Authenticator.SignCount != testCase.wantStoredCount {
				t.Fatalf("stored sign count = %d, want %d", stored.Authenticator.SignCount, testCase.wantStoredCount)
			}
			if stored.Authenticator.CloneWarning != testCase.wantStoredWarning {
				t.Fatalf("stored clone warning = %v, want %v", stored.Authenticator.CloneWarning, testCase.wantStoredWarning)
			}
		})
	}
}

func addTestPasskey(t *testing.T, store *accounts.PostgresStore, accountID string, credentialID, credential []byte) {
	t.Helper()
	ctx := context.Background()
	sessionHash := make([]byte, 32)
	if _, err := rand.Read(sessionHash); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(ctx, accountID, sessionGeneration(t, store, accountID), sessionHash, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("create the session that adds the passkey: %v", err)
	}
	if err := store.AddCredential(ctx, accountID, sessionHash, credentialID, credential, "Fictional passkey"); err != nil {
		t.Fatalf("add passkey: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_sessions WHERE token_hash = $1`, sessionHash); err != nil {
		t.Fatalf("remove the session that added the passkey: %v", err)
	}
}

func TestASuspendedAccountSeesItsStatementAfterAPasskeySignIn(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	wa, err := webauthn.New(&webauthn.Config{RPID: passkeyTestRP, RPDisplayName: "Fictional account", RPOrigins: []string{passkeyTestOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	handle := make([]byte, 16)
	if _, err := rand.Read(handle); err != nil {
		t.Fatal(err)
	}
	accountID := hex.EncodeToString(handle)
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, $2, 'fictional-unused-hash')`, accountID, accountID+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID); err != nil {
			t.Error(err)
		}
	})
	c := newPasskeyTestClient(t)
	c.handler = New(Config{AllowedOrigin: passkeyTestOrigin, Accounts: store, Passkeys: wa})
	c.store.credential.ID = handle
	credential, err := json.Marshal(c.store.credential)
	if err != nil {
		t.Fatal(err)
	}
	addTestPasskey(t, store, accountID, handle, credential)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 hour', suspended_reason = 'abuse' WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_account_notices (account_id, kind, subject, body, suspension_reason) VALUES ($1, 'statement-of-reasons', 'Fictional passkey statement', 'Fictional statement body.', 'abuse')`, accountID); err != nil {
		t.Fatal(err)
	}
	if begin := c.request("/v1/auth/passkey/login/begin", nil); begin.Code != http.StatusOK {
		t.Fatalf("begin status %d", begin.Code)
	}
	cookie := c.cookies["sesame_wan"]
	if cookie == nil {
		t.Fatal("ceremony cookie missing")
	}
	ceremonyID, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID); err != nil {
			t.Error(err)
		}
	})
	var data []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT data FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatal(err)
	}
	c.challenge = session.Challenge
	var body map[string]any
	if err := json.Unmarshal(c.bodyWithCounter(false, 5, passkeyTestOrigin, false, 1), &body); err != nil {
		t.Fatal(err)
	}
	body["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(handle)
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	response := c.request("/v1/auth/passkey/login/finish", encoded)
	if response.Code != http.StatusLocked || suspendedStatementSubject(t, response) != "Fictional passkey statement" {
		t.Fatalf("suspended passkey sign-in = %d %s, want 423 with the statement", response.Code, response.Body.String())
	}
	if c.cookies["sesame_session"] != nil {
		t.Fatal("a suspended passkey sign-in set a session cookie")
	}
}
