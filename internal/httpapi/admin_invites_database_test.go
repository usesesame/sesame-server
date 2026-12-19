package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

type inviteCall struct {
	actor           *adminstore.Account
	authenticatedAt time.Time
	withoutCSRF     bool
	body            any
}

func (e *supportTestEnv) callInvite(t *testing.T, call inviteCall) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(call.body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/admin/invites", bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = e.nextIP() + ":40000"
	request.Header.Set("Origin", supportTestAdminOrigin)
	if call.actor != nil {
		token := fmt.Sprintf("invite-admin-session-%s-%d", call.actor.ID, time.Now().UnixNano())
		if err := e.adminStore.CreateSession(context.Background(), *call.actor, adminstore.HashToken(token), "", "invite-test", time.Now().UTC().Add(time.Hour), time.Now().UTC().UnixNano()); err != nil {
			t.Fatalf("create admin session: %v", err)
		}
		if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_admin_sessions SET authenticated_at = $2 WHERE token_hash = $1`, adminstore.HashToken(token), call.authenticatedAt); err != nil {
			t.Fatal(err)
		}
		request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
	}
	if !call.withoutCSRF {
		request.Header.Set("X-Sesame-CSRF", "test-csrf")
		request.AddCookie(&http.Cookie{Name: adminCSRFCookie, Value: "test-csrf"})
	}
	response := httptest.NewRecorder()
	e.handler.ServeHTTP(response, request)
	return response
}

func (e *supportTestEnv) inviteCount(t *testing.T) int {
	t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_beta_invites`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAnInviteNeedsUserManagementASessionCSRFAndAFreshStepUp(t *testing.T) {
	env := newAdminStepUpEnv(t)
	support := seedStepUpAdmin(t, env, "admin-invite-support", "invite-support@example.invalid", adminstore.RoleSupport)
	readonly := seedStepUpAdmin(t, env, "admin-invite-readonly", "invite-readonly@example.invalid", adminstore.RoleReadonly)
	billing := seedStepUpAdmin(t, env, "admin-invite-billing", "invite-billing@example.invalid", adminstore.RoleBilling)
	now := time.Now().UTC()
	valid := map[string]any{"expiresInHours": 24}
	before := env.inviteCount(t)
	type refusal struct {
		call inviteCall
		code string
	}
	for name, tc := range map[string]refusal{
		"no session":      {inviteCall{authenticatedAt: now, body: valid}, "admin_not_authenticated"},
		"read only role":  {inviteCall{actor: &readonly, authenticatedAt: now, body: valid}, "admin_forbidden"},
		"billing role":    {inviteCall{actor: &billing, authenticatedAt: now, body: valid}, "admin_forbidden"},
		"no csrf":         {inviteCall{actor: &support, authenticatedAt: now, withoutCSRF: true, body: valid}, "invalid_csrf"},
		"stale step up":   {inviteCall{actor: &support, authenticatedAt: now.Add(-time.Hour), body: valid}, "admin_step_up_required"},
		"unknown field":   {inviteCall{actor: &support, authenticatedAt: now, body: map[string]any{"expiresInHours": 24, "email": "bound@example.invalid"}}, "invalid_admin_request"},
		"expiry as words": {inviteCall{actor: &support, authenticatedAt: now, body: map[string]any{"expiresInHours": "24"}}, "invalid_admin_request"},
	} {
		response := env.callInvite(t, tc.call)
		if got := errorCode(t, response); response.Code < 400 || got != tc.code {
			t.Fatalf("%s: status = %d code = %q, want %q: %s", name, response.Code, got, tc.code, response.Body.String())
		}
		if strings.Contains(response.Body.String(), "invite=") {
			t.Fatalf("%s: refusal carries a link: %s", name, response.Body.String())
		}
	}
	if after := env.inviteCount(t); after != before {
		t.Fatalf("invites = %d after refusals, want %d", after, before)
	}
}

func TestAnInviteExpiryMustBeOneToOneHundredSixtyEightHours(t *testing.T) {
	env := newAdminStepUpEnv(t)
	support := seedStepUpAdmin(t, env, "admin-invite-expiry", "invite-expiry@example.invalid", adminstore.RoleSupport)
	before := env.inviteCount(t)
	for _, hours := range []int{-1, 0, 169, 100000} {
		response := env.callInvite(t, inviteCall{actor: &support, authenticatedAt: time.Now().UTC(), body: map[string]any{"expiresInHours": hours}})
		if response.Code != http.StatusBadRequest || errorCode(t, response) != "invalid_invite_expiry" {
			t.Fatalf("%d hours: status = %d: %s", hours, response.Code, response.Body.String())
		}
	}
	if after := env.inviteCount(t); after != before {
		t.Fatalf("invites = %d after bad expiries, want %d", after, before)
	}
}

func TestAnInviteHasNoAddressOneUseAndOnlyItsReferenceInTheAudit(t *testing.T) {
	env := newAdminStepUpEnv(t)
	support := seedStepUpAdmin(t, env, "admin-invite-create", "invite-create@example.invalid", adminstore.RoleSupport)
	for _, hours := range []int{1, 168} {
		started := time.Now().UTC()
		response := env.callInvite(t, inviteCall{actor: &support, authenticatedAt: started, body: map[string]any{"expiresInHours": hours}})
		if response.Code != http.StatusCreated {
			t.Fatalf("%d hours: status = %d: %s", hours, response.Code, response.Body.String())
		}
		if cache := response.Header().Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", cache)
		}
		var body struct {
			InviteURL string    `json:"inviteUrl"`
			ExpiresAt time.Time `json:"expiresAt"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		link, err := url.Parse(body.InviteURL)
		if err != nil {
			t.Fatal(err)
		}
		token := link.Query().Get("invite")
		if link.Scheme+"://"+link.Host != supportTestOrigin || link.Path != "/register" || token == "" {
			t.Fatalf("invite link = %q", body.InviteURL)
		}
		want := started.Add(time.Duration(hours) * time.Hour)
		if body.ExpiresAt.Before(want.Add(-time.Minute)) || body.ExpiresAt.After(want.Add(time.Minute)) {
			t.Fatalf("expiresAt = %s, want about %s", body.ExpiresAt, want)
		}
		hash := adminstore.HashToken(token)
		var email *string
		var maxUses int
		var expiresAt time.Time
		if err := env.db.QueryRowContext(context.Background(), `SELECT email, max_uses, expires_at FROM sesame_beta_invites WHERE code_hash = $1`, hash).Scan(&email, &maxUses, &expiresAt); err != nil {
			t.Fatalf("read invite: %v", err)
		}
		if email != nil || maxUses != 1 || expiresAt.Sub(body.ExpiresAt).Abs() > time.Second {
			t.Fatalf("invite email = %v, max uses = %d, expires = %s", email, maxUses, expiresAt)
		}
		var target, detail string
		if err := env.db.QueryRowContext(context.Background(), `
			SELECT COALESCE(target_id, ''), detail::text FROM sesame_admin_audit_log
			WHERE admin_id = $1 AND action = 'user.invite.create' ORDER BY id DESC LIMIT 1
		`, support.ID).Scan(&target, &detail); err != nil {
			t.Fatalf("read audit: %v", err)
		}
		if target != fmt.Sprintf("%x", sha256.Sum256(hash)) || strings.Contains(detail, hex.EncodeToString(hash)) || strings.Contains(detail, token) {
			t.Fatal("expected only the opaque invitation reference in the audit")
		}
		t.Cleanup(func() {
			if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE code_hash = $1`, hash); err != nil {
				t.Error(err)
			}
		})
	}
}

func seedPendingInvite(t *testing.T, env *supportTestEnv, actor adminstore.Account, maxUses int) string {
	t.Helper()
	ctx := context.Background()
	code, err := env.adminStore.CreateBetaInvite(ctx, actor, "", time.Now().Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	hash := adminstore.HashToken(code)
	t.Cleanup(func() {
		var active bool
		if err := env.db.QueryRowContext(ctx, `DELETE FROM sesame_beta_invites WHERE code_hash=$1
			RETURNING uses=0 AND revoked_at IS NULL AND expires_at>clock_timestamp() AND max_uses=$2`, hash, maxUses).Scan(&active); err != nil || !active {
			t.Error("expected an unchanged active invitation")
		}
	})
	if _, err := env.db.ExecContext(ctx, "UPDATE sesame_beta_invites SET max_uses=$2 WHERE code_hash=$1", hash, maxUses); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(hash))
}

func TestMailInviteManagement(t *testing.T) {
	env := newSupportTestEnv(t, func(c *Config) {
		c.MailOrigin = "https://mail.example.test"
		c.MailTestHealthFile = "test.json"
		c.AdminStepUpTTL = time.Minute
	})
	ctx := context.Background()
	actor := seedStepUpAdmin(t, env, "invite-operator", "operator@example.invalid", adminstore.RoleSupport)
	viewer := seedStepUpAdmin(t, env, "invite-viewer", "viewer@example.invalid", adminstore.RoleReadonly)
	now := time.Now().UTC()
	staff := stepUpSession(t, env, actor, now, now.UnixNano())
	other := stepUpSession(t, env, viewer, now, now.UnixNano())
	stale := stepUpSession(t, env, actor, now.Add(-time.Hour), now.UnixNano()+1)
	const route = "/v1/admin/invites"
	call := func(session, method, path string, want int) string {
		t.Helper()
		res := adminSessionRequest(t, env, session, method, path, nil)
		if res.Code != want {
			t.Fatalf("%s returned %d, want %d", method, res.Code, want)
		}
		return res.Body.String()
	}
	if !strings.Contains(call(staff, "GET", "/v1/admin/auth/me", 200), `"mailTestInvites":true`) {
		t.Fatal("missing test capability")
	}
	created := env.callInvite(t, inviteCall{actor: &actor, authenticatedAt: now, body: map[string]int{"expiresInHours": 24}})
	var link struct{ ID, InviteURL string }
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &link) != nil || len(link.ID) != 64 {
		t.Fatal("missing reference")
	}
	u, err := url.Parse(link.InviteURL)
	if err != nil {
		t.Fatal("invalid link")
	}
	token := u.Query().Get("invite")
	hash := adminstore.HashToken(token)
	defer func() {
		if _, err := env.db.ExecContext(ctx, "DELETE FROM sesame_beta_invites WHERE code_hash=$1", hash); err != nil {
			t.Error(err)
		}
	}()
	bound, err := env.adminStore.CreateBetaInvite(ctx, actor, "private@example.invalid", now.Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := env.db.ExecContext(ctx, "DELETE FROM sesame_beta_invites WHERE code_hash=$1", adminstore.HashToken(bound)); err != nil {
			t.Error(err)
		}
	}()
	multiUse := seedPendingInvite(t, env, actor, 2)
	call(staff, "DELETE", route+"/"+multiUse, 404)
	list := call(staff, "GET", route, 200)
	if strings.Contains(list, multiUse) {
		t.Fatal("listed a multi-use invitation")
	}
	for _, secret := range []string{token, bound, hex.EncodeToString(hash), hex.EncodeToString(adminstore.HashToken(bound)), "@", "inviteUrl"} {
		if strings.Contains(list, secret) {
			t.Fatal("private invitation data returned")
		}
	}
	if !strings.Contains(list, link.ID) || !strings.Contains(list, `"bound":true`) {
		t.Fatal("link missing")
	}
	first := call(staff, "GET", route+"?size=1", 200)
	second := call(staff, "GET", route+"?size=1&page=2", 200)
	if !strings.Contains(first, `"more":true`) || strings.Contains(first, link.ID) || !strings.Contains(second, link.ID) {
		t.Fatal("incorrect invitation pages")
	}
	path := route + "/" + link.ID
	call("", "GET", route, 401)
	call(other, "GET", route, 403)
	call(other, "DELETE", path, 403)
	call(stale, "DELETE", path, 403)
	call(staff, "DELETE", route+"/invalid", 400)
	call(staff, "DELETE", route+"/"+strings.Repeat("0", 64), 404)
	call(staff, "GET", route+"?page=1000001", 400)
	noCSRF := env.request("DELETE", path, nil, func(r *http.Request) {
		r.Header.Set("Origin", supportTestAdminOrigin)
		r.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: staff})
	})
	if errorCode(t, noCSRF) != "invalid_csrf" {
		t.Fatal("CSRF check missing")
	}
	call(staff, "DELETE", path, 204)
	call(staff, "DELETE", path, 404)
	after := call(staff, "GET", route, 200)
	if strings.Contains(after, link.ID) || !strings.Contains(after, `"bound":true`) {
		t.Fatal("wrong link changed")
	}
	var count int
	if err := env.db.QueryRowContext(ctx, `SELECT count(*) FROM sesame_admin_audit_log WHERE admin_id=$1 AND action='user.invite.revoke' AND target_id=$2 AND detail::text NOT LIKE '%@%' AND strpos(detail::text,$3)=0`, actor.ID, link.ID, token).Scan(&count); err != nil || count != 1 {
		t.Fatal("expected one private audit record")
	}
	if err := env.db.QueryRowContext(ctx, `SELECT count(*) FROM sesame_admin_audit_log WHERE admin_id=$1 AND action='user.invite.create' AND target_id=$2`, actor.ID, link.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("creation and revocation must refer to the same invitation")
	}
}

func TestMailInviteAbsentOutsideTest(t *testing.T) {
	env := newAdminStepUpEnv(t)
	actor := seedStepUpAdmin(t, env, "outside-operator", "outside@example.invalid", adminstore.RoleSuper)
	session := stepUpSession(t, env, actor, time.Now().UTC(), time.Now().UnixNano())
	id := seedPendingInvite(t, env, actor, 1)
	for method, path := range map[string]string{"GET": "/v1/admin/invites", "DELETE": "/v1/admin/invites/" + id} {
		if got := adminSessionRequest(t, env, session, method, path, nil).Code; got != 404 {
			t.Fatalf("%s status %d", method, got)
		}
	}
}
