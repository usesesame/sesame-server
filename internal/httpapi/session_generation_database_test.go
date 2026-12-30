package httpapi

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/argon2"
	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

const raceSignInPassword = "fictional race password"

type signInRaceStore struct {
	*accounts.PostgresStore
	mu        sync.Mutex
	afterRead func()
	insertErr error
}

func (s *signInRaceStore) takeHook() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	hook := s.afterRead
	s.afterRead = nil
	return hook
}

func (s *signInRaceStore) FindByEmail(ctx context.Context, email string) (accounts.User, string, error) {
	user, hash, err := s.PostgresStore.FindByEmail(ctx, email)
	if hook := s.takeHook(); hook != nil {
		hook()
	}
	return user, hash, err
}

func (s *signInRaceStore) FindByID(ctx context.Context, accountID string) (accounts.User, string, error) {
	user, hash, err := s.PostgresStore.FindByID(ctx, accountID)
	if hook := s.takeHook(); hook != nil {
		hook()
	}
	return user, hash, err
}

func (s *signInRaceStore) CreateSession(ctx context.Context, accountID string, generation int64, tokenHash []byte, expiresAt time.Time, label string) error {
	if s.insertErr != nil {
		return s.insertErr
	}
	return s.PostgresStore.CreateSession(ctx, accountID, generation, tokenHash, expiresAt, label)
}

type signInRaceEnv struct {
	t       *testing.T
	store   *accounts.PostgresStore
	race    *signInRaceStore
	service *api
}

func newSignInRaceEnv(t *testing.T) *signInRaceEnv {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	race := &signInRaceStore{PostgresStore: store}
	service := &api{
		config: Config{Accounts: race, AllowedOrigin: "https://account.example.invalid", SessionDuration: time.Hour, RecentAuthDuration: time.Hour},
		limits: &authLimiter{attempts: map[string]*limitEntry{}, recency: list.New()},
	}
	return &signInRaceEnv{t: t, store: store, race: race, service: service}
}

func (e *signInRaceEnv) seed(passwordHash string) (accountID, email string) {
	e.t.Helper()
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		e.t.Fatal(err)
	}
	accountID = "race-" + hex.EncodeToString(raw)
	email = accountID + "@example.invalid"
	if _, err := e.store.DB().ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at, security_generation) VALUES ($1, $2, $3, NOW(), 5)`, accountID, email, passwordHash); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		_, _ = e.store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	return accountID, email
}

func (e *signInRaceEnv) signIn(email string) *httptest.ResponseRecorder {
	e.t.Helper()
	response := httptest.NewRecorder()
	request := jsonRequest(http.MethodPost, "/v1/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, raceSignInPassword))
	raw := make([]byte, 2)
	if _, err := rand.Read(raw); err != nil {
		e.t.Fatal(err)
	}
	request.RemoteAddr = fmt.Sprintf("198.18.%d.%d:40000", raw[0], raw[1])
	e.service.login(response, request)
	return response
}

func (e *signInRaceEnv) sessions(accountID string) int {
	e.t.Helper()
	var count int
	if err := e.store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1`, accountID).Scan(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func (e *signInRaceEnv) storedHash(accountID string) string {
	e.t.Helper()
	var hash string
	if err := e.store.DB().QueryRowContext(context.Background(), `SELECT password_hash FROM sesame_accounts WHERE id = $1`, accountID).Scan(&hash); err != nil {
		e.t.Fatal(err)
	}
	return hash
}

func (e *signInRaceEnv) changePassword(accountID, currentHash string) string {
	e.t.Helper()
	newHash, err := accounts.HashPassword("fictional changed password")
	if err != nil {
		e.t.Fatal(err)
	}
	_, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		e.t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := e.store.ChangePasswordAndRotateSession(context.Background(), accounts.PasswordRotation{
		AccountID: accountID, ExpectedGeneration: sessionGeneration(e.t, e.store, accountID), ExpectedPasswordHash: currentHash, PasswordHash: newHash,
		SessionTokenHash: tokenHash, SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now,
	}); err != nil {
		e.t.Fatalf("change the password mid sign-in: %v", err)
	}
	return newHash
}

func legacyPasswordHash(t *testing.T, password string) string {
	t.Helper()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatal(err)
	}
	key := argon2.IDKey([]byte(password), salt, 1, 8*1024, 1, 32)
	encoded := fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", 8*1024, 1, 1, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
	if !accounts.NeedsRehash(encoded) {
		t.Fatal("the fictional legacy hash does not need a rehash")
	}
	return encoded
}

func assertNoSignIn(t *testing.T, label string, response *httptest.ResponseRecorder, code string) {
	t.Helper()
	if response.Code != http.StatusUnauthorized || errorCode(t, response) != code {
		t.Fatalf("%s = %d %s, want 401 %s", label, response.Code, response.Body.String(), code)
	}
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == sessionCookieName && cookie.Value != "" {
			t.Fatalf("%s set a session cookie", label)
		}
	}
}

func TestAPasswordChangeDuringSignInLeavesNoSession(t *testing.T) {
	env := newSignInRaceEnv(t)
	hash, err := accounts.HashPassword(raceSignInPassword)
	if err != nil {
		t.Fatal(err)
	}
	accountID, email := env.seed(hash)
	env.race.afterRead = func() { env.changePassword(accountID, hash) }
	assertNoSignIn(t, "sign-in across a password change", env.signIn(email), "invalid_credentials")
	if sessions := env.sessions(accountID); sessions != 1 {
		t.Fatalf("sessions = %d, want only the one the password change made", sessions)
	}
}

func TestARehashDuringSignInCannotWriteBackTheOldPassword(t *testing.T) {
	env := newSignInRaceEnv(t)
	legacy := legacyPasswordHash(t, raceSignInPassword)
	accountID, email := env.seed(legacy)
	var changed string
	env.race.afterRead = func() { changed = env.changePassword(accountID, legacy) }
	assertNoSignIn(t, "a rehashing sign-in across a password change", env.signIn(email), "invalid_credentials")
	if stored := env.storedHash(accountID); stored != changed {
		t.Fatal("the sign-in wrote the old password back over the changed one")
	}

	untouched, untouchedEmail := env.seed(legacyPasswordHash(t, raceSignInPassword))
	if response := env.signIn(untouchedEmail); response.Code != http.StatusOK {
		t.Fatalf("a plain rehashing sign-in = %d %s", response.Code, response.Body.String())
	}
	if accounts.NeedsRehash(env.storedHash(untouched)) {
		t.Fatal("a sign-in with no race did not rehash the password")
	}
}

func TestSignInAgainstAnAccountThatChangesUnderItLeavesNoSession(t *testing.T) {
	hash, err := accounts.HashPassword(raceSignInPassword)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]string{
		"every session revoked": `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`,
		"suspended":             `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`,
		"deleted":               `DELETE FROM sesame_accounts WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			env := newSignInRaceEnv(t)
			accountID, email := env.seed(hash)
			env.race.afterRead = func() {
				if _, err := env.store.DB().ExecContext(context.Background(), change, accountID); err != nil {
					t.Fatal(err)
				}
			}
			assertNoSignIn(t, name, env.signIn(email), "invalid_credentials")
			if sessions := env.sessions(accountID); sessions != 0 {
				t.Fatalf("sessions = %d, want none", sessions)
			}
		})
	}
}

func TestSignInWithNoRaceStillGetsASessionAndAnOutageIsNotAWrongPassword(t *testing.T) {
	env := newSignInRaceEnv(t)
	hash, err := accounts.HashPassword(raceSignInPassword)
	if err != nil {
		t.Fatal(err)
	}
	accountID, email := env.seed(hash)
	if response := env.signIn(email); response.Code != http.StatusOK {
		t.Fatalf("sign-in = %d %s", response.Code, response.Body.String())
	}
	if sessions := env.sessions(accountID); sessions != 1 {
		t.Fatalf("sessions = %d, want 1", sessions)
	}
	env.race.insertErr = errors.New("fictional session insert outage")
	response := env.signIn(email)
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "login_unavailable" {
		t.Fatalf("sign-in during an outage = %d %s, want 503 login_unavailable", response.Code, response.Body.String())
	}
}

func TestARevokeDuringPasskeySignInLeavesNoSession(t *testing.T) {
	ctx := context.Background()
	env := newSignInRaceEnv(t)
	wa, err := webauthn.New(&webauthn.Config{RPID: passkeyTestRP, RPDisplayName: "Fictional account", RPOrigins: []string{passkeyTestOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	handle := make([]byte, 16)
	if _, err := rand.Read(handle); err != nil {
		t.Fatal(err)
	}
	accountID := hex.EncodeToString(handle)
	if _, err := env.store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at, security_generation) VALUES ($1, $2, '', NOW(), 5)`, accountID, accountID+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	c := newPasskeyTestClient(t)
	c.handler = New(Config{AllowedOrigin: passkeyTestOrigin, Accounts: env.race, Passkeys: wa})
	c.store.credential.ID = handle
	credential, err := json.Marshal(c.store.credential)
	if err != nil {
		t.Fatal(err)
	}
	addTestPasskey(t, env.store, accountID, handle, credential)
	if begin := c.request("/v1/auth/passkey/login/begin", nil); begin.Code != http.StatusOK {
		t.Fatalf("begin status %d", begin.Code)
	}
	ceremonyID, err := base64.RawURLEncoding.DecodeString(c.cookies["sesame_wan"].Value)
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	if err := env.store.DB().QueryRowContext(ctx, `SELECT data FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatal(err)
	}
	c.challenge = session.Challenge
	var body map[string]any
	if err := json.Unmarshal(c.body(false, 5, passkeyTestOrigin, false), &body); err != nil {
		t.Fatal(err)
	}
	body["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(handle)
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	env.race.afterRead = func() {
		if err := env.store.RevokeAllSessions(context.Background(), accountID); err != nil {
			t.Fatal(err)
		}
	}
	response := c.request("/v1/auth/passkey/login/finish", encoded)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "passkey_login_failed") {
		t.Fatalf("passkey sign-in across a revoke = %d %s", response.Code, response.Body.String())
	}
	if sessions := env.sessions(accountID); sessions != 0 {
		t.Fatalf("sessions = %d, want none", sessions)
	}
	if c.cookies["sesame_session"] != nil {
		t.Fatal("the refused passkey sign-in set a session cookie")
	}
}
