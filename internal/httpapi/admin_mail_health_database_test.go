package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/mailhealth"
	"usesesame.app/backend/internal/testdb"
)

const testMailHealthSecret = "fictional mail health secret for these tests"

func mailHealthCall(handler http.Handler, method, path, header, secret, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = "192.0.2.1:1234"
	if secret != "" {
		request.Header.Set(header, secret)
	}
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestMailHealthSecretOpensOneRoute(t *testing.T) {
	var health *mailhealth.Store
	handler, store, _, _ := newMailHTTPTestEnv(t, func(config *Config) {
		health = mailhealth.NewStore(config.Accounts.(*accounts.PostgresStore).DB())
		config.MailHealth, config.MailHealthSecret = health, testMailHealthSecret
	})
	clear := func() {
		if _, err := store.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours`); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	const path = "/v1/internal/mail/health"
	reading := fmt.Sprintf(`{"sampledAt":%d,"queued":3}`, time.Now().Unix())
	for _, attempt := range []struct{ name, header, secret string }{
		{"no secret", mailHealthAuthHeader, ""},
		{"a wrong secret", mailHealthAuthHeader, strings.Repeat("x", len(testMailHealthSecret))},
		{"the Mail secret", mailHealthAuthHeader, testMailInternalSecret},
		{"the Mail secret in its own header", mailInternalAuthHeader, testMailInternalSecret},
		{"the health secret in the Mail header", mailInternalAuthHeader, testMailHealthSecret},
	} {
		if response := mailHealthCall(handler, http.MethodPost, path, attempt.header, attempt.secret, reading); response.Code != http.StatusUnauthorized {
			t.Fatalf("%s answered %d %s", attempt.name, response.Code, response.Body)
		}
	}
	plain := httptest.NewRequest(http.MethodPost, path, strings.NewReader(reading))
	plain.RemoteAddr = "192.0.2.1:1234"
	plain.Header.Set(mailHealthAuthHeader, testMailHealthSecret)
	plain.Header.Set("Content-Type", "text/plain")
	refused := httptest.NewRecorder()
	handler.ServeHTTP(refused, plain)
	if refused.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("a reading sent as text answered %d %s", refused.Code, refused.Body)
	}
	oversized := reading + strings.Repeat(" ", 4097-len(reading))
	if response := mailHealthCall(handler, http.MethodPost, path, mailHealthAuthHeader, testMailHealthSecret, oversized); response.Code != http.StatusBadRequest {
		t.Fatalf("a reading past the size limit answered %d %s", response.Code, response.Body)
	}
	if report, err := health.Report(context.Background(), time.Now()); err != nil || report.Current != nil || len(report.Hours) != 0 {
		t.Fatalf("a refused reading was saved: %+v, %+v, %v", report.Current, report.Hours, err)
	}
	for _, step := range []struct {
		body string
		code int
	}{{reading, http.StatusNoContent}, {reading, http.StatusConflict}, {`{"sampledAt":1,"address":"mira@harbour.example"}`, http.StatusBadRequest}, {strings.Repeat(" ", 4097), http.StatusBadRequest}} {
		if response := mailHealthCall(handler, http.MethodPost, path, mailHealthAuthHeader, testMailHealthSecret, step.body); response.Code != step.code {
			t.Fatalf("%.60s answered %d %s", step.body, response.Code, response.Body)
		} else if step.code == http.StatusConflict && !strings.Contains(response.Body.String(), `"stale_mail_health"`) {
			t.Fatalf("a repeated reading answered %s", response.Body)
		}
	}

	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/internal/mail/directory/subject/fictional-subject", ""},
		{http.MethodGet, "/v1/internal/mail/directory/recipient?address=mira@mail.example.test", ""},
		{http.MethodPost, "/v1/internal/mail/directory/app-password/verify", `{"login":"mira@mail.example.test","password":"fictional"}`},
		{http.MethodPost, "/v1/internal/mail/mta-hook", `{}`},
		{http.MethodPost, "/v1/internal/mail/feedback", `{}`},
		{http.MethodGet, "/v1/internal/mail/deletions", ""},
		{http.MethodDelete, "/v1/internal/mail/deletions/mdel_0123456789abcdef", ""},
		{http.MethodPost, "/v1/internal/mail/deletions/leftovers", `{"addresses":[]}`},
	} {
		for _, header := range []string{mailInternalAuthHeader, mailHealthAuthHeader} {
			if response := mailHealthCall(handler, route.method, route.path, header, testMailHealthSecret, route.body); response.Code != http.StatusUnauthorized || errorCode(t, response) != "unauthorized" {
				t.Fatalf("the health secret opened %s %s: %d %s", route.method, route.path, response.Code, response.Body)
			}
		}
	}
}

func TestMailHealthNeedsEveryPart(t *testing.T) {
	whole := Config{DeploymentProfile: DeploymentProfileProject, MailDir: &maildir.Service{}, MailHealth: &mailhealth.Store{}, MailHealthSecret: testMailHealthSecret}
	if !whole.recordsMailHealth() {
		t.Fatal("a whole configuration records nothing")
	}
	for name, remove := range map[string]func(*Config){
		"the project profile": func(config *Config) { config.DeploymentProfile = DeploymentProfileOperator },
		"the Mail directory":  func(config *Config) { config.MailDir = nil },
		"the store":           func(config *Config) { config.MailHealth = nil },
		"the secret":          func(config *Config) { config.MailHealthSecret = "" },
	} {
		config := whole
		remove(&config)
		if config.recordsMailHealth() {
			t.Errorf("readings are recorded without %s", name)
		}
	}
}

func TestMailHealthSaysWhenAReadingCannotBeSaved(t *testing.T) {
	handler, _, _, _ := newMailHTTPTestEnv(t, func(config *Config) {
		closed, err := accounts.Open(context.Background(), testdb.URL(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := closed.Close(); err != nil {
			t.Fatal(err)
		}
		config.MailHealth, config.MailHealthSecret = mailhealth.NewStore(closed.DB()), testMailHealthSecret
	})
	reading := fmt.Sprintf(`{"sampledAt":%d,"queued":3}`, time.Now().Unix())
	response := mailHealthCall(handler, http.MethodPost, "/v1/internal/mail/health", mailHealthAuthHeader, testMailHealthSecret, reading)
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "mail_health_unavailable" {
		t.Fatalf("a reading that could not be saved answered %d %s", response.Code, response.Body)
	}
}

func TestMailHealthStaysOffWithoutASecret(t *testing.T) {
	handler, _, _, _ := newMailHTTPTestEnv(t, func(config *Config) {
		config.MailHealth = mailhealth.NewStore(config.Accounts.(*accounts.PostgresStore).DB())
	})
	reading := fmt.Sprintf(`{"sampledAt":%d,"queued":3}`, time.Now().Unix())
	if response := mailHealthCall(handler, http.MethodPost, "/v1/internal/mail/health", mailHealthAuthHeader, "", reading); response.Code != http.StatusNotFound {
		t.Fatalf("a server without the secret answered %d %s", response.Code, response.Body)
	}
}

func TestMailHealthIsForSystemReaders(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	admins, err := adminstore.Open(ctx, testdb.URL(t), bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admins.Close() })
	health := mailhealth.NewStore(store.DB())
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours; DELETE FROM sesame_mail_deletions;
		INSERT INTO sesame_mail_deletions (address, deleted_at) VALUES ('gone@mail.example.test', NOW() - INTERVAL '2 hours')`); err != nil {
		t.Fatal(err)
	}
	reading, err := mailhealth.Parse(fmt.Appendf(nil, `{"sampledAt":%d,"queued":37}`, time.Now().Unix()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := health.Record(ctx, reading); err != nil {
		t.Fatal(err)
	}
	directory, err := maildir.New(store.DB(), maildir.Config{PrimaryDomain: "mail.example.test", Names: openTestNames(t, store.DB()), SubjectPepper: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	config := Config{DeploymentProfile: DeploymentProfileProject, Admin: admins, AdminOrigin: "https://admin.example.invalid",
		MailDir: directory, MailHealth: health, MailHealthSecret: testMailHealthSecret}
	read := func(config Config, role adminstore.Role) *httptest.ResponseRecorder {
		admin := adminstore.Account{ID: "mail-health-" + string(role), Email: string(role) + "@example.invalid", Role: role}
		if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'test', $3, TRUE) ON CONFLICT DO NOTHING`, admin.ID, admin.Email, role); err != nil {
			t.Fatal(err)
		}
		token := fmt.Sprintf("mail-health-%s-%d", role, time.Now().UnixNano())
		if err := admins.CreateSession(ctx, admin, adminstore.HashToken(token), "", "test", time.Now().UTC().Add(time.Hour), time.Now().UTC().UnixNano()); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/v1/admin/mail/health", nil)
		request.Header.Set("Origin", "https://admin.example.invalid")
		request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
		response := httptest.NewRecorder()
		New(config).ServeHTTP(response, request)
		return response
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(ctx, `DELETE FROM sesame_admin_accounts WHERE id LIKE 'mail-health-%'; DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours; DELETE FROM sesame_mail_deletions`)
	})
	for role, allowed := range map[adminstore.Role]bool{
		adminstore.RoleSuper: true, adminstore.RoleOps: true, adminstore.RoleReadonly: true, adminstore.RoleSupport: false, adminstore.RoleBilling: false,
	} {
		response := read(config, role)
		shown := strings.Contains(response.Body.String(), `"queued":37`)
		if allowed != (response.Code == http.StatusOK) || allowed != shown || (allowed && response.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("%s got %d %s", role, response.Code, response.Body)
		}
		if !allowed {
			continue
		}
		var answer struct {
			Configured bool
			Current    map[string]any
			Deletions  struct{ Waiting, OldestAgeSeconds int }
			Hours      []map[string]any
		}
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		delete(answer.Current, "freshForMs")
		current := map[string]any{"sampledAt": reading.SampledAt.Format(time.RFC3339), "queued": 37.0, "problems": []any{"incomplete"}}
		hours := []map[string]any{{"hour": reading.SampledAt.Truncate(time.Hour).Format(time.RFC3339), "readings": 1.0, "queuedPeak": 37.0}}
		if !answer.Configured || !reflect.DeepEqual(answer.Current, current) || !reflect.DeepEqual(answer.Hours, hours) ||
			answer.Deletions.Waiting != 1 || answer.Deletions.OldestAgeSeconds < 7200 || answer.Deletions.OldestAgeSeconds > 7260 {
			t.Fatalf("%s reads %s", role, response.Body)
		}
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours`); err != nil {
		t.Fatal(err)
	}
	if response := read(config, adminstore.RoleSuper); !strings.Contains(response.Body.String(), `"current":null`) || !strings.Contains(response.Body.String(), `"hours":[]`) {
		t.Fatalf("before the first reading the answer is %s", response.Body)
	}
	whole := fmt.Sprintf(`{"sampledAt":%d,"queued":3,"overdueSeconds":12,"mailboxBytes":4096,"diskUsedBytes":60,"diskTotalBytes":200,"backupAgeSeconds":600,"certificateDaysLeft":40}`, time.Now().Unix())
	if response := mailHealthCall(New(config), http.MethodPost, "/v1/internal/mail/health", mailHealthAuthHeader, testMailHealthSecret, whole); response.Code != http.StatusNoContent {
		t.Fatalf("a whole reading answered %d %s", response.Code, response.Body)
	}
	if response := read(config, adminstore.RoleSuper); !strings.Contains(response.Body.String(), `"problems":[]`) {
		t.Fatalf("a healthy reading is shown as %s", response.Body)
	}
	closed, err := accounts.Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	config.MailHealth = mailhealth.NewStore(closed.DB())
	if response := read(config, adminstore.RoleSuper); response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "mail_health_unavailable" {
		t.Fatalf("Mail health that could not be read answered %d %s", response.Code, response.Body)
	}
	config.MailHealthSecret = ""
	if response := read(config, adminstore.RoleSuper); response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"configured":false,"outgoingPause":null}` {
		t.Fatalf("a server without a collector says %s", response.Body)
	}
}
