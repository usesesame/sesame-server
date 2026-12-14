package httpapi

import (
	"bytes"
	"context"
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

func TestAnInviteHasNoAddressOneUseAndOnlyItsHashInTheAudit(t *testing.T) {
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
		if target != hex.EncodeToString(hash) {
			t.Fatalf("audit target = %q, want the invite hash", target)
		}
		if strings.Contains(detail, token) || strings.Contains(target, token) {
			t.Fatalf("audit holds the invite code: %s %s", target, detail)
		}
		t.Cleanup(func() {
			if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE code_hash = $1`, hash); err != nil {
				t.Error(err)
			}
		})
	}
}
