package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/mailhealth"
	"usesesame.app/backend/internal/testdb"
)

const serverStopped = "Sesame API stopped"

func startServer(t *testing.T, settings ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$")
	command.Env = append([]string{
		"SESAME_START_HELPER=1",
		"PATH=" + os.Getenv("PATH"),
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		"DATABASE_URL=" + testdb.URL(t),
		"SESAME_WEB_ORIGIN=https://harbour.example",
		"SESAME_BACKGROUND_JOBS=off",
		"SESAME_API_ADDR=127.0.0.1:99999",
		"SESAME_CAPABILITY_SIGNING_KEY=" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		"SESAME_ADMIN_IP_PEPPER=fictional-address-pepper-for-the-start-test",
		"SESAME_NAME_PEPPER=" + startNameKey,
	}, settings...)
	output, err := command.CombinedOutput()
	return string(output), err
}

func TestServerRefusesAnUnsafeMailHealthSecret(t *testing.T) {
	if os.Getenv("SESAME_START_HELPER") == "1" {
		main()
		return
	}
	store := testdb.Open(t, accounts.Open)
	t.Cleanup(func() { forgetStartNames(t, store.DB()) })
	const internal = "fictional-secret-at-least-thirty-two-bytes-long"
	for _, test := range []struct{ health, want string }{
		{"fictional-health-secret-at-least-32-characters", serverStopped},
		{"fictional-short", "SESAME_MAIL_HEALTH_SECRET must be at least 32 characters"},
		{internal, "SESAME_MAIL_HEALTH_SECRET must differ from SESAME_MAIL_INTERNAL_SECRET"},
	} {
		output, err := startServer(t,
			"SESAME_ENV=development",
			"SESAME_MAIL_SUBJECT_PEPPER=fictional-pepper-at-least-sixteen-bytes",
			"SESAME_MAIL_PRIMARY_DOMAIN=start.example.test",
			"SESAME_MAIL_INTERNAL_SECRET="+internal,
			"SESAME_MAIL_HEALTH_SECRET="+test.health,
		)
		if err == nil || !strings.Contains(output, test.want) || test.want != serverStopped && strings.Contains(output, serverStopped) {
			t.Errorf("a server with the health secret %q ended with %v and said %s", test.health, err, output)
		}
	}
}

func TestStartingMailTakesHealthReadings(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	clear := func() {
		forgetStartNames(t, store.DB())
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours`); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	const engineSecret, secret = "fictional-secret-at-least-thirty-two-bytes-long", "fictional-health-secret-at-least-32-characters"
	settings := map[string]string{
		"SESAME_NAME_PEPPER":           startNameKey,
		"SESAME_MAIL_SUBJECT_PEPPER":   "fictional-pepper-at-least-sixteen-bytes",
		"SESAME_MAIL_PRIMARY_DOMAIN":   "start.example.test",
		"SESAME_MAIL_INTERNAL_SECRET":  engineSecret,
		"SESAME_MAIL_HEALTH_SECRET":    secret,
		"SESAME_MAIL_ORIGIN":           "https://mail.harbour.example",
		"SESAME_MAIL_TEST_HEALTH_FILE": "/fictional/health.json",
		"SESAME_MAIL_RETRY":            "mail-test",
	}
	config := httpapi.Config{Accounts: store, DeploymentProfile: httpapi.DeploymentProfileProject}
	if err := startMail(ctx, func(name string) string { return settings[name] }, store.DB(), time.Now().UTC(), &config); err != nil {
		t.Fatal(err)
	}
	if config.MailInternalSecret != engineSecret || config.MailHealthSecret != secret || config.MailOrigin != "https://mail.harbour.example" || config.MailTestHealthFile != "/fictional/health.json" || config.MailRetrySocket != "/run/sesame-mail-retry/engine.sock" || config.MailDir == nil || config.MailUnsubscribe == nil || !config.Names.Ready() {
		t.Fatal("a Mail setting is missing or in the wrong place")
	}
	live := map[string]string{}
	for name, value := range settings {
		if name != "SESAME_MAIL_TEST_HEALTH_FILE" && name != "SESAME_MAIL_RETRY" {
			live[name] = value
		}
	}
	config = httpapi.Config{Accounts: store, DeploymentProfile: httpapi.DeploymentProfileProject}
	if err := startMail(ctx, func(name string) string { return live[name] }, store.DB(), time.Now().UTC(), &config); err != nil {
		t.Fatal(err)
	}
	if config.MailTestHealthFile != "" || config.MailRetrySocket != "" {
		t.Fatal("a test Mail setting is on without being set")
	}
	now := time.Now()
	request := httptest.NewRequest(http.MethodPost, "/v1/internal/mail/health", strings.NewReader(fmt.Sprintf(`{"sampledAt":%d,"queued":3}`, now.Unix())))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Sesame-Mail-Health-Secret", secret)
	response := httptest.NewRecorder()
	httpapi.New(config).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("a reading answered %d %s", response.Code, response.Body)
	}
	request = httptest.NewRequest(http.MethodGet, "/v1/internal/mail/deletions", nil)
	request.Header.Set("X-Sesame-Mail-Secret", engineSecret)
	response = httptest.NewRecorder()
	httpapi.New(config).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("the engine's own request answered %d %s", response.Code, response.Body)
	}
	if report, err := mailhealth.NewStore(store.DB()).Report(ctx, now); err != nil || report.Current == nil || report.Current.Queued == nil || *report.Current.Queued != 3 {
		t.Fatalf("the stored reading is %+v, %v", report.Current, err)
	}
}

func TestStartingMailStopsAtABadSettingAndStaysOffWithoutOne(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	t.Cleanup(func() { forgetStartNames(t, store.DB()) })
	start := func(settings map[string]string) (httpapi.Config, error) {
		forgetStartNames(t, store.DB())
		config := httpapi.Config{Accounts: store, DeploymentProfile: httpapi.DeploymentProfileProject}
		settings["SESAME_NAME_PEPPER"] = startNameKey
		err := startMail(context.Background(), func(name string) string { return settings[name] }, store.DB(), time.Now().UTC(), &config)
		return config, err
	}
	if _, err := start(map[string]string{"SESAME_MAIL_PRIMARY_DOMAIN": "start.example.test", "SESAME_MAIL_INTERNAL_SECRET": "fictional-short"}); err == nil || !strings.Contains(err.Error(), "SESAME_MAIL_INTERNAL_SECRET") {
		t.Fatalf("a short Mail secret gave %v", err)
	}
	config, err := start(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if config.MailDir != nil || config.MailHealth != nil || config.MailUnsubscribe != nil || !config.Names.Ready() {
		t.Fatal("Mail is on without any Mail setting")
	}
}
