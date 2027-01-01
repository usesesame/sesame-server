package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

func TestServerNeedsTheKeyForStoredTextOutsideDevelopment(t *testing.T) {
	if os.Getenv("SESAME_START_HELPER") == "1" {
		main()
		return
	}
	store := testdb.Open(t, accounts.Open)
	t.Cleanup(func() { forgetStartNames(t, store.DB()) })
	const refusal = "SESAME_ADMIN_ENCRYPTION_KEY is required"
	key := "SESAME_ADMIN_ENCRYPTION_KEY=" + strings.Repeat("07", 32)
	for _, test := range []struct {
		settings []string
		refused  bool
	}{
		{settings: []string{"SESAME_ENV=production"}, refused: true},
		{settings: []string{}, refused: true},
		{settings: []string{"SESAME_ENV=development"}},
		{settings: []string{"SESAME_ENV=production", "SESAME_ADMIN_ORIGIN=https://admin.harbour.example", key}},
	} {
		output, err := startServer(t, test.settings...)
		if err == nil || strings.Contains(output, refusal) != test.refused || strings.Contains(output, serverStopped) == test.refused {
			t.Errorf("a server with %q ended with %v and said %s", test.settings, err, output)
		}
	}
}

func TestOlderTextIsEncryptedOnlyWithAConfirmedKey(t *testing.T) {
	store, _, holds := restrictionFixtures(t, "stored-job", 1)
	if _, err := store.CreateSupportRequest(t.Context(), accounts.SupportRequest{AccountID: "stored-job-1", Email: "stored-job-1@example.invalid", Subject: "Fictional subject", Message: "Fictional question"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE account_id = 'stored-job-1'`)
	})
	sealer, err := storedTextSealer(bytes.Repeat([]byte{7}, 32), "production")
	if err != nil {
		t.Fatal(err)
	}
	store.UseTextSealer(sealer)
	run := func(confirmed bool, failure error, until func() bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		checks, done := make(chan struct{}, 1000), make(chan struct{})
		go func() {
			defer close(done)
			runStoredTextEncryption(ctx, store, func(context.Context) (bool, error) {
				checks <- struct{}{}
				return confirmed, failure
			}, 5*time.Millisecond)
		}()
		<-checks
		<-checks
		waitUntil(t, 10*time.Second, "the older ticket was not encrypted", until)
		cancel()
		<-done
	}
	const readable = `SELECT subject = 'Fictional subject' AND NOT text_encrypted FROM sesame_support_requests WHERE account_id = 'stored-job-1'`
	run(false, nil, func() bool { return true })
	run(true, errors.New("fictional outage"), func() bool { return true })
	if !holds(readable) {
		t.Fatal("a key nobody confirmed encrypted the older ticket")
	}
	run(true, nil, func() bool { return !holds(readable) })
}

func TestNoticesWithoutEmailAreEncrypted(t *testing.T) {
	store, exec, holds := restrictionFixtures(t, "stored-notice", 1)
	exec(`INSERT INTO sesame_owed_end_notices (account_id, measure) VALUES ('stored-notice-1', 'account_suspend')`)
	sealer, err := storedTextSealer(bytes.Repeat([]byte{7}, 32), "production")
	if err != nil {
		t.Fatal(err)
	}
	startRestrictionJobs(t, true, store.DB(), time.Hour, time.Minute, httpapi.WithheldRestrictionNews(nil, sealer, "https://account.example.invalid"))
	waitUntil(t, 10*time.Second, "the notice was not stored", func() bool {
		return holds(`SELECT COUNT(*) = 1 FROM sesame_account_notices WHERE account_id = 'stored-notice-1'`)
	})
	if !holds(`SELECT text_encrypted AND body NOT ILIKE '%suspen%' FROM sesame_account_notices WHERE account_id = 'stored-notice-1'`) {
		t.Fatal("the database holds a readable notice")
	}
	store.UseTextSealer(sealer)
	if notices, err := store.ListNotices(t.Context(), "stored-notice-1"); err != nil || len(notices) != 1 || notices[0].Body == "" {
		t.Fatalf("notices = %+v, %v", notices, err)
	}
}

func TestAddressEncryptionFollowsTheSetting(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx, key := context.Background(), bytes.Repeat([]byte{9}, 32)
	confirmed := func(context.Context) (bool, error) { return true, nil }
	open := func(key []byte, setting string, changesRows bool) error {
		_, err := openStoredText(ctx, store, key, "development", setting, changesRows, confirmed)
		return err
	}
	stored := func() string {
		t.Helper()
		var email string
		if err := store.DB().QueryRowContext(ctx, `SELECT email FROM sesame_accounts WHERE id = 'acct-address-setting'`).Scan(&email); err != nil {
			t.Fatal(err)
		}
		return email
	}
	const address = "address-setting@example.invalid"
	t.Cleanup(func() {
		if err := open(key, "off", true); err != nil {
			t.Error(err)
		}
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = 'acct-address-setting'`); err != nil {
			t.Error(err)
		}
	})
	if err := open(key, "off", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ('acct-address-setting', $1, 'fictional-hash')`, address); err != nil {
		t.Fatal(err)
	}

	for name, change := range map[string]func() error{
		"the update without the setting": func() error { return open(key, "", true) },
		"the check before an update":     func() error { return open(key, "on", false) },
	} {
		if err := change(); err != nil || stored() != address {
			t.Fatalf("%s: %v, stored %q", name, err, stored())
		}
	}
	for name, check := range map[string]func(context.Context) (bool, error){
		"a key nobody confirmed":     func(context.Context) (bool, error) { return false, nil },
		"a check that could not run": func(context.Context) (bool, error) { return true, errors.New("fictional outage") },
	} {
		if _, err := openStoredText(ctx, store, key, "production", "on", true, check); err == nil || stored() != address {
			t.Fatalf("%s: %v, stored %q", name, err, stored())
		}
	}
	if err := open(key, " on ", true); err != nil || !strings.HasPrefix(stored(), authkit.SealedAddressPrefix) {
		t.Fatalf("turning it on: %v, stored %q", err, stored())
	}
	sealed := stored()
	for name, refused := range map[string]error{
		"a lost setting": open(key, "", true),
		"a lost key":     open(nil, "", true),
	} {
		if !errors.Is(refused, accounts.ErrAddressesEncrypted) {
			t.Errorf("%s started anyway: %v", name, refused)
		}
	}
	if err := open(bytes.Repeat([]byte{8}, 32), "on", true); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Errorf("another key started anyway: %v", err)
	}
	if err := open(key, "off", false); err != nil {
		t.Error(err)
	}
	if stored() != sealed {
		t.Fatalf("a refused start or a check changed the address to %q", stored())
	}
	if err := open(key, "off", true); err != nil || stored() != address {
		t.Fatalf("turning it off: %v, stored %q", err, stored())
	}
	for _, setting := range []string{"yes", "true"} {
		if err := open(key, setting, true); err == nil {
			t.Errorf("%q was accepted", setting)
		}
	}
	if err := open(nil, "on", true); err == nil {
		t.Error("encryption without a key was accepted")
	}
}
