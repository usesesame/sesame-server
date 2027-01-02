package admin

import (
	"context"
	"testing"
	"time"
)

func TestTheEncryptionKeyIsConfirmedOnlyByReadableAdminSecrets(t *testing.T) {
	links := newSetupLinkFixture(t)
	store, ctx := links.store, context.Background()
	if _, err := store.db.ExecContext(ctx, `DELETE FROM sesame_admin_accounts`); err != nil {
		t.Fatal(err)
	}
	check := func(when string, want bool) {
		t.Helper()
		if confirmed, err := store.encryptionKeyConfirmed(ctx); err != nil || confirmed != want {
			t.Fatalf("%s: confirmed = %v, %v; want %v", when, confirmed, err, want)
		}
	}
	check("without an admin", false)
	links.seed("admin-key-first", time.Now().Add(time.Hour), nil)
	check("with a readable admin", true)
	right := store.encryptionKey
	store.encryptionKey = make([]byte, 32)
	store.encryptionKey[0] = 1
	check("with another key", false)
	links.seed("admin-key-second", time.Now().Add(time.Hour), nil)
	check("with one admin of each key", false)
	store.encryptionKey = right
	check("with the first key again", false)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if confirmed, err := store.encryptionKeyConfirmed(stopped); err == nil || confirmed {
		t.Fatalf("a check that could not run = %v, %v", confirmed, err)
	}
}
