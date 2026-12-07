package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/syncproto"
)

func (f *syncMailFixture) createEntry(device syncHostAccount, epochAfter uint64) syncproto.DeviceListEntry {
	return syncproto.SignDeviceListEntry(device.key, syncproto.DeviceListEntry{
		VaultID: f.vaultID, Index: 1, Kind: syncproto.EntryCreate,
		SignerDeviceID: device.signingID, SubjectDeviceID: device.signingID,
		SubjectSigningKey: syncMailB64(device.key.Public().(ed25519.PublicKey)),
		SubjectPackageKey: syncMailB64(bytes.Repeat([]byte{syncMailPackageKeyByte}, 32)),
		SealedLabel:       syncMailB64(bytes.Repeat([]byte{1}, 48)), EpochAfter: epochAfter,
	})
}

func TestCreatingASyncedVaultEmailsTheAccountOnlyWhenItHappens(t *testing.T) {
	shortenSyncFlagCache(t, time.Nanosecond)
	f := newSyncMailFixture(t, "sync-mail-create-1")
	lapsed := f.env.newAccount("sync-mail-lapsed-2", false)

	if code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 2)}); code != http.StatusBadRequest {
		t.Fatalf("an invalid entry = %d, want 400", code)
	}
	forger := f.owner
	forger.key = f.newcomer.key
	if code := f.call(forger, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 1)}); code != http.StatusUnauthorized {
		t.Fatalf("a request signed with another key = %d, want 401", code)
	}
	if code := f.call(lapsed, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(lapsed, 1)}); code != http.StatusPaymentRequired {
		t.Fatalf("an account with no plan = %d, want 402", code)
	}
	noToken := httptest.NewRequest(http.MethodPost, "/v1/sync/vault", strings.NewReader(`{}`))
	noToken.RemoteAddr = f.env.nextIP()
	recorder := httptest.NewRecorder()
	f.env.handler.ServeHTTP(recorder, noToken)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("no token = %d, want 401", recorder.Code)
	}
	f.env.setSyncFlag("false")
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 1)}); code != http.StatusForbidden {
		t.Fatalf("Sync switched off = %d, want 403", code)
	}
	f.env.setSyncFlag("true")
	f.requireKinds(t, "after refused vault creations")

	f.createVault()
	f.requireKinds(t, "after creating the vault", "security-sync-device-added")
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 1)}); code != http.StatusConflict {
		t.Fatalf("a second vault = %d, want 409", code)
	}
	f.requireKinds(t, "after a second vault was refused", "security-sync-device-added")

	message := f.sender.sent[0]
	if !strings.Contains(message.Body, "created your synced vault") || message.Subject != "A device was added to Sesame Sync" {
		t.Fatalf("vault email = %q %q", message.Subject, message.Body)
	}
	if !f.sender.open[0] {
		t.Fatal("the vault email was queued with a context the client could cancel")
	}
	text := message.Subject + "\n" + message.Body
	for _, secret := range []string{f.vaultID, f.owner.signingID, f.owner.deviceID, f.owner.token, f.env.ipPrefix, "http", "/v1/"} {
		if strings.Contains(text, secret) {
			t.Fatalf("vault email carries %q: %q", secret, text)
		}
	}
}

type syncMailDeletedAccounts struct {
	*accounts.PostgresStore
}

func (syncMailDeletedAccounts) FindByID(context.Context, string) (accounts.User, string, error) {
	return accounts.User{}, "", accounts.ErrNotFound
}

func TestAVaultCreatedForADeletedAccountSendsNothingAndIsDropped(t *testing.T) {
	logs := captureLogs(t)
	f := newSyncMailFixture(t, "sync-mail-create-3", func(config *Config) {
		config.Accounts = syncMailDeletedAccounts{config.Accounts.(*accounts.PostgresStore)}
	})
	f.createVault()
	f.requireKinds(t, "for a deleted account")
	if !strings.Contains(logs.String(), "Sesame Sync change email could not find the account") {
		t.Fatalf("the missing account left no warning: %s", logs.String())
	}
	var vaults int
	if err := f.env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_sync3_vaults WHERE id = $1`, f.vaultID).Scan(&vaults); err != nil {
		t.Fatal(err)
	}
	if vaults != 0 {
		t.Fatal("the vault of a deleted account was kept")
	}
}

func (f *syncMailFixture) signedTwice(device syncHostAccount, target string, body any) (*httptest.ResponseRecorder, *httptest.ResponseRecorder) {
	f.env.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.env.t.Fatal(err)
	}
	nonce := make([]byte, syncproto.RequestNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		f.env.t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(nonce)
	timestamp := uint64(time.Now().Unix())
	signature := ed25519.Sign(device.key, syncproto.RequestSignature{
		Method: http.MethodPost, Target: target, Body: raw, Token: device.token, Timestamp: timestamp, Nonce: encoded,
	}.SigningPayload())
	send := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw)).WithContext(f.env.requests)
		request.RemoteAddr = f.env.nextIP()
		request.Header.Set("Authorization", "Sesame "+device.token)
		request.Header.Set("Sesame-Request-Signature", fmt.Sprintf("%d.%s.%s", timestamp, encoded, base64.RawURLEncoding.EncodeToString(signature)))
		recorder := httptest.NewRecorder()
		f.env.handler.ServeHTTP(recorder, request)
		return recorder
	}
	return send(), send()
}

func TestAReplayedUnverifiedOrRateLimitedVaultCreationSendsNoEmail(t *testing.T) {
	f := newSyncMailFixture(t, "sync-mail-create-4")
	unverified := f.env.newAccount("sync-mail-unverified-5", true)
	if _, err := f.env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET email_verified_at = NULL WHERE id = $1`, unverified.id); err != nil {
		t.Fatal(err)
	}
	if code := f.call(unverified, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(unverified, 1)}); code != http.StatusPaymentRequired {
		t.Fatalf("an account with an unverified email = %d, want 402", code)
	}
	f.requireKinds(t, "after an unverified account was refused")

	for attempt := 0; ; attempt++ {
		code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 2)})
		if code == http.StatusTooManyRequests {
			break
		}
		if code != http.StatusBadRequest || attempt > 40 {
			t.Fatalf("invalid vault creation %d = %d, want 400 until the limit", attempt, code)
		}
	}
	if code := f.call(f.owner, http.MethodPost, "/v1/sync/vault", map[string]any{"entry": f.createEntry(f.owner, 1)}); code != http.StatusTooManyRequests {
		t.Fatalf("a valid vault creation past the limit = %d, want 429", code)
	}
	f.requireKinds(t, "after a rate limited vault creation")

	replayer := f.env.newAccount("sync-mail-replay-6", true)
	first, replayed := f.signedTwice(replayer, "/v1/sync/vault", map[string]any{"entry": f.createEntry(replayer, 1)})
	if first.Code != http.StatusCreated {
		t.Fatalf("the first vault creation = %d %s", first.Code, first.Body.String())
	}
	if replayed.Code != http.StatusConflict {
		t.Fatalf("a replayed vault creation = %d %s, want 409", replayed.Code, replayed.Body.String())
	}
	f.requireKinds(t, "after a replayed vault creation", "security-sync-device-added")
}
