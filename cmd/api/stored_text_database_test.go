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
