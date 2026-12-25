package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
)

func settings() map[string]string {
	return map[string]string{
		"SESAME_DEPLOYMENT_PROFILE":  "operator",
		"SESAME_REGISTRATION_MODE":   "invite",
		"SESAME_MAIL_PRIMARY_DOMAIN": "example.org",
		"SESAME_WEB_ORIGIN":          "https://account.example.org:8443",
	}
}

func invoke(env map[string]string, out io.Writer, args ...string) error {
	return run(context.Background(), args, func(name string) string { return env[name] }, out)
}

func TestRefuseOtherDeployments(t *testing.T) {
	for name, value := range map[string]string{
		"SESAME_DEPLOYMENT_PROFILE":   "project",
		"SESAME_REGISTRATION_MODE":    "public",
		"SESAME_ADMIN_ORIGIN":         "https://admin.example.org",
		"SESAME_ADMIN_ENCRYPTION_KEY": "fictional",
		"SESAME_MAIL_PRIMARY_DOMAIN":  "wrong.example.org",
		"SESAME_WEB_ORIGIN":           "https://account.example.org:8443@other.example.org",
	} {
		env := settings()
		env[name] = value
		var out bytes.Buffer
		if err := invoke(env, &out, "invite"); !errors.Is(err, errConfig) || out.Len() != 0 {
			t.Fatalf("unexpected result for %s: %v", name, err)
		}
	}
}

func TestRefuseMalformedCommands(t *testing.T) {
	for _, args := range [][]string{
		{}, {"invite", "extra"}, {"pending", "0"}, {"pending", "-1"}, {"pending", "99999999999999999999"},
		{"revoke"}, {"revoke", "fictional-code"}, {"revoke", strings.Repeat("x", 64)},
		{"sign-out", "river@example.org"}, {"sign-out", "river", "other"}, {"unknown"},
	} {
		var out bytes.Buffer
		if err := invoke(settings(), &out, args...); !errors.Is(err, errUsage) || out.Len() != 0 {
			t.Fatalf("unexpected result for %v: %v", args, err)
		}
	}
}

func TestInvitationLifecycle(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	env := settings()
	env["DATABASE_URL"] = testdb.URL(t)
	var out bytes.Buffer
	if err := invoke(env, &out, "invite"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatal("expected a reference and an invitation link")
	}
	ref := lines[0]
	link, err := url.Parse(lines[1])
	if err != nil || link.Scheme != "https" || link.Host != "account.example.org:8443" || link.Path != "/register" {
		t.Fatal("wrong registration link")
	}
	code := link.Query().Get("invite")
	hash := admin.HashToken(code)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM sesame_beta_invites WHERE code_hash = $1", hash) })
	if code == "" || ref != admin.InviteReference(hash) {
		t.Fatal("wrong invitation reference")
	}
	var valid bool
	if err := db.QueryRow(`SELECT email IS NULL AND max_uses = 1 AND uses = 0 AND
		expires_at BETWEEN NOW() + INTERVAL '23 hours' AND NOW() + INTERVAL '25 hours'
		FROM sesame_beta_invites WHERE code_hash = $1`, hash).Scan(&valid); err != nil || !valid {
		t.Fatalf("unexpected invitation: %v", err)
	}
	out.Reset()
	if err := invoke(env, &out, "pending"); err != nil || !strings.Contains(out.String(), ref) || strings.Contains(out.String(), code) {
		t.Fatal("the pending list must show only the reference and expiry")
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- invoke(env, io.Discard, "revoke", ref) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal("concurrent revocation must have one winner")
	}
	out.Reset()
	if err := invoke(env, &out, "pending"); err != nil || strings.Contains(out.String(), ref) {
		t.Fatal("revoked link remained pending")
	}
	var actions int
	if err := db.QueryRow(`SELECT COUNT(DISTINCT action) FROM sesame_admin_audit_log
		WHERE admin_id IS NULL AND admin_email = 'local-mail-operator' AND target_id = $1
		AND action IN ('user.invite.create','user.invite.revoke') AND strpos(detail::text,$2) = 0`, ref, code).Scan(&actions); err != nil || actions != 2 {
		t.Fatalf("missing operator audit: %v", err)
	}
}

type interrupted struct{}

func (interrupted) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestLostInvitationOutputCanBeRevoked(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	env := settings()
	env["DATABASE_URL"] = testdb.URL(t)
	var before, after bytes.Buffer
	if err := invoke(env, &before, "pending"); err != nil {
		t.Fatal(err)
	}
	if err := invoke(env, interrupted{}, "invite"); err == nil {
		t.Fatal("lost output reported success")
	}
	if err := invoke(env, &after, "pending"); err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(after.String())
	if len(fields) == 0 || strings.Contains(before.String(), fields[0]) {
		t.Fatal("missing new reference")
	}
	ref := fields[0]
	t.Cleanup(func() {
		_, _ = store.DB().Exec("DELETE FROM sesame_beta_invites WHERE encode(sha256(code_hash),'hex') = $1", ref)
	})
	if err := invoke(env, io.Discard, "revoke", ref); err != nil {
		t.Fatal(err)
	}
}

func TestSignOutOnlyNamedAccount(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	env := settings()
	env["DATABASE_URL"] = testdb.URL(t)
	for _, name := range []string{"river", "meadow"} {
		id := "mail-operator-test-" + name
		if _, err := db.Exec("INSERT INTO sesame_accounts (id, username, password_hash) VALUES ($1,$2,'fictional')", id, name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM sesame_accounts WHERE id = $1", id) })
		if _, err := db.Exec("INSERT INTO sesame_sessions (id, token_hash, account_id, expires_at) VALUES ($1,$2,$1,NOW()+INTERVAL '1 hour')", id, accounts.HashSessionToken(id)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO sesame_oidc_access_tokens (id, family_id, account_id, client_id, security_generation, scopes, expires_at)
			VALUES ($1,$1,$1,'sesame-mail',0,'openid',NOW()+INTERVAL '1 hour')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := invoke(env, io.Discard, "sign-out", "unknown"); err == nil {
		t.Fatal("missing account accepted")
	}
	if err := invoke(env, io.Discard, "sign-out", "river"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"river": false, "meadow": true} {
		var session, oidc bool
		err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sesame_sessions WHERE account_id=$1),
			EXISTS (SELECT 1 FROM sesame_oidc_access_tokens WHERE account_id=$1 AND revoked_at IS NULL)`, "mail-operator-test-"+name).Scan(&session, &oidc)
		if err != nil || session != want || oidc != want {
			t.Fatalf("wrong session state for %s: %v", name, err)
		}
	}
}

func TestRefuseStaleSchema(t *testing.T) {
	env := settings()
	dsn, err := url.Parse(testdb.URL(t))
	if err != nil {
		t.Fatal("bad test database URL")
	}
	query := dsn.Query()
	query.Set("search_path", fmt.Sprintf("mail_missing_%d", time.Now().UnixNano()))
	dsn.RawQuery = query.Encode()
	env["DATABASE_URL"] = dsn.String()
	var out bytes.Buffer
	if err := invoke(env, &out, "invite"); !errors.Is(err, errSchema) || out.Len() != 0 {
		t.Fatalf("unexpected stale schema result: %v", err)
	}
}
