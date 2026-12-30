package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
)

const (
	diagnosticsPath          = "/v1/support/diagnostics"
	diagnosticsRefusalBody   = `{"error":{"code":"invalid_diagnostics_report","message":"The diagnostics report was refused."}}`
	diagnosticsCanaryAgent   = "FictionalCanaryAgent/9.9 (diagnostics canary)"
	diagnosticsAccountEmail  = "diagnostics-owner@example.invalid"
	diagnosticsOtherEmail    = "diagnostics-other@example.invalid"
	diagnosticsReportPattern = `^SD-[0-9A-HJKMNP-TV-Z]{5}-[0-9A-HJKMNP-TV-Z]{5}$`
)

var diagnosticsReportCodePattern = regexp.MustCompile(diagnosticsReportPattern)

type diagnosticsTestEnv struct {
	*supportTestEnv
}

func newDiagnosticsTestEnv(t *testing.T, options ...func(*Config)) *diagnosticsTestEnv {
	t.Helper()
	env := &diagnosticsTestEnv{newSupportTestEnv(t, options...)}
	env.clearDiagnostics(t)
	t.Cleanup(func() { env.clearDiagnostics(t) })
	return env
}

func (e *diagnosticsTestEnv) clearDiagnostics(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_diagnostics_reports`); err != nil {
		t.Fatalf("clear diagnostics reports: %v", err)
	}
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_rate_limits WHERE key LIKE 'diagnostics-%'`); err != nil {
		t.Fatalf("clear diagnostics rate limits: %v", err)
	}
}

func (e *diagnosticsTestEnv) linkDesktop(t *testing.T, accountID string) (string, string) {
	t.Helper()
	ctx := context.Background()
	_, codeHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	var generation int64
	if err := e.db.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&generation); err != nil {
		t.Fatalf("read account security generation: %v", err)
	}
	if _, err := e.accountStore.CreateOrReplaceDesktopLink(ctx, accountID, generation, codeHash, time.Now().UTC().Add(10*time.Minute)); err != nil {
		t.Fatalf("create the link code: %v", err)
	}
	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	connection, err := e.accountStore.RedeemDesktopLink(ctx, codeHash, "Fictional desktop", tokenHash, time.Now().UTC().Add(90*24*time.Hour))
	if err != nil {
		t.Fatalf("redeem the link: %v", err)
	}
	return token, connection.DeviceID
}

func (e *diagnosticsTestEnv) rawRequest(method, path, contentType string, body []byte, options ...func(*http.Request)) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	request.RemoteAddr = e.nextIP() + ":40000"
	for _, option := range options {
		option(request)
	}
	response := httptest.NewRecorder()
	e.handler.ServeHTTP(response, request)
	return response
}

func (e *diagnosticsTestEnv) send(t *testing.T, body any, options ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode report: %v", err)
	}
	return e.rawRequest(http.MethodPost, diagnosticsPath, "application/json", encoded, options...)
}

func (e *diagnosticsTestEnv) reportCount(t *testing.T) int {
	t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_diagnostics_reports`).Scan(&count); err != nil {
		t.Fatalf("count reports: %v", err)
	}
	return count
}

func desktopBearer(token string) func(*http.Request) {
	return func(request *http.Request) { request.Header.Set("Authorization", "Sesame "+token) }
}

func fromAddress(address string) func(*http.Request) {
	return func(request *http.Request) { request.RemoteAddr = address + ":40000" }
}

func validDiagnosticsReport() map[string]any {
	now := time.Now().UTC().Unix()
	return map[string]any{
		"format":       "sesame-diagnostics-v1",
		"appVersion":   "0.6.1",
		"platform":     "linux",
		"syncState":    "set_up",
		"droppedLines": 0,
		"events": []any{
			map[string]any{"timestamp": now - 120, "session": "k3J9fictional", "operation": "sync", "code": "sync_busy", "level": "warn", "crashSite": uint64(1234567890)},
			map[string]any{"timestamp": now - 60, "session": "k3J9fictional", "operation": "vault.unlock", "code": "unlock_ok", "level": "info"},
		},
	}
}

func diagnosticsEvents(report map[string]any) []any {
	return report["events"].([]any)
}

func diagnosticsEvent(report map[string]any, index int) map[string]any {
	return diagnosticsEvents(report)[index].(map[string]any)
}

type diagnosticsReceiptBody struct {
	ReportCode string    `json:"reportCode"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Tied       string    `json:"tied"`
}

func decodeDiagnosticsReceipt(t *testing.T, response *httptest.ResponseRecorder) diagnosticsReceiptBody {
	t.Helper()
	if response.Code != http.StatusCreated {
		t.Fatalf("report status = %d: %s", response.Code, response.Body.String())
	}
	var receipt diagnosticsReceiptBody
	decoder := json.NewDecoder(bytes.NewReader(response.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		t.Fatalf("decode receipt %q: %v", response.Body.String(), err)
	}
	if !diagnosticsReportCodePattern.MatchString(receipt.ReportCode) {
		t.Fatalf("report code %q does not match %s", receipt.ReportCode, diagnosticsReportPattern)
	}
	if !diagnosticCodePattern.MatchString(receipt.ReportCode) {
		t.Fatalf("report code %q does not fit the support diagnosticCode field", receipt.ReportCode)
	}
	if receipt.Tied != "account" && receipt.Tied != "none" {
		t.Fatalf("receipt tied = %q, want account or none", receipt.Tied)
	}
	return receipt
}

type storedDiagnosticsReport struct {
	accountID, deviceID, tiedBy, appVersion, platform, syncState string
	droppedLines                                                 int64
	events                                                       string
	createdAt, expiresAt                                         time.Time
}

func (e *diagnosticsTestEnv) storedReport(t *testing.T, code string) storedDiagnosticsReport {
	t.Helper()
	var stored storedDiagnosticsReport
	if err := e.db.QueryRowContext(context.Background(), `
		SELECT COALESCE(account_id, ''), COALESCE(device_id, ''), tied_by, app_version, platform, COALESCE(sync_state, ''),
		       dropped_lines, events::text, created_at, expires_at
		FROM sesame_diagnostics_reports WHERE report_code = $1`, code).Scan(
		&stored.accountID, &stored.deviceID, &stored.tiedBy, &stored.appVersion, &stored.platform, &stored.syncState,
		&stored.droppedLines, &stored.events, &stored.createdAt, &stored.expiresAt); err != nil {
		t.Fatalf("read stored report %s: %v", code, err)
	}
	return stored
}

func captureDiagnosticsLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	buffer := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func (e *diagnosticsTestEnv) publicTables(t *testing.T) []string {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	return tables
}

func (e *diagnosticsTestEnv) tablesContaining(t *testing.T, needle string) []string {
	t.Helper()
	ctx := context.Background()
	tables := e.publicTables(t)
	if len(tables) < 20 {
		t.Fatalf("listed only %d tables, the scan would prove nothing", len(tables))
	}
	var found []string
	for _, table := range tables {
		var count int
		if err := e.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %q AS row WHERE strpos(row_to_json(row)::text, $1) > 0`, table), needle).Scan(&count); err != nil {
			t.Fatalf("scan table %s: %v", table, err)
		}
		if count > 0 {
			found = append(found, table)
		}
	}
	return found
}

func TestDiagnosticsReportFromALinkedDesktopIsTiedToThatAccountAndDevice(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-desktop", diagnosticsAccountEmail)
	token, deviceID := env.linkDesktop(t, "diagnostics-desktop")
	report := validDiagnosticsReport()

	before := time.Now().UTC()
	receipt := decodeDiagnosticsReceipt(t, env.send(t, report, desktopBearer(token)))
	stored := env.storedReport(t, receipt.ReportCode)

	if stored.tiedBy != "desktop" || stored.accountID != "diagnostics-desktop" || stored.deviceID != deviceID {
		t.Fatalf("tie = %s account %q device %q, want desktop diagnostics-desktop %s", stored.tiedBy, stored.accountID, stored.deviceID, deviceID)
	}
	if stored.appVersion != "0.6.1" || stored.platform != "linux" || stored.syncState != "set_up" || stored.droppedLines != 0 {
		t.Fatalf("stored fields = %+v", stored)
	}
	wantExpiry := stored.createdAt.Add(30 * 24 * time.Hour)
	if !stored.expiresAt.Equal(wantExpiry) {
		t.Fatalf("expires at %s, want created at plus 30 days %s", stored.expiresAt, wantExpiry)
	}
	if receipt.ExpiresAt.Sub(before) < 30*24*time.Hour-time.Minute || receipt.ExpiresAt.Sub(before) > 30*24*time.Hour+time.Minute {
		t.Fatalf("receipt expiry %s is not 30 days after %s", receipt.ExpiresAt, before)
	}
	var events []map[string]any
	if err := json.Unmarshal([]byte(stored.events), &events); err != nil {
		t.Fatalf("decode stored events: %v", err)
	}
	if len(events) != 2 || events[0]["code"] != "sync_busy" || events[0]["crashSite"] != float64(1234567890) || events[1]["operation"] != "vault.unlock" {
		t.Fatalf("stored events = %s", stored.events)
	}
	if _, present := events[1]["crashSite"]; present {
		t.Fatalf("an event without a crash site gained one: %s", stored.events)
	}
}

func TestDiagnosticsReportStoresEventsReEncodedFromParsedValues(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	now := time.Now().UTC().Unix()
	raw := fmt.Sprintf(`{ "events" : [ { "level":"info", "code":"unlock_ok", "operation":"vault.unlock", "session":"k3J9fictional", "timestamp": %d } ],
		"platform":"windows","appVersion":"0.6.1","format":"sesame-diagnostics-v1" }`, now)
	receipt := decodeDiagnosticsReceipt(t, env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", []byte(raw)))
	stored := env.storedReport(t, receipt.ReportCode)
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(stored.events), &raws); err != nil || len(raws) != 1 {
		t.Fatalf("stored events %s: %v", stored.events, err)
	}
	var event map[string]any
	if err := json.Unmarshal(raws[0], &event); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(event))
	for key := range event {
		keys = append(keys, key)
	}
	if len(keys) != 5 {
		t.Fatalf("stored event keys = %v, want exactly timestamp, session, operation, code and level", keys)
	}
	if stored.tiedBy != "none" || stored.accountID != "" || stored.deviceID != "" || stored.syncState != "" {
		t.Fatalf("an anonymous report was stored as %+v", stored)
	}
}

func TestDiagnosticsReportFromASignedInPortalSessionIsTiedToThatAccount(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	session := env.seedAccount(t, "diagnostics-session", diagnosticsAccountEmail)
	receipt := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), supportWebMutation(), supportSession(session)))
	stored := env.storedReport(t, receipt.ReportCode)
	if stored.tiedBy != "session" || stored.accountID != "diagnostics-session" || stored.deviceID != "" {
		t.Fatalf("tie = %+v, want session for diagnostics-session", stored)
	}
}

func TestDiagnosticsReportWebRequestsStillNeedTheAccountOriginAndCSRF(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	session := env.seedAccount(t, "diagnostics-csrf", diagnosticsAccountEmail)
	wrongOrigin := env.send(t, validDiagnosticsReport(), supportSession(session), func(request *http.Request) {
		request.Header.Set("Origin", "https://attacker.example.invalid")
	})
	if wrongOrigin.Code != http.StatusForbidden {
		t.Fatalf("foreign origin status = %d: %s", wrongOrigin.Code, wrongOrigin.Body.String())
	}
	noCSRF := env.send(t, validDiagnosticsReport(), supportSession(session), func(request *http.Request) {
		request.Header.Set("Origin", supportTestOrigin)
	})
	if noCSRF.Code != http.StatusForbidden || errorCode(t, noCSRF) != "invalid_csrf" {
		t.Fatalf("missing CSRF status = %d: %s", noCSRF.Code, noCSRF.Body.String())
	}
	cookieWithoutOrigin := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), supportSession(session)))
	if stored := env.storedReport(t, cookieWithoutOrigin.ReportCode); stored.tiedBy != "none" || stored.accountID != "" {
		t.Fatalf("a session cookie without the website origin and CSRF tied the report: %+v", stored)
	}
	if env.reportCount(t) != 1 {
		t.Fatalf("report count = %d, want only the anonymous one", env.reportCount(t))
	}
}

func TestDiagnosticsReportWithABadOrExpiredCredentialIsAnonymous(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-expired", diagnosticsAccountEmail)
	token, deviceID := env.linkDesktop(t, "diagnostics-expired")
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_desktop_connections SET expires_at = NOW() - INTERVAL '1 minute' WHERE device_id = $1`, deviceID); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]func(*http.Request){
		"expired desktop token":   {desktopBearer(token)},
		"unknown desktop token":   {desktopBearer("fictional-unknown-desktop-token-0123456789")},
		"malformed authorization": {func(request *http.Request) { request.Header.Set("Authorization", "Bearer fictional") }},
		"empty desktop token":     {func(request *http.Request) { request.Header.Set("Authorization", "Sesame ") }},
		"unknown portal session":  {supportWebMutation(), supportSession("fictional-unknown-session")},
		"no credential":           nil,
	}
	for name, options := range cases {
		t.Run(name, func(t *testing.T) {
			receipt := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), options...))
			if stored := env.storedReport(t, receipt.ReportCode); stored.tiedBy != "none" || stored.accountID != "" || stored.deviceID != "" {
				t.Fatalf("stored tie = %+v, want anonymous", stored)
			}
		})
	}
}

func TestDiagnosticsReportFromASuspendedAccountsDesktopIsRefused(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-suspended", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-suspended")
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = 'diagnostics-suspended'`); err != nil {
		t.Fatal(err)
	}
	response := env.send(t, validDiagnosticsReport(), desktopBearer(token))
	if response.Code != http.StatusLocked || errorCode(t, response) != "account_suspended" {
		t.Fatalf("suspended desktop status = %d: %s", response.Code, response.Body.String())
	}
	if env.reportCount(t) != 0 {
		t.Fatal("a suspended account's report was stored")
	}
}

type failingCredentialStore struct {
	*accounts.PostgresStore
	failDesktop bool
	failSession bool
}

func (s failingCredentialStore) DesktopConnectionForToken(ctx context.Context, tokenHash []byte) (accounts.DesktopConnection, error) {
	if s.failDesktop {
		return accounts.DesktopConnection{}, errors.New("fictional database outage")
	}
	return s.PostgresStore.DesktopConnectionForToken(ctx, tokenHash)
}

func (s failingCredentialStore) UserBySession(ctx context.Context, tokenHash []byte) (accounts.User, error) {
	if s.failSession {
		return accounts.User{}, errors.New("fictional database outage")
	}
	return s.PostgresStore.UserBySession(ctx, tokenHash)
}

func TestDiagnosticsReportAnswers503WhenTheCredentialCheckFails(t *testing.T) {
	for _, failure := range []string{"desktop", "session"} {
		t.Run(failure, func(t *testing.T) {
			env := newDiagnosticsTestEnv(t, func(config *Config) {
				store := config.Accounts.(*accounts.PostgresStore)
				config.Accounts = failingCredentialStore{PostgresStore: store, failDesktop: failure == "desktop", failSession: failure == "session"}
			})
			options := []func(*http.Request){desktopBearer("fictional-desktop-token-0123456789abcdef")}
			if failure == "session" {
				options = []func(*http.Request){supportWebMutation(), supportSession("fictional-session-token")}
			}
			response := env.send(t, validDiagnosticsReport(), options...)
			if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "diagnostics_unavailable" {
				t.Fatalf("credential outage status = %d: %s", response.Code, response.Body.String())
			}
			if env.reportCount(t) != 0 {
				t.Fatal("a report was stored although its sender could not be checked")
			}
		})
	}
}

func TestDiagnosticsReportAcceptsTheEdgesOfEachRule(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	cases := map[string]func(map[string]any){
		"no events":          func(report map[string]any) { report["events"] = []any{} },
		"no sync state":      func(report map[string]any) { delete(report, "syncState") },
		"no dropped lines":   func(report map[string]any) { delete(report, "droppedLines") },
		"most dropped lines": func(report map[string]any) { report["droppedLines"] = 100000 },
		"largest crash site": func(report map[string]any) { diagnosticsEvent(report, 0)["crashSite"] = uint64(18446744073709551615) },
		"timestamp almost a day out": func(report map[string]any) {
			diagnosticsEvent(report, 0)["timestamp"] = time.Now().UTC().Add(23 * time.Hour).Unix()
		},
		"earliest timestamp": func(report map[string]any) {
			diagnosticsEvent(report, 0)["timestamp"] = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
		},
		"macos and windows": func(report map[string]any) {
			report["platform"] = "macos"
			report["appVersion"] = "999.0.12"
		},
		"longest names": func(report map[string]any) {
			event := diagnosticsEvent(report, 0)
			event["session"] = "Ab_-" + strings.Repeat("x", 28)
			event["operation"] = "sync." + strings.Repeat("o", 43)
			event["code"] = "a:b-c_d." + strings.Repeat("z", 40)
			report["syncState"] = strings.Repeat("s", 32)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			report := validDiagnosticsReport()
			change(report)
			decodeDiagnosticsReceipt(t, env.send(t, report))
			env.clearDiagnostics(t)
		})
	}
	t.Run("two thousand events from a linked desktop", func(t *testing.T) {
		env.seedAccount(t, "diagnostics-many-events", diagnosticsAccountEmail)
		token, _ := env.linkDesktop(t, "diagnostics-many-events")
		decodeDiagnosticsReceipt(t, env.send(t, reportWithEvents(2000), desktopBearer(token)))
	})
	t.Run("five hundred anonymous events", func(t *testing.T) {
		decodeDiagnosticsReceipt(t, env.send(t, reportWithEvents(500)))
	})
}

func reportWithEvents(count int) map[string]any {
	report := validDiagnosticsReport()
	events := make([]any, count)
	for index := range events {
		events[index] = map[string]any{"timestamp": time.Now().UTC().Unix(), "session": "k3J9abcd", "operation": "sync", "code": "ok", "level": "info"}
	}
	report["events"] = events
	return report
}

func TestAnonymousDiagnosticsReportIsCappedAtFiveHundredEvents(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	assertDiagnosticsRefused(t, env, env.send(t, reportWithEvents(501)))
	env.seedAccount(t, "diagnostics-event-cap", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-event-cap")
	decodeDiagnosticsReceipt(t, env.send(t, reportWithEvents(501), desktopBearer(token)))
}

func (e *diagnosticsTestEnv) seedAnonymousReports(t *testing.T, count int, expiresIn string) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		INSERT INTO sesame_diagnostics_reports (id, report_code, tied_by, app_version, platform, events, expires_at)
		SELECT 'seed-' || $3 || '-' || n, 'SD-' || $3 || lpad((n / 100000)::text, 4, '0') || '-' || lpad((n % 100000)::text, 5, '0'),
		       'none', '0.6.1', 'linux', '[]', NOW() + $2::interval
		FROM generate_series(1, $1) AS n`, count, expiresIn, map[string]string{"1 day": "1", "-1 second": "2"}[expiresIn]); err != nil {
		t.Fatalf("seed anonymous reports: %v", err)
	}
}

func TestStoredAnonymousDiagnosticsReportsHaveAServerWideCeiling(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAnonymousReports(t, accounts.MaxStoredAnonymousDiagnosticsReports-1, "1 day")
	env.seedAnonymousReports(t, 50, "-1 second")
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))

	refused := env.send(t, validDiagnosticsReport())
	if refused.Code != http.StatusTooManyRequests || errorCode(t, refused) != "too_many_attempts" {
		t.Fatalf("report past the anonymous ceiling = %d: %s", refused.Code, refused.Body.String())
	}
	retry, err := strconv.Atoi(refused.Header().Get("Retry-After"))
	if err != nil || retry < 1 || retry > 3600 {
		t.Fatalf("Retry-After = %q, want 1 to 3600 seconds", refused.Header().Get("Retry-After"))
	}
	var anonymous int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_diagnostics_reports WHERE account_id IS NULL AND expires_at > NOW()`).Scan(&anonymous); err != nil {
		t.Fatal(err)
	}
	if anonymous != accounts.MaxStoredAnonymousDiagnosticsReports {
		t.Fatalf("live anonymous reports = %d, want the ceiling %d", anonymous, accounts.MaxStoredAnonymousDiagnosticsReports)
	}

	session := env.seedAccount(t, "diagnostics-ceiling", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-ceiling")
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token)))
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), supportWebMutation(), supportSession(session)))
}

func TestDiagnosticsReportRefusesDuplicateAndCaseVariantKeys(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	valid := mustJSON(t, validDiagnosticsReport())
	bodies := map[string]string{
		"duplicate top level key":          strings.Replace(valid, `"format":"sesame-diagnostics-v1"`, `"format":"sesame-diagnostics-v1","format":"sesame-diagnostics-v1"`, 1),
		"duplicate event key":              strings.Replace(valid, `"code":"sync_busy"`, `"code":"sync_busy","code":"sync_busy"`, 1),
		"duplicate hiding a value":         strings.Replace(valid, `"code":"sync_busy"`, `"code":"jordan.fictional@example.invalid","code":"sync_busy"`, 1),
		"capitalised top level":            strings.Replace(valid, `"format"`, `"Format"`, 1),
		"upper case top level":             strings.Replace(valid, `"appVersion"`, `"APPVERSION"`, 1),
		"lower case event key":             strings.Replace(valid, `"crashSite"`, `"crashsite"`, 1),
		"case variant beside the original": strings.Replace(valid, `"platform":"linux"`, `"platform":"linux","Platform":"linux"`, 1),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			if body == valid {
				t.Fatal("the body was not changed")
			}
			response := env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", []byte(body))
			assertDiagnosticsRefused(t, env, response)
			if strings.Contains(response.Body.String(), "jordan") {
				t.Fatal("the refusal echoed a value")
			}
		})
	}
}

func TestDiagnosticsReportAcceptsOnlyAUTF8JSONContentType(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	body := []byte(mustJSON(t, validDiagnosticsReport()))
	for _, contentType := range []string{"application/json", "application/json; charset=utf-8", "application/json; charset=UTF-8"} {
		decodeDiagnosticsReceipt(t, env.rawRequest(http.MethodPost, diagnosticsPath, contentType, body))
	}
	env.clearDiagnostics(t)
	for _, contentType := range []string{"application/json; charset=iso-8859-1", "application/json; charset=utf-16", "application/json; charset=", "application/json; boundary=fictional", "text/json"} {
		response := env.rawRequest(http.MethodPost, diagnosticsPath, contentType, body)
		if response.Code != http.StatusUnsupportedMediaType || errorCode(t, response) != "json_required" {
			t.Fatalf("%s status = %d: %s", contentType, response.Code, response.Body.String())
		}
	}
	invalid := append([]byte(nil), body...)
	invalid = []byte(strings.Replace(string(invalid), `"sync_busy"`, "\"sync_\xff\"", 1))
	assertDiagnosticsRefused(t, env, env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", invalid))
	if env.reportCount(t) != 0 {
		t.Fatal("a refused content type stored a report")
	}
}

func TestDiagnosticsReportBodyLimitIsExactly256KiB(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	body := mustJSON(t, validDiagnosticsReport())
	limit := 256 * 1024
	atLimit := body + strings.Repeat(" ", limit-len(body))
	if len(atLimit) != limit {
		t.Fatalf("built %d bytes, want %d", len(atLimit), limit)
	}
	decodeDiagnosticsReceipt(t, env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", []byte(atLimit)))
	env.clearDiagnostics(t)
	assertDiagnosticsRefused(t, env, env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", []byte(atLimit+" ")))
}

func assertDiagnosticsRefused(t *testing.T, env *diagnosticsTestEnv, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", response.Code, response.Body.String())
	}
	if strings.TrimSpace(response.Body.String()) != diagnosticsRefusalBody {
		t.Fatalf("refusal body = %s, want the fixed body", response.Body.String())
	}
	if count := env.reportCount(t); count != 0 {
		t.Fatalf("a refused report left %d stored reports", count)
	}
}

func TestDiagnosticsReportRefusesEachShapeViolationWithOneFixedAnswer(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	cases := map[string]func(map[string]any){
		"other format":             func(report map[string]any) { report["format"] = "sesame-diagnostics-v2" },
		"missing format":           func(report map[string]any) { delete(report, "format") },
		"short version":            func(report map[string]any) { report["appVersion"] = "0.6" },
		"long version":             func(report map[string]any) { report["appVersion"] = "0.6.1.2" },
		"prerelease version":       func(report map[string]any) { report["appVersion"] = "0.6.1-beta" },
		"four digit version":       func(report map[string]any) { report["appVersion"] = "1000.0.0" },
		"unknown platform":         func(report map[string]any) { report["platform"] = "android" },
		"capital platform":         func(report map[string]any) { report["platform"] = "Linux" },
		"capital sync state":       func(report map[string]any) { report["syncState"] = "Set_up" },
		"empty sync state":         func(report map[string]any) { report["syncState"] = "" },
		"long sync state":          func(report map[string]any) { report["syncState"] = strings.Repeat("s", 33) },
		"negative dropped lines":   func(report map[string]any) { report["droppedLines"] = -1 },
		"too many dropped lines":   func(report map[string]any) { report["droppedLines"] = 100001 },
		"fractional dropped lines": func(report map[string]any) { report["droppedLines"] = 1.5 },
		"string dropped lines":     func(report map[string]any) { report["droppedLines"] = "3" },
		"missing events":           func(report map[string]any) { delete(report, "events") },
		"null events":              func(report map[string]any) { report["events"] = nil },
		"events object":            func(report map[string]any) { report["events"] = map[string]any{} },
		"early timestamp": func(report map[string]any) {
			diagnosticsEvent(report, 0)["timestamp"] = time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
		},
		"future timestamp": func(report map[string]any) {
			diagnosticsEvent(report, 0)["timestamp"] = time.Now().UTC().Add(25 * time.Hour).Unix()
		},
		"fractional timestamp":    func(report map[string]any) { diagnosticsEvent(report, 0)["timestamp"] = 1795300000.5 },
		"string timestamp":        func(report map[string]any) { diagnosticsEvent(report, 0)["timestamp"] = "1795300000" },
		"missing timestamp":       func(report map[string]any) { delete(diagnosticsEvent(report, 0), "timestamp") },
		"short session":           func(report map[string]any) { diagnosticsEvent(report, 0)["session"] = "k3J9abc" },
		"long session":            func(report map[string]any) { diagnosticsEvent(report, 0)["session"] = strings.Repeat("k", 33) },
		"session with a dot":      func(report map[string]any) { diagnosticsEvent(report, 0)["session"] = "k3J9.abcd" },
		"capital operation":       func(report map[string]any) { diagnosticsEvent(report, 0)["operation"] = "Sync" },
		"operation leading dot":   func(report map[string]any) { diagnosticsEvent(report, 0)["operation"] = ".sync" },
		"long operation":          func(report map[string]any) { diagnosticsEvent(report, 0)["operation"] = strings.Repeat("o", 49) },
		"empty code":              func(report map[string]any) { diagnosticsEvent(report, 0)["code"] = "" },
		"code with a space":       func(report map[string]any) { diagnosticsEvent(report, 0)["code"] = "sync busy" },
		"code with a newline":     func(report map[string]any) { diagnosticsEvent(report, 0)["code"] = "sync\nbusy" },
		"unknown level":           func(report map[string]any) { diagnosticsEvent(report, 0)["level"] = "debug" },
		"negative crash site":     func(report map[string]any) { diagnosticsEvent(report, 0)["crashSite"] = -1 },
		"string crash site":       func(report map[string]any) { diagnosticsEvent(report, 0)["crashSite"] = "1234" },
		"fractional crash site":   func(report map[string]any) { diagnosticsEvent(report, 0)["crashSite"] = 12.5 },
		"unknown top level field": func(report map[string]any) { report["note"] = "fictional" },
		"unknown event field":     func(report map[string]any) { diagnosticsEvent(report, 0)["detail"] = "fictional" },
		"event is a string":       func(report map[string]any) { report["events"] = []any{"sync_busy"} },
		"too many events": func(report map[string]any) {
			events := make([]any, 2001)
			for index := range events {
				events[index] = map[string]any{"timestamp": time.Now().UTC().Unix(), "session": "k3J9abcd", "operation": "sync", "code": "ok", "level": "info"}
			}
			report["events"] = events
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			report := validDiagnosticsReport()
			change(report)
			assertDiagnosticsRefused(t, env, env.send(t, report))
		})
	}
	raw := map[string]string{
		"crash site past 64 bits": strings.Replace(mustJSON(t, validDiagnosticsReport()), `"crashSite":1234567890`, `"crashSite":18446744073709551616`, 1),
		"trailing value":          mustJSON(t, validDiagnosticsReport()) + `{}`,
		"truncated body":          strings.TrimSuffix(mustJSON(t, validDiagnosticsReport()), "}"),
		"array body":              `[]`,
		"over 256 KiB":            oversizedDiagnosticsReport(t),
	}
	for name, body := range raw {
		t.Run(name, func(t *testing.T) {
			assertDiagnosticsRefused(t, env, env.rawRequest(http.MethodPost, diagnosticsPath, "application/json", []byte(body)))
		})
	}
	t.Run("multipart", func(t *testing.T) {
		response := env.rawRequest(http.MethodPost, diagnosticsPath, "multipart/form-data; boundary=fictional", []byte("--fictional--"))
		if response.Code != http.StatusUnsupportedMediaType || errorCode(t, response) != "attachments_not_accepted" {
			t.Fatalf("multipart status = %d: %s", response.Code, response.Body.String())
		}
	})
	t.Run("plain text", func(t *testing.T) {
		response := env.rawRequest(http.MethodPost, diagnosticsPath, "text/plain", []byte(mustJSON(t, validDiagnosticsReport())))
		if response.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("plain text status = %d: %s", response.Code, response.Body.String())
		}
	})
	if env.reportCount(t) != 0 {
		t.Fatal("a refused report was stored")
	}
}

func oversizedDiagnosticsReport(t *testing.T) string {
	t.Helper()
	report := validDiagnosticsReport()
	events := make([]any, 2000)
	for index := range events {
		events[index] = map[string]any{
			"timestamp": time.Now().UTC().Unix(), "session": "Ab_-" + strings.Repeat("x", 28),
			"operation": "sync." + strings.Repeat("o", 43), "code": "sync." + strings.Repeat("c", 43),
			"level": "error", "crashSite": uint64(18446744073709551615),
		}
	}
	report["events"] = events
	body := mustJSON(t, report)
	if len(body) <= 256*1024 {
		t.Fatalf("the oversized report is only %d bytes", len(body))
	}
	return body
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

var diagnosticsCanaries = map[string]string{
	"password":     "Tr0ub4dor&3-fictional",
	"hex key":      "4f1c2b9e8d7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1c",
	"recovery kit": "AAAAA-BBBBB-CCCCC-DDDDD-EEEEE",
	"bearer token": "Sesame dGhpcy1pcy1hLWZpY3Rpb25hbC1kZXNrdG9wLXRva2Vu",
	"email":        "jordan.fictional@example.invalid",
	"user path":    "/home/jordanfictional/.local/share/sesame/vault.sesame",
}

var diagnosticsShapedCanaries = map[string]struct {
	field string
	value string
}{
	"hex key in code":              {"code", "4f1c2b9e8d7a6b5c4d3e2f1a0b9c8d7e6f5a"},
	"hex key in operation":         {"operation", "sync.4f1c2b9e8d7a6b5c4d3e2f1a0b9c8d7e"},
	"hex key in sync state":        {"syncState", "abcdefabcdefabcdefabcdefabcdefab"},
	"hex key in session":           {"session", "4f1c2b9e8d7a6b5c4d3e2f1a0b9c8d7e"},
	"recovery kit in code":         {"code", "aaaaa-bbbbb-ccccc-ddddd-eeeee"},
	"recovery kit in session":      {"session", "AAAAA-BBBBB-CCCCC-DDDDD-EEEEE"},
	"token assignment in code":     {"code", "token:dghpcy1pcy1h"},
	"password assignment in code":  {"code", "password:tr0ub4dor"},
	"totp seed in session":         {"session", "JBSWY3DPEHPK3PXPJBSWY3DP"},
	"lower case base32 in session": {"session", "jbswy3dpehpk3pxp"},
	"lower case base32 in code":    {"code", "sync.jbswy3dpehpk3pxp"},
	"lower case base32 in state":   {"operation", "jbswy3dpehpk3pxpjbswy"},
}

func setDiagnosticsField(report map[string]any, field, value string) {
	switch field {
	case "format", "appVersion", "platform", "syncState":
		report[field] = value
	default:
		diagnosticsEvent(report, 1)[field] = value
	}
}

func TestDiagnosticsReportCanariesAreRefusedUnstoredAndUnlogged(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	logs := captureDiagnosticsLogs(t)
	fields := []string{"format", "appVersion", "platform", "syncState", "session", "operation", "code", "level"}
	check := func(t *testing.T, secret string, response *httptest.ResponseRecorder) {
		t.Helper()
		assertDiagnosticsRefused(t, env, response)
		if strings.Contains(response.Body.String(), secret) {
			t.Fatalf("the refusal echoed %q", secret)
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("the log output contains %q", secret)
		}
	}
	for name, secret := range diagnosticsCanaries {
		for _, field := range fields {
			t.Run(name+" in "+field, func(t *testing.T) {
				report := validDiagnosticsReport()
				setDiagnosticsField(report, field, secret)
				check(t, secret, env.send(t, report))
			})
			t.Run(name+" inside "+field, func(t *testing.T) {
				report := validDiagnosticsReport()
				setDiagnosticsField(report, field, "sync_"+secret)
				check(t, secret, env.send(t, report))
			})
		}
		t.Run(name+" as an unknown field value", func(t *testing.T) {
			report := validDiagnosticsReport()
			report["extra"] = secret
			check(t, secret, env.send(t, report))
		})
		t.Run(name+" as an unknown field name", func(t *testing.T) {
			report := validDiagnosticsReport()
			report[secret] = "fictional"
			check(t, secret, env.send(t, report))
		})
		t.Run(name+" as an unknown event field", func(t *testing.T) {
			report := validDiagnosticsReport()
			diagnosticsEvent(report, 0)["message"] = secret
			check(t, secret, env.send(t, report))
		})
		t.Run(name+" as a nested object", func(t *testing.T) {
			report := validDiagnosticsReport()
			diagnosticsEvent(report, 0)["code"] = map[string]any{"value": secret}
			check(t, secret, env.send(t, report))
		})
	}
	for name, canary := range diagnosticsShapedCanaries {
		t.Run(name, func(t *testing.T) {
			report := validDiagnosticsReport()
			setDiagnosticsField(report, canary.field, canary.value)
			check(t, canary.value, env.send(t, report))
		})
	}
}

func TestDiagnosticsReportKeepsNoTokenAddressOrUserAgent(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	logs := captureDiagnosticsLogs(t)
	env.seedAccount(t, "diagnostics-private", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-private")
	address := env.nextIP()
	receipt := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token), fromAddress(address), func(request *http.Request) {
		request.Header.Set("User-Agent", diagnosticsCanaryAgent)
	}))
	if env.storedReport(t, receipt.ReportCode).tiedBy != "desktop" {
		t.Fatal("the report was not tied to the desktop")
	}
	for label, needle := range map[string]string{"desktop token": token, "client address": address, "user agent": diagnosticsCanaryAgent} {
		if tables := env.tablesContaining(t, needle); len(tables) != 0 {
			t.Fatalf("the %s is stored in %v", label, tables)
		}
		if strings.Contains(logs.String(), needle) {
			t.Fatalf("the %s appears in the log output", label)
		}
	}
	if !strings.Contains(logs.String(), "/v1/support/diagnostics") {
		t.Fatal("the captured log holds no request line, so the log check proves nothing")
	}
}

func TestDiagnosticsReportRateLimits(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	t.Run("three an hour per client", func(t *testing.T) {
		address := env.nextIP()
		for attempt := 1; attempt <= 3; attempt++ {
			decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), fromAddress(address)))
		}
		refused := env.send(t, validDiagnosticsReport(), fromAddress(address))
		if refused.Code != http.StatusTooManyRequests || refused.Header().Get("Retry-After") == "" {
			t.Fatalf("fourth report status = %d: %s", refused.Code, refused.Body.String())
		}
		decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))
	})
	t.Run("six a day per account", func(t *testing.T) {
		env.clearDiagnostics(t)
		env.seedAccount(t, "diagnostics-budget", diagnosticsAccountEmail)
		token, _ := env.linkDesktop(t, "diagnostics-budget")
		for attempt := 1; attempt <= 6; attempt++ {
			decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token)))
		}
		refused := env.send(t, validDiagnosticsReport(), desktopBearer(token))
		if refused.Code != http.StatusTooManyRequests {
			t.Fatalf("seventh account report status = %d: %s", refused.Code, refused.Body.String())
		}
		if count := env.reportCount(t); count != 6 {
			t.Fatalf("stored %d reports, want 6", count)
		}
		decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))
	})
	if tables := env.tablesContaining(t, env.ipPrefix); len(tables) != 0 {
		t.Fatalf("a client address is stored in %v", tables)
	}
}

func TestDeletingAnAccountDeletesItsDiagnosticsReports(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	session := env.seedAccount(t, "diagnostics-deleted", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-deleted")
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token)))
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), supportWebMutation(), supportSession(session)))
	anonymous := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))
	if err := testdb.DeleteAccount(context.Background(), env.accountStore.DB(), "diagnostics-deleted"); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	var remaining int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_diagnostics_reports WHERE account_id = 'diagnostics-deleted'`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 || env.reportCount(t) != 1 {
		t.Fatalf("after deleting the account %d tied reports remain and %d in total", remaining, env.reportCount(t))
	}
	env.storedReport(t, anonymous.ReportCode)
}

func TestSupportRequestWithAKnownReportCodeLinksTheReportWithoutTakingItsAccount(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-linked", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-linked")
	receipt := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token)))
	support := env.seedAdmin(t, "diagnostics-support", "diagnostics-support@example.invalid", adminstore.RoleSupport)

	intake := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"email": diagnosticsOtherEmail, "subject": "Sync stopped", "message": "Sync stopped after the update this morning.",
		"diagnosticCode": receipt.ReportCode,
	}, supportWebMutation())
	if intake.Code != http.StatusAccepted {
		t.Fatalf("intake status = %d: %s", intake.Code, intake.Body.String())
	}
	var created struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(intake.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	unknown := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"email": diagnosticsOtherEmail, "subject": "Sync stopped", "message": "Sync stopped after the update this morning.",
		"diagnosticCode": "SD-00000-00000",
	}, supportWebMutation())
	var unlinked struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(unknown.Body.Bytes(), &unlinked); err != nil || unknown.Code != http.StatusAccepted {
		t.Fatalf("unknown code intake = %d: %s", unknown.Code, unknown.Body.String())
	}

	view := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+created.RequestID, nil)
	if view.Code != http.StatusOK {
		t.Fatalf("ticket view status = %d: %s", view.Code, view.Body.String())
	}
	var payload struct {
		Ticket struct {
			AccountID            string `json:"accountId"`
			Email                string `json:"email"`
			DiagnosticReportCode string `json:"diagnosticReportCode"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(view.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Ticket.DiagnosticReportCode != receipt.ReportCode {
		t.Fatalf("linked report = %q, want %q", payload.Ticket.DiagnosticReportCode, receipt.ReportCode)
	}
	if payload.Ticket.AccountID != "" || payload.Ticket.Email != diagnosticsOtherEmail {
		t.Fatalf("the ticket took an account from the report: %+v", payload.Ticket)
	}
	unlinkedView := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+unlinked.RequestID, nil)
	if strings.Contains(unlinkedView.Body.String(), "diagnosticReportCode") {
		t.Fatalf("an unknown code linked a report: %s", unlinkedView.Body.String())
	}
}

type adminDiagnosticsView struct {
	ReportCode   string `json:"reportCode"`
	TiedBy       string `json:"tiedBy"`
	AccountID    string `json:"accountId"`
	DeviceID     string `json:"deviceId"`
	AppVersion   string `json:"appVersion"`
	Platform     string `json:"platform"`
	SyncState    string `json:"syncState"`
	DroppedLines int64  `json:"droppedLines"`
	Events       []struct {
		Timestamp int64  `json:"timestamp"`
		Session   string `json:"session"`
		Operation string `json:"operation"`
		Code      string `json:"code"`
		Level     string `json:"level"`
		CrashSite string `json:"crashSite"`
	} `json:"events"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func TestAdminReadsOneDiagnosticsReportForSupportRolesOnly(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-read", diagnosticsAccountEmail)
	token, deviceID := env.linkDesktop(t, "diagnostics-read")
	report := validDiagnosticsReport()
	diagnosticsEvent(report, 0)["crashSite"] = uint64(18446744073709551615)
	receipt := decodeDiagnosticsReceipt(t, env.send(t, report, desktopBearer(token)))
	path := "/v1/admin/diagnostics/" + receipt.ReportCode

	for _, role := range []adminstore.Role{adminstore.RoleSuper, adminstore.RoleSupport} {
		actor := env.seedAdmin(t, "diagnostics-"+string(role), string(role)+"-diagnostics@example.invalid", role)
		response := env.adminRequest(t, actor, http.MethodGet, path, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s read status = %d: %s", role, response.Code, response.Body.String())
		}
		var payload struct {
			Report adminDiagnosticsView `json:"report"`
		}
		decoder := json.NewDecoder(bytes.NewReader(response.Body.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil {
			t.Fatalf("decode %s: %v", response.Body.String(), err)
		}
		view := payload.Report
		if view.ReportCode != receipt.ReportCode || view.TiedBy != "desktop" || view.AccountID != "diagnostics-read" || view.DeviceID != deviceID || strings.Contains(response.Body.String(), diagnosticsAccountEmail) {
			t.Fatalf("report tie = %+v %s", view, response.Body.String())
		}
		if len(view.Events) != 2 || view.Events[0].CrashSite != "18446744073709551615" || view.Events[1].CrashSite != "" || view.Events[0].Code != "sync_busy" {
			t.Fatalf("report events = %+v", view.Events)
		}
	}
	for _, role := range []adminstore.Role{adminstore.RoleReadonly, adminstore.RoleOps, adminstore.RoleBilling} {
		actor := env.seedAdmin(t, "diagnostics-"+string(role), string(role)+"-diagnostics@example.invalid", role)
		response := env.adminRequest(t, actor, http.MethodGet, path, nil)
		if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "sync_busy") {
			t.Fatalf("%s read status = %d: %s", role, response.Code, response.Body.String())
		}
	}
	support := env.seedAdmin(t, "diagnostics-support-missing", "support-missing@example.invalid", adminstore.RoleSupport)
	for _, missing := range []string{"SD-00000-00000", "sd-" + strings.ToLower(receipt.ReportCode[3:]), "not-a-code"} {
		response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/diagnostics/"+missing, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("missing report %s status = %d: %s", missing, response.Code, response.Body.String())
		}
	}
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_diagnostics_reports SET expires_at = NOW() - INTERVAL '1 second' WHERE report_code = $1`, receipt.ReportCode); err != nil {
		t.Fatal(err)
	}
	if response := env.adminRequest(t, support, http.MethodGet, path, nil); response.Code != http.StatusNotFound {
		t.Fatalf("expired report status = %d: %s", response.Code, response.Body.String())
	}
	if count := env.auditCount(t, "diagnostics.read", ""); count != 2 {
		t.Fatalf("diagnostics.read rows = %d, want one per successful read", count)
	}
}

func TestDiagnosticsReportCannotBeReadThroughAnyNonAdminRoute(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	session := env.seedAccount(t, "diagnostics-sender", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-sender")
	report := validDiagnosticsReport()
	diagnosticsEvent(report, 0)["code"] = "canary_event_code"
	receipt := decodeDiagnosticsReceipt(t, env.send(t, report, desktopBearer(token)))
	intake := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"email": diagnosticsAccountEmail, "subject": "Sync stopped", "message": "Sync stopped after the update this morning.",
		"diagnosticCode": receipt.ReportCode,
	}, supportWebMutation(), supportSession(session))
	var created struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(intake.Body.Bytes(), &created); err != nil || intake.Code != http.StatusAccepted {
		t.Fatalf("intake = %d: %s", intake.Code, intake.Body.String())
	}
	attempts := map[string]*httptest.ResponseRecorder{
		"report path with the desktop token": env.rawRequest(http.MethodGet, diagnosticsPath+"/"+receipt.ReportCode, "", nil, desktopBearer(token)),
		"report list with the desktop token": env.rawRequest(http.MethodGet, diagnosticsPath, "", nil, desktopBearer(token)),
		"report list with the session":       env.rawRequest(http.MethodGet, diagnosticsPath, "", nil, supportSession(session), func(request *http.Request) { request.Header.Set("Origin", supportTestOrigin) }),
		"admin route with the desktop token": env.rawRequest(http.MethodGet, "/v1/admin/diagnostics/"+receipt.ReportCode, "", nil, desktopBearer(token)),
		"admin route with the session":       env.rawRequest(http.MethodGet, "/v1/admin/diagnostics/"+receipt.ReportCode, "", nil, supportSession(session), func(request *http.Request) { request.Header.Set("Origin", supportTestOrigin) }),
		"admin route from the admin origin without an admin session": env.rawRequest(http.MethodGet, "/v1/admin/diagnostics/"+receipt.ReportCode, "", nil, supportSession(session), func(request *http.Request) {
			request.Header.Set("Origin", supportTestAdminOrigin)
		}),
		"own ticket list":   env.rawRequest(http.MethodGet, "/v1/account/support", "", nil, supportSession(session), func(request *http.Request) { request.Header.Set("Origin", supportTestOrigin) }),
		"own ticket detail": env.rawRequest(http.MethodGet, "/v1/account/support/"+created.RequestID, "", nil, supportSession(session), func(request *http.Request) { request.Header.Set("Origin", supportTestOrigin) }),
		"desktop status":    env.rawRequest(http.MethodGet, "/v1/desktop/status", "", nil, desktopBearer(token)),
	}
	for name, response := range attempts {
		if strings.Contains(response.Body.String(), "canary_event_code") || strings.Contains(response.Body.String(), `"events"`) {
			t.Fatalf("%s returned report contents: %d %s", name, response.Code, response.Body.String())
		}
		if strings.HasPrefix(name, "report") || strings.HasPrefix(name, "admin") {
			if response.Code < 400 {
				t.Fatalf("%s status = %d, want a refusal: %s", name, response.Code, response.Body.String())
			}
		}
	}
}

func (e *diagnosticsTestEnv) auditCount(t *testing.T, action, targetID string) int {
	t.Helper()
	var count int
	query := `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE action = $1 AND ($2 = '' OR target_id = $2)`
	if err := e.db.QueryRowContext(context.Background(), query, action, targetID).Scan(&count); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return count
}

func (e *diagnosticsTestEnv) verifyChain(t *testing.T) {
	t.Helper()
	report, err := adminstore.VerifyAuditChain(context.Background(), e.db)
	if err != nil {
		t.Fatalf("verify audit chain: %v", err)
	}
	if !report.Verified {
		t.Fatalf("audit chain broke at %+v", report.FirstBreak)
	}
}

func (e *diagnosticsTestEnv) adminSession(t *testing.T, actor adminstore.Account) string {
	t.Helper()
	token := fmt.Sprintf("test-admin-session-%s-%d", actor.ID, time.Now().UnixNano())
	if err := e.adminStore.CreateSession(context.Background(), actor, adminstore.HashToken(token), "", "support-test", time.Now().UTC().Add(time.Hour), time.Now().UTC().UnixNano()); err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	return token
}

func (e *diagnosticsTestEnv) adminGet(token, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = "10.200.0.1:40000"
	request.Header.Set("Origin", supportTestAdminOrigin)
	request.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
	response := httptest.NewRecorder()
	e.handler.ServeHTTP(response, request)
	return response
}

func (e *diagnosticsTestEnv) breakAuditHead(t *testing.T) func() {
	t.Helper()
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_admin_audit_chain_head`); err != nil {
		t.Fatalf("remove the audit chain head: %v", err)
	}
	restore := func() {
		if _, err := e.db.ExecContext(ctx, `
			INSERT INTO sesame_admin_audit_chain_head (singleton, head_seq, head_hash)
			SELECT TRUE, COALESCE(MAX(chain_seq), 0),
			       COALESCE((SELECT hash FROM sesame_admin_audit_log ORDER BY chain_seq DESC LIMIT 1), decode(repeat('00', 32), 'hex'))
			FROM sesame_admin_audit_log
			ON CONFLICT (singleton) DO NOTHING`); err != nil {
			t.Fatalf("restore the audit chain head: %v", err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func TestAdminReadsOfOnePersonTicketOrReportAreAudited(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-audited", diagnosticsAccountEmail)
	env.seedTicket(t, "ticket-diagnostics-audited", "diagnostics-audited", diagnosticsAccountEmail)
	receipt := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))
	support := env.seedAdmin(t, "diagnostics-auditor", "auditor@example.invalid", adminstore.RoleSupport)

	reads := []struct {
		path, action, targetType, targetID string
	}{
		{"/v1/admin/users/diagnostics-audited", "user.read", "account", "diagnostics-audited"},
		{"/v1/admin/support/ticket-diagnostics-audited", "ticket.read", "ticket", "ticket-diagnostics-audited"},
		{"/v1/admin/diagnostics/" + receipt.ReportCode, "diagnostics.read", "diagnostics", receipt.ReportCode},
	}
	for _, read := range reads {
		response := env.adminRequest(t, support, http.MethodGet, read.path, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", read.path, response.Code, response.Body.String())
		}
		var adminID, adminEmail, targetType, targetID, detail string
		if err := env.db.QueryRowContext(context.Background(), `
			SELECT COALESCE(admin_id, ''), admin_email, target_type, COALESCE(target_id, ''), detail::text
			FROM sesame_admin_audit_log WHERE action = $1 ORDER BY chain_seq DESC LIMIT 1`, read.action).Scan(&adminID, &adminEmail, &targetType, &targetID, &detail); err != nil {
			t.Fatalf("read %s audit row: %v", read.action, err)
		}
		if adminID != support.ID || adminEmail != support.Email || targetType != read.targetType || targetID != read.targetID || detail != "{}" {
			t.Fatalf("%s audit row = %s %s %s %s %s", read.action, adminID, adminEmail, targetType, targetID, detail)
		}
	}

	before := env.auditCount(t, "user.search", "")
	if response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/users?page=1&size=25", nil); response.Code != http.StatusBadRequest || errorCode(t, response) != "user_search_required" {
		t.Fatalf("a user list without a lookup = %d %s", response.Code, response.Body.String())
	}
	if response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?page=1", nil); response.Code != http.StatusOK {
		t.Fatalf("ticket list status = %d", response.Code)
	}
	if after := env.auditCount(t, "user.search", ""); after != before {
		t.Fatalf("a list without a search wrote %d user.search rows", after-before)
	}
	if count := env.auditCount(t, "user.list", ""); count != 0 {
		t.Fatalf("a refused user list wrote %d user.list rows", count)
	}
	if count := env.auditCount(t, "ticket.search", ""); count != 0 {
		t.Fatalf("a ticket list without a search wrote %d ticket.search rows", count)
	}
	if count := env.auditCount(t, "ticket.list", ""); count != 1 {
		t.Fatalf("a ticket list wrote %d ticket.list rows, want 1", count)
	}
	if response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query=fictional-ticket-term", nil); response.Code != http.StatusOK {
		t.Fatalf("ticket search status = %d", response.Code)
	}
	if count := env.auditCount(t, "ticket.search", ""); count != 1 {
		t.Fatalf("a ticket search wrote %d ticket.search rows, want 1", count)
	}
	if tables := env.tablesContaining(t, "fictional-ticket-term"); len(tables) != 0 {
		t.Fatalf("the ticket search term is stored in %v", tables)
	}
	if count := env.auditCount(t, "user.read", ""); count != 1 {
		t.Fatalf("the user list wrote per-row reads: %d user.read rows", count)
	}
	searchTerm := "diagnostics-owner@example.invalid"
	if response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/users?query="+searchTerm, nil); response.Code != http.StatusOK {
		t.Fatalf("user search status = %d", response.Code)
	}
	if after := env.auditCount(t, "user.search", ""); after != before+1 {
		t.Fatalf("a search wrote %d user.search rows, want 1", after-before)
	}
	var row string
	if err := env.db.QueryRowContext(context.Background(), `SELECT row_to_json(audit)::text FROM sesame_admin_audit_log audit WHERE action = 'user.search' ORDER BY chain_seq DESC LIMIT 1`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, "diagnostics-owner") {
		t.Fatalf("the user.search row holds the search term: %s", row)
	}
	env.verifyChain(t)
}

func TestAdminReadFailsWithNoDataWhenItsAuditRowCannotBeWritten(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-unaudited", diagnosticsAccountEmail)
	env.seedTicket(t, "ticket-diagnostics-unaudited", "diagnostics-unaudited", diagnosticsAccountEmail)
	report := validDiagnosticsReport()
	diagnosticsEvent(report, 0)["code"] = "unaudited_event_code"
	receipt := decodeDiagnosticsReceipt(t, env.send(t, report))
	support := env.seedAdmin(t, "diagnostics-unaudited-admin", "unaudited@example.invalid", adminstore.RoleSupport)
	token := env.adminSession(t, support)
	restore := env.breakAuditHead(t)

	reads := map[string]string{
		"/v1/admin/users/diagnostics-unaudited":          diagnosticsAccountEmail,
		"/v1/admin/support/ticket-diagnostics-unaudited": "Support test subject",
		"/v1/admin/diagnostics/" + receipt.ReportCode:    "unaudited_event_code",
		"/v1/admin/users?query=diagnostics-owner":        diagnosticsAccountEmail,
		"/v1/admin/support?query=Support":                "Support test subject",
		"/v1/admin/support?page=1":                       "Support test subject",
	}
	for path, secret := range reads {
		response := env.adminGet(token, path)
		if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "admin_read_unavailable" {
			t.Fatalf("%s status = %d: %s", path, response.Code, response.Body.String())
		}
		if strings.Contains(response.Body.String(), secret) {
			t.Fatalf("%s returned data without an audit row: %s", path, response.Body.String())
		}
	}
	restore()
	if response := env.adminGet(token, "/v1/admin/users/diagnostics-unaudited"); response.Code != http.StatusOK {
		t.Fatalf("read after the chain head returned = %d: %s", response.Code, response.Body.String())
	}
	env.verifyChain(t)
}

func TestABurstOfAdminReadsKeepsTheAuditChainWhole(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	env.seedAccount(t, "diagnostics-burst", diagnosticsAccountEmail)
	support := env.seedAdmin(t, "diagnostics-burst-admin", "burst@example.invalid", adminstore.RoleSupport)
	const readers = 40
	token := env.adminSession(t, support)
	responses := make([]int, readers)
	var group sync.WaitGroup
	started := time.Now()
	for index := range readers {
		group.Add(1)
		go func() {
			defer group.Done()
			responses[index] = env.adminGet(token, "/v1/admin/users/diagnostics-burst").Code
		}()
	}
	group.Wait()
	elapsed := time.Since(started)
	for index, code := range responses {
		if code != http.StatusOK {
			t.Fatalf("burst read %d status = %d", index, code)
		}
	}
	if count := env.auditCount(t, "user.read", "diagnostics-burst"); count != readers {
		t.Fatalf("user.read rows = %d, want %d", count, readers)
	}
	var gaps int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM (SELECT chain_seq - LAG(chain_seq) OVER (ORDER BY chain_seq) AS step FROM sesame_admin_audit_log) steps WHERE step <> 1`).Scan(&gaps); err != nil {
		t.Fatal(err)
	}
	if gaps != 0 {
		t.Fatalf("the chain has %d sequence gaps after the burst", gaps)
	}
	env.verifyChain(t)
	t.Logf("%d concurrent audited reads finished in %s", readers, elapsed)
}

func TestDiagnosticsReceiptSaysOnlyWhetherTheReportWasTied(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	session := env.seedAccount(t, "diagnostics-receipt", diagnosticsAccountEmail)
	token, deviceID := env.linkDesktop(t, "diagnostics-receipt")
	expired, expiredDevice := env.linkDesktop(t, "diagnostics-receipt")
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_desktop_connections SET expires_at = NOW() - INTERVAL '1 minute' WHERE device_id = $1`, expiredDevice); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		want    string
		options []func(*http.Request)
	}{
		{"linked desktop", "account", []func(*http.Request){desktopBearer(token)}},
		{"signed-in session", "account", []func(*http.Request){supportWebMutation(), supportSession(session)}},
		{"anonymous", "none", nil},
		{"unknown desktop token", "none", []func(*http.Request){desktopBearer("fictional-unknown-desktop-token-0123456789")}},
		{"expired desktop token", "none", []func(*http.Request){desktopBearer(expired)}},
		{"unknown portal session", "none", []func(*http.Request){supportWebMutation(), supportSession("fictional-unknown-session")}},
		{"session without the portal origin", "none", []func(*http.Request){supportSession(session)}},
	}
	var anonymousHeaders http.Header
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			response := env.send(t, validDiagnosticsReport(), test.options...)
			receipt := decodeDiagnosticsReceipt(t, response)
			if receipt.Tied != test.want {
				t.Fatalf("tied = %q, want %q", receipt.Tied, test.want)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(response.Body.Bytes(), &keys); err != nil || len(keys) != 3 {
				t.Fatalf("receipt keys = %v: %v", keys, err)
			}
			if strings.Contains(response.Body.String(), deviceID) || strings.Contains(response.Body.String(), "diagnostics-receipt") || strings.Contains(response.Body.String(), diagnosticsAccountEmail) {
				t.Fatalf("the receipt names the account or device: %s", response.Body.String())
			}
			if test.name == "anonymous" {
				anonymousHeaders = response.Header().Clone()
				return
			}
			if test.want == "none" && anonymousHeaders != nil {
				for _, header := range []string{"Content-Type", "Retry-After", "Set-Cookie"} {
					if response.Header().Get(header) != anonymousHeaders.Get(header) {
						t.Fatalf("%s header = %q, anonymous send had %q", header, response.Header().Get(header), anonymousHeaders.Get(header))
					}
				}
			}
		})
	}
}

func sha256Hex(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func TestAdminSearchRowsCarryAKeyedTermFingerprintAndNeverTheTerm(t *testing.T) {
	env := newDiagnosticsTestEnv(t, func(config *Config) { config.AdminIPPepper = "fictional-admin-ip-pepper-for-tests" })
	support := env.seedAdmin(t, "diagnostics-fingerprint", "fingerprint@example.invalid", adminstore.RoleSupport)
	token := env.adminSession(t, support)
	terms := []string{"jordan.lookup@example.invalid", "casey.lookup@example.invalid", "riley.lookup@example.invalid"}
	for _, term := range terms {
		if response := env.adminGet(token, "/v1/admin/users?query="+url.QueryEscape(term)); response.Code != http.StatusOK {
			t.Fatalf("search %s = %d", term, response.Code)
		}
	}
	for _, variant := range []string{"jordan.lookup@example.invalid", "  Jordan.Lookup@EXAMPLE.invalid "} {
		if response := env.adminGet(token, "/v1/admin/users?query="+url.QueryEscape(variant)); response.Code != http.StatusOK {
			t.Fatalf("repeat search = %d", response.Code)
		}
	}
	if response := env.adminGet(token, "/v1/admin/support?query="+url.QueryEscape("jordan.lookup@example.invalid")); response.Code != http.StatusOK {
		t.Fatalf("ticket search = %d", response.Code)
	}
	rows, err := env.db.QueryContext(context.Background(), `SELECT action, detail->>'termKey' FROM sesame_admin_audit_log WHERE action IN ('user.search', 'ticket.search') ORDER BY chain_seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	keys := map[string]bool{}
	var userRows int
	var ticketKey string
	for rows.Next() {
		var action, key string
		if err := rows.Scan(&action, &key); err != nil {
			t.Fatal(err)
		}
		if len(key) != 32 {
			t.Fatalf("%s term key %q is not 32 hex characters", action, key)
		}
		if action == "user.search" {
			userRows++
			keys[key] = true
		} else {
			ticketKey = key
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if userRows != 3 || len(keys) != 3 {
		t.Fatalf("three distinct searches and two repeats wrote %d rows with %d keys, want 3 and 3", userRows, len(keys))
	}
	if !keys[ticketKey] {
		t.Fatalf("the ticket search for a term searched before has key %q, want the same key as that user search", ticketKey)
	}
	for _, term := range terms {
		for _, needle := range []string{term, strings.ToUpper(term), sha256Hex(term), sha256Hex(strings.ToLower(term))[:32], sha256Hex(term)[:32]} {
			if tables := env.tablesContaining(t, needle); len(tables) != 0 {
				t.Fatalf("%q is stored in %v", needle, tables)
			}
		}
	}
	env.verifyChain(t)
}

func TestAnonymousDiagnosticsReportsHaveALimitPerNetwork(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	for host := 1; host <= diagnosticsAnonymousNetworkLimit; host++ {
		decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), fromAddress(fmt.Sprintf("%s%d", env.ipPrefix, host))))
	}
	refused := env.send(t, validDiagnosticsReport(), fromAddress(env.ipPrefix+"200"))
	if refused.Code != http.StatusTooManyRequests || refused.Header().Get("Retry-After") == "" {
		t.Fatalf("anonymous report past the /24 limit = %d: %s", refused.Code, refused.Body.String())
	}
	env.seedAccount(t, "diagnostics-network", diagnosticsAccountEmail)
	token, _ := env.linkDesktop(t, "diagnostics-network")
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), desktopBearer(token), fromAddress(env.ipPrefix+"201")))
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), fromAddress("10.251.1.1")))

	ipv6 := func(address string) func(*http.Request) {
		return func(request *http.Request) { request.RemoteAddr = "[" + address + "]:40000" }
	}
	for subnet := 0; subnet < diagnosticsAnonymousNetworkLimit; subnet++ {
		decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), ipv6(fmt.Sprintf("fd00:5e5a:3e33:44%02x::1", subnet))))
	}
	if response := env.send(t, validDiagnosticsReport(), ipv6("fd00:5e5a:3e33:44ff::9")); response.Code != http.StatusTooManyRequests {
		t.Fatalf("anonymous report past the /56 limit = %d: %s", response.Code, response.Body.String())
	}
	decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), ipv6("fd00:5e5a:3e33:4500::1")))
	if tables := env.tablesContaining(t, env.ipPrefix); len(tables) != 0 {
		t.Fatalf("a client network is stored in %v", tables)
	}
	if tables := env.tablesContaining(t, "fd00:5e5a"); len(tables) != 0 {
		t.Fatalf("a client network is stored in %v", tables)
	}
}

func TestAnonymousDiagnosticsReportsAreKeptSevenDaysAndTiedOnesThirty(t *testing.T) {
	env := newDiagnosticsTestEnv(t)
	anonymous := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport()))
	stored := env.storedReport(t, anonymous.ReportCode)
	if !stored.expiresAt.Equal(stored.createdAt.Add(7*24*time.Hour)) || !anonymous.ExpiresAt.Equal(stored.expiresAt) {
		t.Fatalf("anonymous report expires %s, stored %s created %s, want 7 days", anonymous.ExpiresAt, stored.expiresAt, stored.createdAt)
	}
	session := env.seedAccount(t, "diagnostics-retention", diagnosticsAccountEmail)
	tied := decodeDiagnosticsReceipt(t, env.send(t, validDiagnosticsReport(), supportWebMutation(), supportSession(session)))
	stored = env.storedReport(t, tied.ReportCode)
	if !stored.expiresAt.Equal(stored.createdAt.Add(30*24*time.Hour)) || !tied.ExpiresAt.Equal(stored.expiresAt) {
		t.Fatalf("tied report expires %s, stored %s created %s, want 30 days", tied.ExpiresAt, stored.expiresAt, stored.createdAt)
	}
}
