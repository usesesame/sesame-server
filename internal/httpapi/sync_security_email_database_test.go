package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/syncproto"
)

type syncEmailRecorder struct {
	mu   sync.Mutex
	sent []AccountEmail
	fail bool
	open []bool
}

func (s *syncEmailRecorder) SendAccountEmail(ctx context.Context, message AccountEmail) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, message)
	s.open = append(s.open, ctx.Done() == nil)
	if s.fail {
		return errors.New("fictional outbox outage")
	}
	return nil
}

func (s *syncEmailRecorder) kinds() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	kinds := make([]string, 0, len(s.sent))
	for _, message := range s.sent {
		kinds = append(kinds, message.Kind)
	}
	return kinds
}

type syncMailFixture struct {
	env       *syncHostEnv
	owner     syncHostAccount
	newcomer  syncHostAccount
	vaultID   string
	created   syncproto.DeviceListEntry
	sender    *syncEmailRecorder
	accountID string
}

const syncMailPackageKeyByte = 7

func syncMailB64(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

func newSyncMailFixture(t *testing.T, accountID string, options ...func(*Config)) *syncMailFixture {
	t.Helper()
	sender := &syncEmailRecorder{}
	options = append([]func(*Config){func(config *Config) { config.EmailSender = sender }}, options...)
	env := newSyncHostEnv(t, options...)
	requests, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	env.requests = requests
	owner := env.newAccount(accountID, true)
	token, deviceID := env.link(accountID)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newcomer := syncHostAccount{id: accountID, token: token, deviceID: deviceID, signingID: "device" + strings.Repeat("n", 15), key: key}
	return &syncMailFixture{env: env, owner: owner, newcomer: newcomer, vaultID: "vaultSyncMail0000001", sender: sender, accountID: accountID}
}

func (f *syncMailFixture) call(device syncHostAccount, method, target string, body any) int {
	f.env.t.Helper()
	return f.env.signed(device, method, target, body).Code
}

func (f *syncMailFixture) createVault() {
	f.env.t.Helper()
	f.created = syncproto.SignDeviceListEntry(f.owner.key, syncproto.DeviceListEntry{
		VaultID: f.vaultID, Index: 1, Kind: syncproto.EntryCreate,
		SignerDeviceID: f.owner.signingID, SubjectDeviceID: f.owner.signingID,
		SubjectSigningKey: syncMailB64(f.owner.key.Public().(ed25519.PublicKey)),
		SubjectPackageKey: syncMailB64(bytes.Repeat([]byte{syncMailPackageKeyByte}, 32)),
		SealedLabel:       syncMailB64(bytes.Repeat([]byte{1}, 48)), EpochAfter: 1,
	})
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.created}); code != http.StatusCreated {
		f.env.t.Fatalf("create vault = %d", code)
	}
}

func (f *syncMailFixture) pairNewcomer() {
	f.env.t.Helper()
	steps := []struct {
		device syncHostAccount
		target string
		body   map[string]any
		status int
	}{
		{f.newcomer, "/v1/sync/pairings", map[string]any{
			"deviceId": f.newcomer.signingID, "signingKey": syncMailB64(f.newcomer.key.Public().(ed25519.PublicKey)),
			"packageKey": syncMailB64(bytes.Repeat([]byte{syncMailPackageKeyByte}, 32)), "message": syncMailB64([]byte("offer")),
		}, http.StatusCreated},
		{f.owner, "/v1/sync/pairings/" + f.newcomer.signingID + "/answer", map[string]any{"message": syncMailB64([]byte("answer"))}, http.StatusNoContent},
		{f.newcomer, "/v1/sync/pairings/mine/confirm", map[string]any{"message": syncMailB64([]byte("confirm"))}, http.StatusNoContent},
	}
	for _, step := range steps {
		if code := f.call(step.device, http.MethodPost, step.target, step.body); code != step.status {
			f.env.t.Fatalf("pairing step %s = %d, want %d", step.target, code, step.status)
		}
	}
}

func (f *syncMailFixture) addEntry(index uint64, previous string) (syncproto.DeviceListEntry, syncproto.KeyPackageV3) {
	entry := syncproto.SignDeviceListEntry(f.owner.key, syncproto.DeviceListEntry{
		VaultID: f.vaultID, Index: index, PreviousDigest: previous,
		Kind: syncproto.EntryAdd, SignerDeviceID: f.owner.signingID, SubjectDeviceID: f.newcomer.signingID,
		SubjectSigningKey: syncMailB64(f.newcomer.key.Public().(ed25519.PublicKey)),
		SubjectPackageKey: syncMailB64(bytes.Repeat([]byte{syncMailPackageKeyByte}, 32)),
		SealedLabel:       syncMailB64(bytes.Repeat([]byte{2}, 48)), EpochAfter: 1,
	})
	pkg := syncproto.KeyPackageV3{
		VaultID: f.vaultID, SenderDeviceID: f.owner.signingID, RecipientDeviceID: f.newcomer.signingID,
		VaultEpoch: 1, EntryDigest: entry.Digest(), Ciphertext: syncMailB64(bytes.Repeat([]byte{3}, 48)),
	}
	pkg.Signature = syncMailB64(ed25519.Sign(f.owner.key, pkg.SigningPayload()))
	return entry, pkg
}

func syncMailPackage(pkg syncproto.KeyPackageV3) map[string]any {
	return map[string]any{
		"vaultId": pkg.VaultID, "senderDeviceId": pkg.SenderDeviceID, "recipientDeviceId": pkg.RecipientDeviceID,
		"vaultEpoch": pkg.VaultEpoch, "entryDigest": pkg.EntryDigest, "ciphertext": pkg.Ciphertext, "signature": pkg.Signature,
	}
}

func (f *syncMailFixture) removeEntry(index uint64, previous string, epochAfter uint64) syncproto.DeviceListEntry {
	return syncproto.SignDeviceListEntry(f.owner.key, syncproto.DeviceListEntry{
		VaultID: f.vaultID, Index: index, PreviousDigest: previous,
		Kind: syncproto.EntryRemove, SignerDeviceID: f.owner.signingID, SubjectDeviceID: f.newcomer.signingID,
		EpochAfter: epochAfter,
	})
}

func (f *syncMailFixture) requireKinds(t *testing.T, label string, want ...string) {
	t.Helper()
	got := f.sender.kinds()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s: emails %v, want %v", label, got, want)
	}
}

func TestSyncDeviceChangesAndResetsEmailTheAccountOnlyWhenTheyHappen(t *testing.T) {
	f := newSyncMailFixture(t, "sync-mail-owner-1")
	f.createVault()
	f.requireKinds(t, "after creating the vault", "security-sync-device-added")
	f.pairNewcomer()
	f.requireKinds(t, "after pairing", "security-sync-device-added")

	staleAdd, stalePackage := f.addEntry(5, f.created.Digest())
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/devices", map[string]any{"entry": staleAdd, "package": syncMailPackage(stalePackage)}); code == http.StatusCreated {
		t.Fatalf("an approval at the wrong index was accepted")
	}
	f.requireKinds(t, "after a refused approval", "security-sync-device-added")

	added, pkg := f.addEntry(2, f.created.Digest())
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/devices", map[string]any{"entry": added, "package": syncMailPackage(pkg)}); code != http.StatusCreated {
		t.Fatalf("approve = %d", code)
	}
	f.requireKinds(t, "after the approval", "security-sync-device-added", "security-sync-device-added")

	if code := f.call(f.newcomer, http.MethodPost, "/v1/sync/activate", map[string]any{"packageDigest": pkg.Digest()}); code != http.StatusNoContent {
		t.Fatalf("activate = %d", code)
	}
	f.requireKinds(t, "after activation", "security-sync-device-added", "security-sync-device-added")

	wrongEpoch := f.removeEntry(3, added.Digest(), 5)
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/devices/remove", map[string]any{"entry": wrongEpoch, "packages": []any{}}); code == http.StatusNoContent {
		t.Fatalf("a removal with the wrong epoch was accepted")
	}
	f.requireKinds(t, "after a refused removal", "security-sync-device-added", "security-sync-device-added")

	removed := f.removeEntry(3, added.Digest(), 2)
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/devices/remove", map[string]any{"entry": removed, "packages": []any{}}); code != http.StatusNoContent {
		t.Fatalf("remove = %d", code)
	}
	f.requireKinds(t, "after the removal", "security-sync-device-added", "security-sync-device-added", "security-sync-device-removed")

	if code := f.call(f.owner, http.MethodPost, "/v1/sync/reset", map[string]any{"vaultEpoch": 9}); code == http.StatusNoContent {
		t.Fatalf("a reset with the wrong epoch was accepted")
	}
	stranger := f.owner
	stranger.key = f.newcomer.key
	if code := f.call(stranger, http.MethodPost, "/v1/sync/reset", map[string]any{"vaultEpoch": 2}); code != http.StatusUnauthorized {
		t.Fatalf("a reset signed with another key = %d, want 401", code)
	}
	f.requireKinds(t, "after refused resets", "security-sync-device-added", "security-sync-device-added", "security-sync-device-removed")

	if code := f.call(f.owner, http.MethodPost, "/v1/sync/reset", map[string]any{"vaultEpoch": 2}); code != http.StatusNoContent {
		t.Fatalf("reset = %d", code)
	}
	f.requireKinds(t, "after the reset", "security-sync-device-added", "security-sync-device-added", "security-sync-device-removed", "security-sync-vault-reset")

	for index, message := range f.sender.sent {
		if message.To != f.accountID+"@example.invalid" {
			t.Fatalf("email %d went to %q", index, message.To)
		}
		if !f.sender.open[index] {
			t.Fatalf("email %d was queued with a context the client could cancel", index)
		}
		text := message.Subject + "\n" + message.Body
		for _, secret := range []string{f.vaultID, f.owner.signingID, f.newcomer.signingID, f.owner.deviceID, f.newcomer.deviceID, f.owner.token, f.newcomer.token, f.env.ipPrefix, "http", "/v1/"} {
			if strings.Contains(text, secret) {
				t.Fatalf("email %s carries %q: %q", message.Kind, secret, text)
			}
		}
		if message.ActionURL != "" || message.Subject == "" || message.Body == "" {
			t.Fatalf("email %s = %+v, want a subject and body with no link", message.Kind, message)
		}
	}
}

func TestSyncResetEmailsCannotChangeTheSyncAnswer(t *testing.T) {
	logs := captureLogs(t)
	f := newSyncMailFixture(t, "sync-mail-owner-2")
	f.sender.fail = true
	f.createVault()
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/reset", map[string]any{"vaultEpoch": 1}); code != http.StatusNoContent {
		t.Fatalf("reset while the outbox is down = %d, want 204", code)
	}
	f.requireKinds(t, "with the outbox down", "security-sync-device-added", "security-sync-vault-reset")
	if !strings.Contains(logs.String(), "Sesame security notification could not be sent") {
		t.Fatalf("the failed email left no warning: %s", logs.String())
	}
}

type syncMailUnreadableAccounts struct {
	*accounts.PostgresStore
}

func (syncMailUnreadableAccounts) FindByID(context.Context, string) (accounts.User, string, error) {
	return accounts.User{}, "", errors.New("fictional account read outage")
}

func TestSyncResetWithAnUnreadableAccountStillAnswersAndSendsNothing(t *testing.T) {
	logs := captureLogs(t)
	f := newSyncMailFixture(t, "sync-mail-owner-3", func(config *Config) {
		config.Accounts = syncMailUnreadableAccounts{config.Accounts.(*accounts.PostgresStore)}
	})
	f.createVault()
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/reset", map[string]any{"vaultEpoch": 1}); code != http.StatusNoContent {
		t.Fatalf("reset with an unreadable account = %d, want 204", code)
	}
	f.requireKinds(t, "with an unreadable account")
	if !strings.Contains(logs.String(), "Sesame Sync change email could not find the account") {
		t.Fatalf("the unreadable account left no warning: %s", logs.String())
	}
}
