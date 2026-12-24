package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

func TestOnlyTheOwnerSetsChangesOrLiftsAnOwnerRestriction(t *testing.T) {
	env := newSyncHostEnv(t)
	env.seedAccount("owner-held", false)
	env.seedMailbox("owner-held")
	support := env.seedAdmin("owner-held-support", adminstore.RoleSupport)
	owner := env.seedAdmin("owner-held-owner", adminstore.RoleSuper)
	state := func() string {
		t.Helper()
		var suspended, paused string
		if err := env.db.QueryRowContext(context.Background(), `
			SELECT COALESCE(a.suspended_reason, 'none'), COALESCE(m.outbound_paused_reason, 'none')
			FROM sesame_accounts a JOIN sesame_mail_mailboxes m ON m.account_id = a.id
			WHERE a.id = 'owner-held'`).Scan(&suspended, &paused); err != nil {
			t.Fatal(err)
		}
		return suspended + " " + paused
	}
	call := func(actor adminstore.Account, method, measure string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return env.adminCall(actor, time.Now().UTC(), method, "/v1/admin/users/owner-held/"+measure, body)
	}
	refused := func(method, measure string, body any) {
		t.Helper()
		before := state()
		if rec := call(support, method, measure, body); rec.Code != http.StatusForbidden || errorCode(t, rec) != "owner_restriction" {
			t.Fatalf("support %s %s %v = %d %s", method, measure, body, rec.Code, rec.Body.String())
		}
		if after := state(); after != before {
			t.Fatalf("support %s %s changed %q to %q", method, measure, before, after)
		}
	}
	held := map[string]any{"reason": "owner_restriction"}
	for _, measure := range []string{"suspend", "mail-outbound"} {
		refused(http.MethodPost, measure, held)
		if rec := call(owner, http.MethodPost, measure, held); rec.Code != http.StatusNoContent {
			t.Fatalf("owner %s = %d %s", measure, rec.Code, rec.Body.String())
		}
		refused(http.MethodPost, measure, map[string]any{"reason": "abuse"})
		refused(http.MethodPost, measure, held)
		refused(http.MethodDelete, measure, nil)
	}
	if got := state(); got != "owner_restriction staff_owner_restriction" {
		t.Fatalf("state = %q", got)
	}
	for _, measure := range []string{"suspend", "mail-outbound"} {
		if rec := call(owner, http.MethodDelete, measure, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("owner lifts %s = %d %s", measure, rec.Code, rec.Body.String())
		}
	}
	if got := state(); got != "none none" {
		t.Fatalf("state after the owner lifted both = %q", got)
	}
}

func TestNoServerRecordNamesALegalOrder(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("owner-quiet", false)
	env.seedMailbox("owner-quiet")
	email := "owner-quiet@example.invalid"
	env.forgetOutbox(email)
	owner := env.seedAdmin("owner-quiet-owner", adminstore.RoleSuper)
	auditor := env.seedAdmin("owner-quiet-auditor", adminstore.RoleReadonly)
	for _, measure := range []string{"suspend", "mail-outbound"} {
		path := "/v1/admin/users/owner-quiet/" + measure
		if rec := env.adminCall(owner, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "legal_order"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s still takes legal_order: %d %s", measure, rec.Code, rec.Body.String())
		}
		if rec := env.adminCall(owner, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "owner_restriction", "source": "notice", "details": "Fictional facts."}); rec.Code != http.StatusNoContent {
			t.Fatalf("%s = %d %s", measure, rec.Code, rec.Body.String())
		}
		var stored []byte
		if err := env.db.QueryRowContext(context.Background(), `
			SELECT detail FROM sesame_admin_audit_log
			WHERE created_at >= $1 AND target_id = 'owner-quiet' AND detail->>'reason' IS NOT NULL
			ORDER BY id DESC LIMIT 1`, started).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		var detail map[string]any
		if err := json.Unmarshal(stored, &detail); err != nil {
			t.Fatal(err)
		}
		if detail["reason"] != "owner_restriction" || detail["source"] != nil || detail["hasDetails"] != false || detail["statementEmailed"] != false {
			t.Fatalf("%s audit detail = %s", measure, stored)
		}
	}
	if sent := env.outboxRows(email); len(sent) != 0 {
		t.Fatalf("an owner restriction sent %v", sent)
	}

	if _, err := env.db.ExecContext(context.Background(), `
		INSERT INTO sesame_admin_audit_log (admin_id, admin_email, action, target_type, target_id, detail, ip_hash)
		VALUES ('owner-quiet-owner', 'owner-quiet-owner@example.invalid', 'mail.outbound.pause', 'account', 'owner-quiet', '{"reason":"legal_order","previous_reason":"","paused":true,"source":"notice","hasDetails":true,"statementEmailed":false}', ''),
			('owner-quiet-owner', 'owner-quiet-owner@example.invalid', 'mail.outbound.resume', 'account', 'owner-quiet', '{"previous_reason":"staff_legal_order","paused":false}', ''),
			('owner-quiet-owner', 'owner-quiet-owner@example.invalid', 'user.suspend', 'account', 'owner-quiet', '{"suspended":true,"reason":"legal_order"}', '')`); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"mail.outbound.pause", "user.suspend"} {
		entries, _, err := env.admin.Audit(context.Background(), auditor, true, adminstore.AuditFilter{From: started, Action: action}, 1, 100)
		if err != nil {
			t.Fatal(err)
		}
		details := []map[string]any{}
		for _, entry := range entries {
			if entry.TargetID != nil && *entry.TargetID == "owner-quiet" {
				delete(entry.Detail, "previous_reason")
				details = append(details, entry.Detail)
			}
		}
		if len(details) != 2 || !reflect.DeepEqual(details[0], details[1]) {
			t.Fatalf("an older %s entry can be told apart from a new one: %v", action, details)
		}
	}
	from := "?from=" + started.Format(time.RFC3339)
	for _, path := range []string{"/v1/admin/audit" + from, "/v1/admin/audit/export" + from, "/v1/admin/users/owner-quiet"} {
		rec := env.adminCall(auditor, time.Now().UTC(), http.MethodGet, path, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "owner_restriction") {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
		if bytes.Contains(bytes.ToLower(rec.Body.Bytes()), []byte("legal")) {
			t.Fatalf("%s names a legal order: %s", path, rec.Body.String())
		}
	}
}
