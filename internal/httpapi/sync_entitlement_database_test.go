package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/syncproto"
)

func (e *syncHostEnv) seedAdmin(id string, role adminstore.Role) adminstore.Account {
	e.t.Helper()
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_admin_accounts WHERE id = $1`, id); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'fictional-test-hash', $3, TRUE)`, id, id+"@example.invalid", string(role)); err != nil {
		e.t.Fatalf("seed admin %s: %v", id, err)
	}
	e.t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_admin_sessions WHERE admin_id = $1`, id)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = $1`, id)
	})
	return adminstore.Account{ID: id, Email: id + "@example.invalid", Role: role}
}

func (e *syncHostEnv) adminCall(actor adminstore.Account, authenticatedAt time.Time, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	token := fmt.Sprintf("sync-licence-admin-%s-%d", actor.ID, time.Now().UnixNano())
	if err := e.admin.CreateSession(context.Background(), actor, adminstore.HashToken(token), "", "sync-licence-test", time.Now().UTC().Add(time.Hour), time.Now().UTC().UnixNano()); err != nil {
		e.t.Fatalf("create admin session: %v", err)
	}
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_admin_sessions SET authenticated_at = $2 WHERE token_hash = $1`, adminstore.HashToken(token), authenticatedAt); err != nil {
		e.t.Fatal(err)
	}
	var request *http.Request
	if body == nil {
		request = httptest.NewRequest(method, path, nil)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		request = httptest.NewRequest(method, path, bytes.NewReader(encoded))
		request.Header.Set("Content-Type", "application/json")
	}
	request.RemoteAddr = e.nextIP()
	request.Header.Set("Origin", "https://admin.example.invalid")
	request.Header.Set("X-Sesame-CSRF", "test-csrf")
	request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: adminCSRFCookie, Value: "test-csrf"})
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	e.keepBody(recorder)
	return recorder
}

func (e *syncHostEnv) auditCount(action, accountID string) int {
	e.t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE action = $1 AND target_id = $2`, action, accountID).Scan(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func syncErrorBody(t *testing.T, recorder *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode %q: %v", recorder.Body.String(), err)
	}
	return payload.Error.Code, payload.Error.Message
}

func TestEveryConfirmedAccountSyncsForFreeUnderTheProjectProfile(t *testing.T) {
	env := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
	account := env.newAccount("sync-free-confirmed", false)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET beta_access = FALSE, email_verified_at = NOW() WHERE id = $1`, account.id); err != nil {
		t.Fatal(err)
	}
	if created := env.createVault(account, "vaultSyncFree0000001"); created.Code != http.StatusCreated {
		t.Fatalf("a confirmed account with no licence could not create a vault: %d %s", created.Code, created.Body.String())
	}
	for operation := range syncLimits {
		if recorder, _, ok := env.authenticate(operation, account.token, env.nextIP()); !ok {
			t.Fatalf("%s was refused without a licence: %d %s", operation, recorder.Code, recorder.Body.String())
		}
	}
}

func (e *syncHostEnv) openSignUp() {
	e.t.Helper()
	for key, value := range map[string]string{"registration_mode": "public", "desktop_linking_enabled": "true"} {
		var before sql.NullString
		if err := e.db.QueryRowContext(context.Background(), `SELECT (SELECT value FROM sesame_feature_flags WHERE key = $1)`, key).Scan(&before); err != nil {
			e.t.Fatalf("read the %s flag: %v", key, err)
		}
		if _, err := e.db.ExecContext(context.Background(), `INSERT INTO sesame_feature_flags (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = $2`, key, value); err != nil {
			e.t.Fatalf("set the %s flag: %v", key, err)
		}
		e.t.Cleanup(func() {
			query, arguments := `UPDATE sesame_feature_flags SET value = $2 WHERE key = $1`, []any{key, before.String}
			if !before.Valid {
				query, arguments = `DELETE FROM sesame_feature_flags WHERE key = $1`, []any{key}
			}
			if _, err := e.db.ExecContext(context.Background(), query, arguments...); err != nil {
				e.t.Errorf("put the %s flag back: %v", key, err)
			}
		})
	}
}

func TestAFreshAccountFromEitherSignUpRouteConnectsDesktopsAndSyncs(t *testing.T) {
	emails := &preHijackEmails{links: map[string]string{}, bodies: map[string]string{}}
	env := newSyncHostEnv(t, func(config *Config) {
		config.DeploymentProfile = DeploymentProfileProject
		config.EmailSender = emails
		config.RegisterWorkBits = WorkProofOff
		config.Names = openTestNames(t, config.Accounts.(*accounts.PostgresStore).DB())
		config.SessionDuration = time.Hour
		config.RecentAuthDuration = 10 * time.Minute
		config.AllowedOrigin, config.WebBaseURL = preHijackOrigin, preHijackOrigin
	})
	env.openSignUp()
	web := &preHijackEnv{config: env.config, handler: env.handler, store: env.accounts, db: env.db, emails: emails, ipPrefix: env.ipPrefix + "9"}
	t.Cleanup(func() {
		if err := forgetClientRateLimits(env.db, env.config.AdminIPPepper, numberedAddresses(web.ipPrefix, atomic.LoadInt64(&web.ipCounter))...); err != nil {
			t.Error(err)
		}
	})
	for _, signUp := range []struct {
		name string
		run  func(client *preHijackClient) string
	}{
		{"username", func(client *preHijackClient) string {
			return web.signUpWithUsername(t, client, uniqueUsername("fresh")).User.ID
		}},
		{"email", func(client *preHijackClient) string {
			email := web.uniqueEmail("fresh")
			accountID, _ := web.registerAccount(t, client, email)
			web.deleteAccountOnCleanup(t, accountID)
			web.verifyOwner(t, client, email)
			web.recoverPassword(t, client, email, ownerPassword)
			return accountID
		}},
	} {
		t.Run(signUp.name, func(t *testing.T) {
			client := newPreHijackClient(t, web)
			accountID := signUp.run(client)
			connect := func(signingID string) syncHostAccount {
				linked := client.redeemDesktopCode(client.issueDesktopCode(t))
				if linked.Code != http.StatusCreated {
					t.Fatalf("connect a desktop = %d: %s", linked.Code, linked.Body.String())
				}
				var connection struct {
					AccessToken string `json:"accessToken"`
				}
				decodeBody(t, linked, &connection)
				_, key, err := ed25519.GenerateKey(rand.Reader)
				if err != nil {
					t.Fatal(err)
				}
				return syncHostAccount{id: accountID, token: connection.AccessToken, signingID: "device" + strings.Repeat(signingID, 15), key: key}
			}
			devices := &syncMailFixture{env: env, owner: connect("a"), newcomer: connect("b"), vaultID: "vaultFresh" + signUp.name + "00001", accountID: accountID}
			devices.createVault()
			devices.pairNewcomer()
			entry, keyPackage := devices.addEntry(2, devices.created.Digest())
			if approved := devices.call(devices.owner, http.MethodPost, "/v1/sync/devices", map[string]any{"entry": entry, "package": syncMailPackage(keyPackage)}); approved != http.StatusCreated {
				t.Fatalf("approve the second desktop = %d", approved)
			}
			if activated := devices.call(devices.newcomer, http.MethodPost, "/v1/sync/activate", map[string]any{"packageDigest": keyPackage.Digest()}); activated != http.StatusNoContent {
				t.Fatalf("activate the second desktop = %d", activated)
			}
			ciphertext := bytes.Repeat([]byte{9}, 1024)
			digest := sha256.Sum256(ciphertext)
			header := syncproto.SignHeader(devices.newcomer.key, syncproto.Header{
				Version: syncproto.VersionV3, VaultID: devices.vaultID, DeviceID: devices.newcomer.signingID, Revision: 1,
				VaultEpoch: 1, DeviceListIndex: 2, DeviceListDigest: entry.Digest(),
				CiphertextDigest: syncMailB64(digest[:]), CiphertextLength: uint64(len(ciphertext)),
				Nonce: syncMailB64(bytes.Repeat([]byte{5}, syncproto.XChaChaNonceBytes)),
			})
			if uploaded := env.signed(devices.newcomer, http.MethodPost, "/v1/sync/snapshots", map[string]any{"header": header, "ciphertext": syncMailB64(ciphertext)}); uploaded.Code != http.StatusCreated {
				t.Fatalf("upload from the second desktop = %d: %s", uploaded.Code, uploaded.Body.String())
			}
		})
	}
}

func TestAnUnconfirmedAccountCannotStartOrUploadAVault(t *testing.T) {
	env := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
	account := env.newAccount("sync-free-unconfirmed", false)
	created := env.createVault(account, "vaultSyncFree0000002")
	code, message := syncErrorBody(t, created)
	if created.Code != http.StatusPaymentRequired || code != "sync_not_entitled" || !strings.Contains(message, "Verify the email address") {
		t.Fatalf("refusal = %d %s %q", created.Code, code, message)
	}
	var vaults int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_sync3_vaults`).Scan(&vaults); err != nil || vaults != 0 {
		t.Fatalf("a refused vault was stored: %d %v", vaults, err)
	}
	refused := 0
	for operation, limit := range syncLimits {
		_, _, ok := env.authenticate(operation, account.token, env.nextIP())
		if ok == limit.needsEntitlement {
			t.Fatalf("%s allowed = %v", operation, ok)
		}
		if !ok {
			refused++
		}
	}
	if refused != 4 {
		t.Fatalf("%d operations were refused, want the four that create, pair, approve and upload", refused)
	}
}

func TestTheOperatorProfileKeepsTheBetaAccessRuleForSync(t *testing.T) {
	env := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileOperator })
	beta := env.newAccount("sync-plan-beta-operator", false)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET beta_access = TRUE, email_verified_at = NOW() WHERE id = $1`, beta.id); err != nil {
		t.Fatal(err)
	}
	if created := env.createVault(beta, "vaultSyncOperator001"); created.Code != http.StatusCreated {
		t.Fatalf("an operator deployment refused a verified beta account: %d %s", created.Code, created.Body.String())
	}
	licensed := env.newAccount("sync-plan-licence-operator", false)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET beta_access = FALSE, email_verified_at = NOW() WHERE id = $1`, licensed.id); err != nil {
		t.Fatal(err)
	}
	if recorder, _, ok := env.authenticate("upload", licensed.token, env.nextIP()); ok || recorder.Code != http.StatusPaymentRequired || !strings.Contains(recorder.Body.String(), "sync_not_entitled") {
		t.Fatalf("an operator account with neither beta access nor a licence = %d", recorder.Code)
	}
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO sesame_licences (id, account_id, product, status) VALUES ($1, $2, 'desktop', 'active')`, licensed.id+"-any", licensed.id); err != nil {
		t.Fatal(err)
	}
	if recorder, _, ok := env.authenticate("upload", licensed.token, env.nextIP()); !ok {
		t.Fatalf("an operator account with an active licence was refused: %d", recorder.Code)
	}
}

func TestAnAdministratorGrantsAndEndsASyncLicenceWithStepUpAndAudit(t *testing.T) {
	env := newSyncHostEnv(t, func(config *Config) {
		config.DeploymentProfile = DeploymentProfileProject
		config.AdminStepUpTTL = time.Minute
	})
	account := env.newAccount("sync-plan-grant", false)
	ctx := context.Background()
	if _, err := env.db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, account.id); err != nil {
		t.Fatal(err)
	}
	billing := env.seedAdmin("sync-plan-billing-admin", adminstore.RoleBilling)
	support := env.seedAdmin("sync-plan-support-admin", adminstore.RoleSupport)
	path := "/v1/admin/users/" + account.id + "/sync-licence"

	stale := env.adminCall(billing, time.Now().UTC().Add(-10*time.Minute), http.MethodPost, path, map[string]any{})
	if stale.Code != http.StatusForbidden || errorCode(t, stale) != "admin_step_up_required" {
		t.Fatalf("a grant without step-up = %d %s", stale.Code, stale.Body.String())
	}
	forbidden := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{})
	if forbidden.Code != http.StatusForbidden || errorCode(t, forbidden) != "admin_forbidden" {
		t.Fatalf("a support administrator granted a licence: %d %s", forbidden.Code, forbidden.Body.String())
	}
	past := env.adminCall(billing, time.Now().UTC(), http.MethodPost, path, map[string]any{"expiresAt": time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)})
	if past.Code != http.StatusBadRequest {
		t.Fatalf("a grant ending in the past = %d %s", past.Code, past.Body.String())
	}
	missing := env.adminCall(billing, time.Now().UTC(), http.MethodPost, "/v1/admin/users/sync-plan-nobody/sync-licence", map[string]any{})
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a grant for a missing account = %d %s", missing.Code, missing.Body.String())
	}
	if count := env.auditCount("user.sync_licence.grant", account.id); count != 0 {
		t.Fatalf("refused grants wrote %d audit rows", count)
	}

	ends := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	granted := env.adminCall(billing, time.Now().UTC(), http.MethodPost, path, map[string]any{"expiresAt": ends.Format(time.RFC3339)})
	if granted.Code != http.StatusNoContent {
		t.Fatalf("grant = %d %s", granted.Code, granted.Body.String())
	}
	if count := env.auditCount("user.sync_licence.grant", account.id); count != 1 {
		t.Fatalf("the grant wrote %d audit rows, want 1", count)
	}
	var stored time.Time
	if err := env.db.QueryRowContext(ctx, `SELECT expires_at FROM sesame_licences WHERE account_id = $1 AND product = 'sync' AND source = 'manual' AND status = 'active'`, account.id).Scan(&stored); err != nil {
		t.Fatalf("read the granted licence: %v", err)
	}
	if !stored.Equal(ends) {
		t.Fatalf("the licence ends %v, want %v", stored, ends)
	}

	ended := env.adminCall(billing, time.Now().UTC(), http.MethodDelete, path, nil)
	if ended.Code != http.StatusNoContent {
		t.Fatalf("end = %d %s", ended.Code, ended.Body.String())
	}
	if count := env.auditCount("user.sync_licence.end", account.id); count != 1 {
		t.Fatalf("ending wrote %d audit rows, want 1", count)
	}
	if again := env.adminCall(billing, time.Now().UTC(), http.MethodDelete, path, nil); again.Code != http.StatusNotFound {
		t.Fatalf("ending a licence twice = %d", again.Code)
	}
	var status string
	if err := env.db.QueryRowContext(ctx, `SELECT status FROM sesame_licences WHERE id IN (SELECT id FROM sesame_licences WHERE account_id = $1 AND source = 'manual')`, account.id).Scan(&status); err != nil || status != "revoked" {
		t.Fatalf("the ended licence is %q, %v", status, err)
	}
	if report, err := adminstore.VerifyAuditChain(ctx, env.db); err != nil || !report.Verified {
		t.Fatalf("the audit chain does not verify: %+v %v", report, err)
	}
}
