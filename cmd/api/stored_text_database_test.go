package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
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
