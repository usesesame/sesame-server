package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/testdb"
)

func TestOlderTextIsEncryptedOnlyAfterTheFirstHour(t *testing.T) {
	store, _, holds := restrictionFixtures(t, "stored-job", 1)
	if _, err := store.CreateSupportRequest(t.Context(), accounts.SupportRequest{AccountID: "stored-job-1", Email: "stored-job-1@example.invalid", Subject: "Fictional subject", Message: "Fictional question"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE account_id = 'stored-job-1'`)
	})
	sealer, err := authkit.NewTextSealer(bytes.Repeat([]byte{7}, 32), func(context.Context) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	store.UseTextSealer(sealer)
	run := func(interval time.Duration) func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			runStoredTextEncryption(ctx, store, interval)
		}()
		return func() { cancel(); <-done }
	}
	const readable = `SELECT NOT text_encrypted FROM sesame_support_requests WHERE account_id = 'stored-job-1'`
	stop := run(storedTextInterval)
	time.Sleep(300 * time.Millisecond)
	stop()
	if !holds(readable) {
		t.Fatal("older text was encrypted right after the start, so an automatic rollback would leave it unreadable")
	}
	stop = run(10 * time.Millisecond)
	waitUntil(t, 10*time.Second, "the older ticket was not encrypted", func() bool { return !holds(readable) })
	stop()
	if storedTextInterval != time.Hour || !strings.Contains(readMainSource(t), "runStoredTextEncryption(ctx, store, storedTextInterval)") {
		t.Fatal("the server does not wait an hour before it encrypts older text")
	}
}

func TestTheStartedServerEncryptsSupportText(t *testing.T) {
	if os.Getenv("SESAME_START_HELPER") == "1" {
		main()
		return
	}
	store := testdb.Open(t, accounts.Open)
	key := bytes.Repeat([]byte{7}, 32)
	admins, err := adminstore.Open(t.Context(), testdb.URL(t), key)
	if err != nil {
		t.Fatal(err)
	}
	clear := func() {
		forgetStartNames(t, store.DB())
		if _, err := store.DB().ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE email = 'stored-start@example.invalid'; DELETE FROM sesame_admin_accounts WHERE email = 'stored-start-admin@example.invalid'; DELETE FROM sesame_rate_limits WHERE key LIKE 'support:%'`); err != nil {
			t.Error(err)
		}
	}
	clear()
	t.Cleanup(func() { clear(); _ = admins.Close() })
	if _, err := admins.BootstrapSuper(t.Context(), "stored-start-admin@example.invalid", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()

	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTheStartedServerEncryptsSupportText$")
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	command.Env = []string{
		"SESAME_START_HELPER=1",
		"PATH=" + os.Getenv("PATH"),
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		"DATABASE_URL=" + testdb.URL(t),
		"SESAME_WEB_ORIGIN=https://harbour.example",
		"SESAME_ADMIN_ORIGIN=https://staff.harbour.example",
		"SESAME_BACKGROUND_JOBS=off",
		"SESAME_API_ADDR=" + address,
		"SESAME_CAPABILITY_SIGNING_KEY=" + base64.RawURLEncoding.EncodeToString(key),
		"SESAME_ADMIN_ENCRYPTION_KEY=" + base64.StdEncoding.EncodeToString(key),
		"SESAME_ADMIN_IP_PEPPER=fictional-address-pepper-for-the-start-test",
		"SESAME_NAME_PEPPER=" + startNameKey,
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	}
	t.Cleanup(stop)
	send := func() bool {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+address+"/v1/support/requests",
			strings.NewReader(`{"email":"stored-start@example.invalid","subject":"Fictional walnut subject","message":"Fictional walnut question"}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", "https://harbour.example")
		request.Header.Set("X-Sesame-CSRF", "fictional-check")
		request.AddCookie(&http.Cookie{Name: "__Host-sesame_csrf", Value: "fictional-check"})
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		if response.StatusCode >= 300 {
			stop()
			t.Fatalf("the support request answered %d: %s", response.StatusCode, output.String())
		}
		return true
	}
	for deadline := time.Now().Add(30 * time.Second); !send(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("the server did not take a support request: %s", output.String())
		}
	}
	var encrypted bool
	if err := store.DB().QueryRowContext(t.Context(), `
		SELECT ticket.text_encrypted AND message.text_encrypted AND ticket.subject NOT LIKE '%walnut%' AND message.body NOT LIKE '%walnut%'
		FROM sesame_support_requests ticket JOIN sesame_support_messages message ON message.ticket_id = ticket.id
		WHERE ticket.email = 'stored-start@example.invalid'`).Scan(&encrypted); err != nil || !encrypted {
		stop()
		t.Fatalf("the started server stored support text readable, %v: %s", err, output.String())
	}
}
