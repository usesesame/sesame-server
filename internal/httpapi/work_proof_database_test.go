package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
	"usesesame.app/backend/internal/workproof"
)

const workTestPepper = "fictional-work-pepper-fictional-work-pepper"

type workEmails struct {
	mu   sync.Mutex
	sent []AccountEmail
}

func (e *workEmails) SendAccountEmail(_ context.Context, message AccountEmail) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sent = append(e.sent, message)
	return nil
}

func (e *workEmails) kinds() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.sent))
	for _, message := range e.sent {
		out = append(out, message.Kind+" "+message.To)
	}
	return out
}

func newWorkEnv(t *testing.T, registerBits, abuseBits int) (*preHijackEnv, *workEmails) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	emails := &workEmails{}
	seed := time.Now().UnixNano()
	env := &preHijackEnv{
		store:    store,
		db:       store.DB(),
		ipPrefix: fmt.Sprintf("10.%d.%d.", byte(seed>>24), byte(seed>>12)),
	}
	env.handler = New(Config{
		Accounts: store, AllowedOrigin: preHijackOrigin, WebBaseURL: preHijackOrigin,
		RegistrationMode: "public", EmailSender: emails, SupportNotifyEmail: "staff@example.invalid",
		SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute,
		AdminIPPepper: workTestPepper, RegisterWorkBits: registerBits, AbuseReportWorkBits: abuseBits,
	})
	t.Cleanup(func() {
		if err := forgetClientRateLimits(env.db, workTestPepper, numberedAddresses(env.ipPrefix, atomic.LoadInt64(&env.ipCounter))...); err != nil {
			t.Error(err)
		}
	})
	return env, emails
}

func solveWork(t *testing.T, challenge string, difficulty int) string {
	t.Helper()
	for counter := 0; counter < 1<<24; counter++ {
		candidate := strconv.Itoa(counter)
		sum := sha256.Sum256([]byte(challenge + "." + candidate))
		zero := 0
		for _, value := range sum {
			if value == 0 {
				zero += 8
				continue
			}
			zero += bits.LeadingZeros8(value)
			break
		}
		if zero >= difficulty {
			return candidate
		}
	}
	t.Fatal("no solution")
	return ""
}

func unsolvedWork(t *testing.T, challenge string, difficulty int) map[string]string {
	t.Helper()
	for counter := 1; counter < 1<<16; counter++ {
		candidate := strconv.Itoa(counter)
		sum := sha256.Sum256([]byte(challenge + "." + candidate))
		if sum[0] != 0 {
			return map[string]string{"challenge": challenge, "counter": candidate}
		}
	}
	t.Fatal("no unsolved counter")
	return nil
}

type issuedWork struct {
	Required  bool   `json:"required"`
	Challenge string `json:"challenge"`
	Bits      int    `json:"bits"`
}

func requestWork(t *testing.T, client *preHijackClient, purpose string) issuedWork {
	t.Helper()
	response := client.request(http.MethodPost, "/v1/auth/work-challenge", map[string]any{"purpose": purpose})
	if response.Code != http.StatusOK {
		t.Fatalf("challenge status=%d body=%s", response.Code, response.Body.String())
	}
	var issued issuedWork
	if err := json.Unmarshal(response.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	return issued
}

func solvedWork(t *testing.T, client *preHijackClient, purpose string) map[string]string {
	t.Helper()
	issued := requestWork(t, client, purpose)
	if !issued.Required || issued.Bits != 8 {
		t.Fatalf("unexpected challenge %+v", issued)
	}
	return map[string]string{"challenge": issued.Challenge, "counter": solveWork(t, issued.Challenge, issued.Bits)}
}

func registration(email string, work any) map[string]any {
	body := map[string]any{
		"email": email, "password": "fictional-account-password",
		"termsAccepted": true, "termsVersion": termsVersion,
		"privacyAcknowledged": true, "privacyVersion": privacyVersion,
	}
	if work != nil {
		body["work"] = work
	}
	return body
}

func (e *preHijackEnv) accountCount(t *testing.T, email string) int {
	t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_accounts WHERE email = $1`, email).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (e *preHijackEnv) forgetAccountByEmail(t *testing.T, email string) {
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE email = $1`, email)
	})
}

func TestRegisterRequiresAValidUnspentWorkProof(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)

	for name, work := range map[string]any{
		"missing":       nil,
		"empty":         map[string]string{},
		"no counter":    map[string]string{"challenge": "v1.register.1.8.x.y"},
		"forged":        map[string]string{"challenge": "v1.register.9999999999.8.AAAA.AAAA", "counter": "1"},
		"unsolved":      unsolvedWork(t, requestWork(t, client, "register").Challenge, 8),
		"other purpose": solvedWork(t, client, "abuse-report"),
		"leading zero":  map[string]string{"challenge": requestWork(t, client, "register").Challenge, "counter": "01"},
	} {
		t.Run(name, func(t *testing.T) {
			email := env.uniqueEmail("work-" + strings.ReplaceAll(name, " ", "-"))
			env.forgetAccountByEmail(t, email)
			response := client.request(http.MethodPost, "/v1/auth/register", registration(email, work))
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "work_required") {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if env.accountCount(t, email) != 0 {
				t.Fatal("an account was created without a valid proof")
			}
		})
	}

	email := env.uniqueEmail("work-valid")
	env.forgetAccountByEmail(t, email)
	work := solvedWork(t, client, "register")
	if response := client.request(http.MethodPost, "/v1/auth/register", registration(email, work)); response.Code != http.StatusAccepted {
		t.Fatalf("valid proof status=%d body=%s", response.Code, response.Body.String())
	}
	if env.accountCount(t, email) != 1 {
		t.Fatal("the valid proof did not create the account")
	}
	second := env.uniqueEmail("work-replay")
	env.forgetAccountByEmail(t, second)
	if response := client.request(http.MethodPost, "/v1/auth/register", registration(second, work)); response.Code != http.StatusBadRequest {
		t.Fatalf("replayed proof status=%d body=%s", response.Code, response.Body.String())
	}
	if env.accountCount(t, second) != 0 {
		t.Fatal("a replayed proof created an account")
	}
}

func TestRegisterWorkProofIsSpentOnceUnderConcurrency(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	work := solvedWork(t, client, "register")
	const attempts = 6
	var accepted atomic.Int32
	var wait sync.WaitGroup
	emails := make([]string, attempts)
	for i := range emails {
		emails[i] = env.uniqueEmail(fmt.Sprintf("work-race-%d", i))
		env.forgetAccountByEmail(t, emails[i])
	}
	for i := 0; i < attempts; i++ {
		wait.Add(1)
		go func(email string) {
			defer wait.Done()
			racer := newPreHijackClient(t, env)
			if response := racer.request(http.MethodPost, "/v1/auth/register", registration(email, work)); response.Code == http.StatusAccepted {
				accepted.Add(1)
			}
		}(emails[i])
	}
	wait.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d registrations for one proof", accepted.Load())
	}
	digest := sha256.Sum256([]byte(work["challenge"][:strings.LastIndex(work["challenge"], ".")]))
	var rows int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_spent_work_challenges WHERE digest = $1`, digest[:]).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("spent rows=%d err=%v", rows, err)
	}
}

func TestRegisterSpendsTheProofEvenWhenLaterChecksFail(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	work := solvedWork(t, client, "register")
	email := env.uniqueEmail("work-terms")
	env.forgetAccountByEmail(t, email)
	body := registration(email, work)
	body["termsAccepted"] = false
	if response := client.request(http.MethodPost, "/v1/auth/register", body); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "legal_documents_not_accepted") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response := client.request(http.MethodPost, "/v1/auth/register", registration(email, work)); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "work_required") {
		t.Fatalf("reuse after failure status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestWorkChallengeDefaultsOnWhenTheBitsAreNotSet(t *testing.T) {
	env, _ := newWorkEnv(t, 0, 0)
	client := newPreHijackClient(t, env)
	for purpose, bits := range map[string]int{"register": DefaultRegisterWorkBits, "abuse-report": DefaultAbuseReportWorkBits} {
		if issued := requestWork(t, client, purpose); !issued.Required || issued.Bits != bits {
			t.Fatalf("%s: unexpected challenge %+v", purpose, issued)
		}
	}
	email := env.uniqueEmail("work-unset")
	env.forgetAccountByEmail(t, email)
	if response := client.request(http.MethodPost, "/v1/auth/register", registration(email, nil)); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "work_required") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestWorkChallengeIsOffOnlyWhenTurnedOffAndWritesNothing(t *testing.T) {
	env, _ := newWorkEnv(t, WorkProofOff, WorkProofOff)
	client := newPreHijackClient(t, env)
	var before, after int
	_ = env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_spent_work_challenges`).Scan(&before)
	if issued := requestWork(t, client, "register"); issued.Required || issued.Challenge != "" {
		t.Fatalf("unexpected challenge %+v", issued)
	}
	email := env.uniqueEmail("work-off")
	env.forgetAccountByEmail(t, email)
	if response := client.request(http.MethodPost, "/v1/auth/register", registration(email, nil)); response.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	_ = env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_spent_work_challenges`).Scan(&after)
	if after != before {
		t.Fatal("a disabled check wrote a spent row")
	}
	if response := client.request(http.MethodPost, "/v1/auth/work-challenge", map[string]any{"purpose": "login"}); response.Code != http.StatusBadRequest {
		t.Fatalf("unknown purpose status=%d", response.Code)
	}
}

func TestWorkChallengeIssuingIsLimitedAndStateless(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	var before, after int
	_ = env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_spent_work_challenges`).Scan(&before)
	address := env.nextAddress()
	limited := false
	for i := 0; i < 40; i++ {
		request := httptest.NewRequest(http.MethodPost, "/v1/auth/work-challenge", strings.NewReader(`{"purpose":"register"}`))
		request.RemoteAddr = address
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", preHijackOrigin)
		request.Header.Set("X-Sesame-CSRF", "work-csrf")
		request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "work-csrf"})
		response := httptest.NewRecorder()
		env.handler.ServeHTTP(response, request)
		if response.Code == http.StatusTooManyRequests {
			limited = i >= 30
			break
		}
	}
	if !limited {
		t.Fatal("challenge issuing was not limited after 30 requests a minute")
	}
	_ = env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_spent_work_challenges`).Scan(&after)
	if after != before {
		t.Fatal("issuing a challenge wrote a row")
	}
}

func TestSpentWorkChallengesArePurgedAfterExpiry(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	ctx := context.Background()
	old := sha256.Sum256([]byte(fmt.Sprintf("old-%d", time.Now().UnixNano())))
	fresh := sha256.Sum256([]byte(fmt.Sprintf("fresh-%d", time.Now().UnixNano())))
	recent := sha256.Sum256([]byte(fmt.Sprintf("recent-%d", time.Now().UnixNano())))
	if err := store.SpendWorkChallenge(ctx, old[:], time.Now().Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.SpendWorkChallenge(ctx, recent[:], time.Now().Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := store.SpendWorkChallenge(ctx, fresh[:], time.Now().Add(workproof.TTL)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_spent_work_challenges WHERE digest = ANY($1)`, [][]byte{old[:], fresh[:], recent[:]})
	})
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	var oldRows, freshRows, recentRows int
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_spent_work_challenges WHERE digest = $1`, recent[:]).Scan(&recentRows)
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_spent_work_challenges WHERE digest = $1`, old[:]).Scan(&oldRows)
	_ = store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_spent_work_challenges WHERE digest = $1`, fresh[:]).Scan(&freshRows)
	if oldRows != 0 || freshRows != 1 || recentRows != 1 {
		t.Fatalf("old=%d fresh=%d recent=%d, a row expired under two minutes ago must stay for servers whose clock runs behind", oldRows, freshRows, recentRows)
	}
	if err := store.SpendWorkChallenge(ctx, fresh[:], time.Now().Add(workproof.TTL)); !errors.Is(err, accounts.ErrWorkChallengeSpent) {
		t.Fatalf("respend: %v", err)
	}
	if err := store.SpendWorkChallenge(ctx, []byte("short"), time.Now()); err == nil {
		t.Fatal("a short digest was accepted")
	}
}
