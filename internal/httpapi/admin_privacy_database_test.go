package httpapi

import (
	"container/list"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
)

func (e *syncHostEnv) countSince(started time.Time, query string, args ...any) int {
	e.t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), query, append([]any{started}, args...)...).Scan(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func (e *syncHostEnv) lookUpUsers(actor adminstore.Account, term string) (*httptest.ResponseRecorder, []string) {
	e.t.Helper()
	recorder := e.adminCall(actor, time.Now().UTC(), http.MethodGet, "/v1/admin/users?query="+url.QueryEscape(term), nil)
	if recorder.Code != http.StatusOK {
		return recorder, nil
	}
	var payload struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		e.t.Fatal(err)
	}
	ids := make([]string, 0, len(payload.Users))
	for _, user := range payload.Users {
		ids = append(ids, user.ID)
	}
	return recorder, ids
}

func TestAUserIsFoundOnlyByTheFullEmailOrAccountID(t *testing.T) {
	env := newSyncHostEnv(t)
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("privacy-lookup", false)
	env.seedAccount("privacy-lookup-other", false)
	support := env.seedAdmin("privacy-lookup-admin", adminstore.RoleSupport)

	for _, term := range []string{"", "   "} {
		if recorder, _ := env.lookUpUsers(support, term); recorder.Code != http.StatusBadRequest || errorCode(t, recorder) != "user_search_required" {
			t.Fatalf("a lookup of %q = %d %s", term, recorder.Code, recorder.Body.String())
		}
	}
	for _, term := range []string{"privacy-look", "@example.invalid", "privacy-lookup@example.invali", "%", "_rivacy-lookup@example.invalid", "privacy%@example.invalid", "privacy-lookup-"} {
		if recorder, ids := env.lookUpUsers(support, term); recorder.Code != http.StatusOK || len(ids) != 0 {
			t.Fatalf("a lookup of %q = %d %v", term, recorder.Code, ids)
		}
	}
	if _, ids := env.lookUpUsers(support, "  PRIVACY-LOOKUP@Example.Invalid "); len(ids) != 1 || ids[0] != "privacy-lookup" {
		t.Fatalf("the full email in other case = %v", ids)
	}
	if _, ids := env.lookUpUsers(support, "privacy-lookup-other"); len(ids) != 1 || ids[0] != "privacy-lookup-other" {
		t.Fatalf("the full account id = %v", ids)
	}
	if listed := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.list'`); listed != 0 {
		t.Fatalf("a lookup wrote %d user.list entries", listed)
	}
	rows, err := env.db.QueryContext(context.Background(), `SELECT detail::text FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.search' AND admin_id = $2`, started, support.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	searches := 0
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatal(err)
		}
		searches++
		var keys map[string]any
		if err := json.Unmarshal([]byte(detail), &keys); err != nil || len(keys) != 1 || keys["termKey"] == nil || strings.Contains(strings.ToLower(detail), "privacy") {
			t.Fatalf("a user.search entry = %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if searches == 0 {
		t.Fatal("no lookup was audited")
	}
}

func TestASuspensionTakesAReasonFromTheListOnly(t *testing.T) {
	env := newSyncHostEnv(t)
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("privacy-suspend", false)
	support := env.seedAdmin("privacy-suspend-admin", adminstore.RoleSupport)
	path := "/v1/admin/users/privacy-suspend/suspend"
	for _, body := range []map[string]any{
		{},
		{"reason": ""},
		{"reason": "Abuse"},
		{"reason": " abuse"},
		{"reason": "chargeback from person@example.invalid"},
		{"reason": "other"},
	} {
		if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, body); recorder.Code != http.StatusBadRequest || errorCode(t, recorder) != "invalid_suspend_reason" {
			t.Fatalf("%v = %d %s", body, recorder.Code, recorder.Body.String())
		}
	}
	var suspended bool
	if err := env.db.QueryRowContext(context.Background(), `SELECT suspended_at IS NOT NULL FROM sesame_accounts WHERE id = 'privacy-suspend'`).Scan(&suspended); err != nil || suspended {
		t.Fatalf("a refused reason suspended the account: %v", err)
	}
	if audited := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.suspend' AND target_id = 'privacy-suspend'`); audited != 0 {
		t.Fatalf("a refused reason wrote %d audit entries", audited)
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "payment_fraud"}); recorder.Code != http.StatusNoContent {
		t.Fatalf("a listed reason = %d %s", recorder.Code, recorder.Body.String())
	}
	var stored, detail string
	if err := env.db.QueryRowContext(context.Background(), `SELECT suspended_reason FROM sesame_accounts WHERE id = 'privacy-suspend'`).Scan(&stored); err != nil || stored != "payment_fraud" {
		t.Fatalf("the stored reason = %q %v", stored, err)
	}
	if err := env.db.QueryRowContext(context.Background(), `SELECT detail::text FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.suspend' AND target_id = 'privacy-suspend'`, started).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal([]byte(detail), &keys); err != nil || len(keys) != 5 || keys["reason"] != "payment_fraud" || keys["suspended"] != true || keys["source"] != "own_initiative" || keys["hasDetails"] != false || keys["statementEmailed"] != false {
		t.Fatalf("the suspension audit entry = %s", detail)
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodDelete, path, nil); recorder.Code != http.StatusNoContent {
		t.Fatalf("unsuspend = %d %s", recorder.Code, recorder.Body.String())
	}
}

type forgottenAccount struct {
	id    string
	email string
}

func (e *syncHostEnv) verifyEmail(accountID string) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, accountID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncHostEnv) seedSupportHistory(account forgottenAccount, otherEmail string) {
	e.t.Helper()
	ctx := context.Background()
	exec := func(query string, args ...any) {
		e.t.Helper()
		if _, err := e.db.ExecContext(ctx, query, args...); err != nil {
			e.t.Fatalf("%s: %v", query, err)
		}
	}
	staff := e.seedAdmin(account.id+"-staff", adminstore.RoleSupport)
	cleanup := func() {
		for _, email := range []string{account.email, otherEmail, strings.ToUpper(account.email)} {
			_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
			_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE email = $1`, email)
			_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_beta_eligibility WHERE email = $1`, email)
		}
	}
	cleanup()
	e.t.Cleanup(cleanup)
	for ticket, owner := range map[string]any{account.id + "-linked": account.id, account.id + "-typed": nil, account.id + "-other": nil} {
		email := account.email
		switch ticket {
		case account.id + "-typed":
			email = strings.ToUpper(account.email)
		case account.id + "-other":
			email = otherEmail
		}
		exec(`INSERT INTO sesame_support_requests (id, account_id, email, subject, message, category, status) VALUES ($1, $2, $3, 'Fictional subject', 'Fictional message', 'general', 'open')`, ticket, owner, email)
		exec(`INSERT INTO sesame_support_messages (id, ticket_id, author_role, admin_email, body, sent_via_email) VALUES ($1 || '-reply', $1, 'staff', 'staff@example.invalid', 'Fictional reply', TRUE)`, ticket)
		exec(`INSERT INTO sesame_support_notes (id, ticket_id, admin_id, admin_email, body) VALUES ($1 || '-note', $1, $2, $3, 'Fictional note')`, ticket, staff.ID, staff.Email)
		exec(`INSERT INTO sesame_support_access_links (token_hash, ticket_id, requester_email, expires_at) VALUES (convert_to($1, 'UTF8'), $1, $2, NOW() + INTERVAL '7 days')`, ticket, email)
		exec(`INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, subject, body, support_message_id, status) VALUES ('support-reply', $1, 'https://account.example.invalid/support', NOW() + INTERVAL '7 days', 'Subject', 'Body', $2 || '-reply', 'pending')`, email, ticket)
	}
	exec(`INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, subject, body, status) VALUES ('verify-email', $1, 'https://account.example.invalid/verify', NOW() + INTERVAL '7 days', 'Subject', 'Body', 'pending')`, account.email)
	exec(`INSERT INTO sesame_beta_eligibility (email, status, registered_at) VALUES ($1, 'registered', NOW())`, account.email)
	exec(`INSERT INTO sesame_beta_eligibility (email, status) VALUES ($1, 'eligible')`, otherEmail)
}

func (e *syncHostEnv) assertSupportHistoryForgotten(account forgottenAccount, otherEmail string, keptBeta int) {
	e.t.Helper()
	count := func(query string, args ...any) int {
		e.t.Helper()
		var value int
		if err := e.db.QueryRowContext(context.Background(), query, args...).Scan(&value); err != nil {
			e.t.Fatal(err)
		}
		return value
	}
	for _, ticket := range []string{account.id + "-linked", account.id + "-typed"} {
		for table, column := range map[string]string{"sesame_support_requests": "id", "sesame_support_messages": "ticket_id", "sesame_support_notes": "ticket_id", "sesame_support_access_links": "ticket_id"} {
			if left := count(`SELECT COUNT(*) FROM `+table+` WHERE `+column+` = $1`, ticket); left != 0 {
				e.t.Fatalf("%s kept %d rows of ticket %s", table, left, ticket)
			}
		}
		if left := count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'support-reply' AND (support_message_id = $1 || '-reply' OR to_email = $2 OR to_email = $3)`, ticket, account.email, strings.ToUpper(account.email)); left != 0 {
			e.t.Fatalf("the support reply emails of %s were kept: %d", ticket, left)
		}
	}
	if left := count(`SELECT COUNT(*) FROM sesame_support_requests WHERE id = $1 AND email = $2`, account.id+"-other", otherEmail); left != 1 {
		e.t.Fatal("a ticket from another address was deleted")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'support-reply' AND to_email = $1`, otherEmail); left != 1 {
		e.t.Fatal("the support reply email of another address was deleted")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'verify-email' AND to_email = $1 AND status = 'pending'`, account.email); left != 1 {
		e.t.Fatal("an email that is not a support reply was dropped")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_beta_eligibility WHERE email = $1`, account.email); left != keptBeta {
		e.t.Fatalf("beta rows of the deleted account = %d, want %d", left, keptBeta)
	}
	if left := count(`SELECT COUNT(*) FROM sesame_beta_eligibility WHERE email = $1 AND status = 'eligible'`, otherEmail); left != 1 {
		e.t.Fatal("another person's beta row was deleted")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_accounts WHERE id = $1`, account.id); left != 0 {
		e.t.Fatal("the account was not deleted")
	}
}

func TestDeletingYourAccountForgetsYourTicketsAndBetaRow(t *testing.T) {
	env := newSyncHostEnv(t)
	account := forgottenAccount{id: "privacy-self-delete", email: "privacy-self-delete@example.invalid"}
	env.seedAccount(account.id, false)
	env.verifyEmail(account.id)
	env.seedSupportHistory(account, "privacy-self-other@example.invalid")
	if recorder := env.deleteAccountAs(t, env.api.config.Sync, account.id); recorder.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", recorder.Code, recorder.Body.String())
	}
	env.assertSupportHistoryForgotten(account, "privacy-self-other@example.invalid", 0)
}

func TestAnAdminDeletionForgetsTheTicketsAndKeepsTheAuditLog(t *testing.T) {
	env := newSyncHostEnv(t)
	started := time.Now().UTC().Add(-time.Second)
	account := forgottenAccount{id: "privacy-admin-delete", email: "privacy-admin-delete@example.invalid"}
	env.seedAccount(account.id, false)
	env.verifyEmail(account.id)
	env.seedSupportHistory(account, "privacy-admin-other@example.invalid")
	super := env.seedAdmin("privacy-delete-super", adminstore.RoleSuper)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_beta_eligibility SET status = 'revoked' WHERE email = $1`, account.email); err != nil {
		t.Fatal(err)
	}
	if recorder := env.adminCall(super, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+account.id+"/suspend", map[string]any{"reason": "abuse"}); recorder.Code != http.StatusNoContent {
		t.Fatalf("suspend = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := env.adminCall(super, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/"+account.id, nil); recorder.Code != http.StatusNoContent {
		t.Fatalf("admin delete = %d %s", recorder.Code, recorder.Body.String())
	}
	env.assertSupportHistoryForgotten(account, "privacy-admin-other@example.invalid", 1)
	if kept := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2 AND action IN ('user.suspend', 'user.delete')`, account.id); kept != 2 {
		t.Fatalf("the audit log kept %d entries about the deleted account, want 2", kept)
	}
	report, err := adminstore.VerifyAuditChain(context.Background(), env.db)
	if err != nil || !report.Verified {
		t.Fatalf("audit chain = %+v %v", report, err)
	}
}

func TestStoredRateLimitKeysHoldNoClientAddress(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	const pepper = "fictional-rate-limit-pepper-0123456789"
	service := &api{
		config:  Config{Accounts: store, AdminIPPepper: pepper},
		limits:  &authLimiter{attempts: map[string]*limitEntry{}, recency: list.New()},
		refused: newRefusals(),
	}
	operation := "privacy-limit-" + time.Now().Format("150405.000000000")
	cleanup := func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_rate_limits WHERE key LIKE $1`, operation+":%")
	}
	cleanup()
	t.Cleanup(cleanup)
	allow := func(remoteAddr string) bool {
		request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
		request.RemoteAddr = remoteAddr
		return service.allowRequest(httptest.NewRecorder(), request, operation, 2, time.Minute)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if !allow("198.51.100.23:40000") {
			t.Fatalf("attempt %d from one client was refused", attempt)
		}
	}
	if allow("198.51.100.23:40001") {
		t.Fatal("a third attempt from the same client was allowed")
	}
	if !allow("198.51.100.24:40000") {
		t.Fatal("another client shared the first client's limit")
	}
	if !allow("[2001:db8:7:1::1]:40000") || !allow("[2001:db8:7:1::2]:40000") || allow("[2001:db8:7:1::3]:40000") {
		t.Fatal("two addresses in one IPv6 /64 did not share a limit")
	}
	if !allow("[2001:db8:7:2::1]:40000") {
		t.Fatal("another IPv6 /64 shared the limit")
	}
	rows, err := store.DB().QueryContext(ctx, `SELECT key FROM sesame_rate_limits WHERE key LIKE $1`, operation+":%")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	keys := 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys++
		for _, address := range []string{"198.51.100", "2001:db8", "db8:7"} {
			if strings.Contains(key, address) {
				t.Fatalf("the rate limit key %q holds the address %q", key, address)
			}
		}
		if strings.HasSuffix(key, adminstore.HashIP("198.51.100.23", pepper)[:32]) {
			t.Fatalf("the rate limit key %q matches the admin audit hash of the same address", key)
		}
		if !strings.HasPrefix(key, operation+":client:") || len(key) != len(operation)+len(":client:")+32 {
			t.Fatalf("the rate limit key %q is not a hashed client key", key)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if keys != 4 {
		t.Fatalf("rate limit keys = %d, want one per client and one per /64", keys)
	}
}

func TestDeletingAnUnverifiedAccountKeepsTicketsSentFromItsAddress(t *testing.T) {
	env := newSyncHostEnv(t)
	account := forgottenAccount{id: "privacy-unverified-delete", email: "privacy-unverified-delete@example.invalid"}
	env.seedAccount(account.id, false)
	env.seedSupportHistory(account, "privacy-unverified-other@example.invalid")
	if recorder := env.deleteAccountAs(t, env.api.config.Sync, account.id); recorder.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", recorder.Code, recorder.Body.String())
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var value int
		if err := env.db.QueryRowContext(context.Background(), query, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if left := count(`SELECT COUNT(*) FROM sesame_support_requests WHERE id = $1`, account.id+"-linked"); left != 0 {
		t.Fatal("the ticket the account itself opened was kept")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE support_message_id IS NULL AND kind = 'support-reply' AND to_email = $1`, account.email); left != 0 {
		t.Fatal("the reply email of the account's own ticket was kept")
	}
	for table, column := range map[string]string{"sesame_support_requests": "id", "sesame_support_messages": "ticket_id", "sesame_support_notes": "ticket_id", "sesame_support_access_links": "ticket_id"} {
		if left := count(`SELECT COUNT(*) FROM `+table+` WHERE `+column+` = $1`, account.id+"-typed"); left != 1 {
			t.Fatalf("%s lost a ticket sent from an address the account never proved it owns", table)
		}
	}
	if left := count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE support_message_id = $1`, account.id+"-typed-reply"); left != 1 {
		t.Fatal("the reply email of a ticket from an unproved address was deleted")
	}
	if left := count(`SELECT COUNT(*) FROM sesame_beta_eligibility WHERE email = $1 AND status = 'eligible' AND registered_at IS NULL`, account.email); left != 1 {
		t.Fatal("an unverified account's deletion did not make its address eligible again")
	}
}
