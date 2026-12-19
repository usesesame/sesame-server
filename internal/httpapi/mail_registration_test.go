package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

func TestMailRegistrationChanges(t *testing.T) {
	env := newSupportTestEnv(t, func(c *Config) { c.MailOrigin = "https://mail.example.test"; c.AdminStepUpTTL = time.Minute })
	seedStepUpFlag(t, env)
	operator := seedStepUpAdmin(t, env, "registration-ops", "registration-ops@example.invalid", adminstore.RoleOps)
	support := seedStepUpAdmin(t, env, "registration-support", "registration-support@example.invalid", adminstore.RoleSupport)
	now := time.Now().UTC()
	token := stepUpSession(t, env, operator, now, now.UnixNano())
	stale := stepUpSession(t, env, operator, now.Add(-time.Hour), now.UnixNano()+1)
	other := stepUpSession(t, env, support, now, now.UnixNano())
	const path = "/v1/admin/flags/registration_mode"
	revision := func(want string) time.Time {
		t.Helper()
		res := adminSessionRequest(t, env, token, "GET", "/v1/admin/flags", nil)
		var body struct {
			Flags                []adminstore.FeatureFlag
			MailTestRegistration bool
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &body) != nil || !body.MailTestRegistration {
			t.Fatal("missing test policy")
		}
		for _, flag := range body.Flags {
			if flag.Key == "registration_mode" && flag.Value == want {
				return flag.UpdatedAt
			}
		}
		t.Fatal("wrong registration state")
		return time.Time{}
	}
	status := func(want string) {
		t.Helper()
		res := env.request("GET", "/v1/auth/registration", nil)
		var body struct{ Mode string }
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Mode != want {
			t.Fatalf("expected %s, got %s", want, body.Mode)
		}
	}
	version := revision("invite")
	change := func(value string, v time.Time) map[string]any {
		return map[string]any{"value": value, "mailTestUpdatedAt": v}
	}
	check := func(session string, body any, want int) {
		t.Helper()
		if got := adminSessionRequest(t, env, session, "PATCH", path, body).Code; got != want {
			t.Fatalf("PATCH status %d, want %d", got, want)
		}
	}
	pause := change("closed", version)
	check(stale, pause, 403)
	check(other, pause, 403)
	check(token, change("public", version), 400)
	check(token, map[string]string{"value": "closed"}, 400)
	check(token, map[string]string{"value": "closed", "mailTestUpdatedAt": "invalid"}, 400)
	noCSRF := env.request("PATCH", path, pause, func(r *http.Request) {
		r.Header.Set("Origin", supportTestAdminOrigin)
		r.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
	})
	if errorCode(t, noCSRF) != "invalid_csrf" {
		t.Fatal("missing CSRF check")
	}
	status("invite")
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- adminSessionRequest(t, env, token, "PATCH", path, pause).Code }()
	}
	a, b := <-results, <-results
	if !(a == 204 && b == 409 || a == 409 && b == 204) {
		t.Fatalf("expected one winner, got %d and %d", a, b)
	}
	status("closed")
	closed := revision("closed")
	check(token, change("closed", closed), 409)
	check(token, change("invite", version), 409)
	check(token, change("invite", closed), 204)
	check(token, pause, 409)
	status("invite")
	var n int
	if err := env.db.QueryRowContext(context.Background(), `SELECT count(*) FROM sesame_admin_audit_log WHERE action='flag.update' AND target_id='registration_mode' AND admin_id=$1`, operator.ID).Scan(&n); err != nil || n != 2 {
		t.Fatal("expected only pause and resume audit entries")
	}
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_feature_flags SET value='public' WHERE key='registration_mode'`); err != nil {
		t.Fatal(err)
	}
	status("closed")
}

func TestMailRegistrationRejectsWrongEnvironment(t *testing.T) {
	env := newAdminStepUpEnv(t)
	seedStepUpFlag(t, env)
	actor := seedStepUpAdmin(t, env, "registration-outside", "registration-outside@example.invalid", adminstore.RoleSuper)
	token := stepUpSession(t, env, actor, time.Now().UTC(), time.Now().UnixNano())
	body := map[string]any{"value": "closed", "mailTestUpdatedAt": time.Now().UTC()}
	if got := adminSessionRequest(t, env, token, "PATCH", "/v1/admin/flags/registration_mode", body).Code; got != 400 {
		t.Fatalf("unexpected status %d", got)
	}
}

func TestMailRegistrationWaitingForPolicy(t *testing.T) {
	env := newSupportTestEnv(t, func(c *Config) {
		c.MailOrigin = "https://mail.example.test"
		c.RegisterWorkBits = WorkProofOff
		c.Names = openTestNames(t, c.Accounts.(*accounts.PostgresStore).DB())
	})
	seedStepUpFlag(t, env)
	for _, path := range []string{"username", "email", "existing-email"} {
		for _, mode := range []string{"closed", "invite"} {
			t.Run(path+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				username := uniqueUsername("wait")
				email := username + "@example.invalid"
				code := "fixture-" + username
				hash := accounts.HashSessionToken(code)
				if _, err := env.db.ExecContext(ctx, `INSERT INTO sesame_beta_invites(code_hash,expires_at) VALUES($1, NOW()+interval '1 hour')`, hash); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_, _ = env.db.ExecContext(context.Background(), "DELETE FROM sesame_beta_invites WHERE code_hash=$1", hash)
					_, _ = env.db.ExecContext(context.Background(), "DELETE FROM sesame_accounts WHERE email=$1 OR username=$2", email, username)
					_, _ = env.db.ExecContext(context.Background(), "UPDATE sesame_feature_flags SET value='invite' WHERE key='registration_mode'")
				})
				body := usernameSignUpBody(username, map[string]any{"inviteCode": code})
				if path != "username" {
					delete(body, "username")
					body["email"] = email
				}
				wantAccounts := 0
				if path == "existing-email" {
					env.seedAccount(t, username, email)
					wantAccounts = 1
				}
				tx, err := env.db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.ExecContext(ctx, `UPDATE sesame_feature_flags SET value=$1 WHERE key='registration_mode'`, mode); err != nil {
					t.Fatal(err)
				}
				result := make(chan *httptest.ResponseRecorder, 1)
				go func() { result <- env.request("POST", "/v1/auth/register", body, supportWebMutation()) }()
				waitForRegistrationLock(t, ctx, tx, result)
				want := "registration_closed"
				if mode == "invite" {
					want = "registration_not_eligible"
					if _, err := tx.ExecContext(ctx, `UPDATE sesame_beta_invites SET expires_at=clock_timestamp() WHERE code_hash=$1`, hash); err != nil {
						t.Fatal(err)
					}
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				res := <-result
				if res.Code != 403 || errorCode(t, res) != want {
					t.Errorf("status %d, want refusal %s", res.Code, want)
				}
				var uses, count int
				if err := env.db.QueryRowContext(ctx, `SELECT uses, (SELECT count(*) FROM sesame_accounts WHERE username=$2 OR email=$3) FROM sesame_beta_invites WHERE code_hash=$1`, hash, username, email).Scan(&uses, &count); err != nil || count != wantAccounts || uses != 0 {
					t.Errorf("after refusal: accounts %d, uses %d, error %v", count, uses, err)
				}
			})
		}
	}
}

func waitForRegistrationLock(t *testing.T, ctx context.Context, tx *sql.Tx, result <-chan *httptest.ResponseRecorder) {
	t.Helper()
	for {
		select {
		case res := <-result:
			t.Fatalf("registration did not wait for lock: %d", res.Code)
		default:
		}
		var blocked bool
		if _, err := tx.ExecContext(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

}

func TestMailRegistrationExpiresDuringInsert(t *testing.T) {
	env := newSupportTestEnv(t, func(c *Config) {
		c.MailOrigin = "https://mail.example.test"
		c.RegisterWorkBits = WorkProofOff
	})
	seedStepUpFlag(t, env)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	name := uniqueUsername("late")
	email := name + "@example.invalid"
	code := "fixture-" + name
	hash := accounts.HashSessionToken(code)
	body := usernameSignUpBody(name, map[string]any{"inviteCode": code})
	delete(body, "username")
	body["email"] = email
	if _, err := env.db.ExecContext(ctx, `INSERT INTO sesame_beta_invites(code_hash,expires_at) VALUES($1,clock_timestamp()+interval '2 seconds')`, hash); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.db.ExecContext(context.Background(), "DELETE FROM sesame_beta_invites WHERE code_hash=$1", hash)
		_, _ = env.db.ExecContext(context.Background(), "DELETE FROM sesame_accounts WHERE email=$1", email)
	})
	tx, err := env.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE sesame_accounts IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- env.request("POST", "/v1/auth/register", body, supportWebMutation()) }()
	waitForRegistrationLock(t, ctx, tx, result)
	if _, err := tx.ExecContext(ctx, `SELECT pg_sleep_until(expires_at + interval '10 milliseconds') FROM sesame_beta_invites WHERE code_hash=$1`, hash); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if res := <-result; res.Code != http.StatusAccepted || res.Body.Len() != 0 {
		t.Errorf("status %d, want uniform empty response", res.Code)
	}
	var unchanged bool
	if err := env.db.QueryRowContext(ctx, `SELECT uses=0 AND NOT EXISTS(SELECT 1 FROM sesame_accounts WHERE email=$2) FROM sesame_beta_invites WHERE code_hash=$1`, hash, email).Scan(&unchanged); err != nil || !unchanged {
		t.Fatal("late expiry did not roll back")
	}
}
