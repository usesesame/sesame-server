package syncv3http_test

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncproto"
	"usesesame.app/backend/internal/syncv3http"
)

const snapshotsTarget = "/v1/sync/snapshots"

func (f *fixture) signAt(key ed25519.PrivateKey, token, method, target string, body []byte, timestamp uint64, nonce string) string {
	payload := syncproto.RequestSignature{
		Method: method, Target: target, Body: body, Token: token, Timestamp: timestamp, Nonce: nonce,
	}.SigningPayload()
	return fmt.Sprintf("%d.%s.%s", timestamp, nonce, encodeBase64(ed25519.Sign(key, payload)))
}

func (f *fixture) approve(owner, newcomer device) {
	f.t.Helper()
	f.confirmPairing(owner, newcomer, testPackageKey)
	list := f.verifiedList(owner)
	addEntry := hybridAddEntry(owner, newcomer, list, testPackageKey)
	pkg := signedPackage(owner, newcomer, list, addEntry, bytes.Repeat([]byte{3}, 48))
	expectStatus(f.t, f.signedJSON(owner, http.MethodPost, "/v1/sync/devices", map[string]any{
		"entry": addEntry, "package": wireKeyPackage(pkg),
	}), http.StatusCreated)
}

func (f *fixture) activate(d device) {
	f.t.Helper()
	expectStatus(f.t, f.signedJSON(d, http.MethodPost, "/v1/sync/activate",
		map[string]any{"packageDigest": f.deliveredDigest(d)}), http.StatusNoContent)
}

func (f *fixture) removeOnlyOther(owner, removed device) {
	f.t.Helper()
	list := f.verifiedList(owner)
	entry := syncproto.SignDeviceListEntry(owner.key, syncproto.DeviceListEntry{
		VaultID: testVaultID, Index: list.Head() + 1, PreviousDigest: list.HeadDigest(),
		Kind: syncproto.EntryRemove, SignerDeviceID: owner.id, SubjectDeviceID: removed.id,
		EpochAfter: list.Epoch() + 1,
	})
	expectStatus(f.t, f.signedJSON(owner, http.MethodPost, "/v1/sync/devices/remove", map[string]any{
		"entry": entry, "packages": []keyPackageBody{},
	}), http.StatusNoContent)
}

func (f *fixture) expectSlotFree(d device) {
	f.t.Helper()
	expectError(f.t, f.signed(d, http.MethodPost, snapshotsTarget, []byte(`{}`)), http.StatusBadRequest, "sync_invalid")
}

type slowUpload struct {
	body *blockingBody
	done chan *httptest.ResponseRecorder
}

func (f *fixture) startSlowUpload(d device, signature string) *slowUpload {
	upload := &slowUpload{
		body: &blockingBody{entered: make(chan struct{}), release: make(chan struct{})},
		done: make(chan *httptest.ResponseRecorder, 1),
	}
	go func() {
		upload.done <- f.serve(d, http.MethodPost, snapshotsTarget, upload.body, signature)
	}()
	return upload
}

func (upload *slowUpload) answerWithoutReading(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case recorder := <-upload.done:
		return recorder
	case <-upload.body.entered:
		close(upload.body.release)
		<-upload.done
		t.Fatal("the upload read its body before it was refused")
	case <-time.After(5 * time.Second):
		t.Fatal("the upload neither answered nor read its body")
	}
	return nil
}

func (upload *slowUpload) holding(t *testing.T) {
	t.Helper()
	select {
	case <-upload.body.entered:
	case recorder := <-upload.done:
		t.Fatalf("the slow upload answered %d before reading its body: %s", recorder.Code, recorder.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("the slow upload never started reading its body")
	}
}

func (upload *slowUpload) finish() *httptest.ResponseRecorder {
	close(upload.body.release)
	return <-upload.done
}

func TestAnUploadThatCannotBeAcceptedIsRefusedBeforeItTakesASlotOrReadsItsBody(t *testing.T) {
	now := uint64(testStart.Unix())
	cases := []struct {
		name   string
		status int
		code   string
		setup  func(f *fixture, owner, other device) (device, string)
	}{
		{"a malformed signature header", http.StatusUnauthorized, "sync_signature_invalid", func(f *fixture, owner, _ device) (device, string) {
			return owner, "not-a-signature"
		}},
		{"a timestamp outside five minutes", http.StatusUnauthorized, "sync_signature_invalid", func(f *fixture, owner, _ device) (device, string) {
			return owner, f.signAt(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil, now-syncproto.RequestTimestampSkew-1, randomBase64(f.t, syncproto.RequestNonceBytes))
		}},
		{"a timestamp too far ahead", http.StatusUnauthorized, "sync_signature_invalid", func(f *fixture, owner, _ device) (device, string) {
			return owner, f.signAt(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil, now+syncproto.RequestTimestampSkew+1, randomBase64(f.t, syncproto.RequestNonceBytes))
		}},
		{"a nonce the device already used", http.StatusConflict, "sync_replayed", func(f *fixture, owner, _ device) (device, string) {
			nonce := randomBase64(f.t, syncproto.RequestNonceBytes)
			body := f.uploadBody(owner, 1)
			expectStatus(f.t, f.serve(owner, http.MethodPost, snapshotsTarget, bytes.NewReader(body), f.signAt(owner.key, owner.token, http.MethodPost, snapshotsTarget, body, now, nonce)), http.StatusCreated)
			return owner, f.signAt(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil, now, nonce)
		}},
		{"a token that is not in the vault", http.StatusForbidden, "sync_forbidden", func(f *fixture, _, _ device) (device, string) {
			stranger := newDevice("deviceSSSSSSSSSSSS09", "stranger")
			return stranger, f.sign(stranger.key, stranger.token, http.MethodPost, snapshotsTarget, nil)
		}},
		{"a device still pairing", http.StatusForbidden, "sync_forbidden", func(f *fixture, owner, other device) (device, string) {
			expectStatus(f.t, f.beginPairing(other), http.StatusCreated)
			return other, f.sign(other.key, other.token, http.MethodPost, snapshotsTarget, nil)
		}},
		{"an approved device that has not activated", http.StatusForbidden, "sync_not_activated", func(f *fixture, owner, other device) (device, string) {
			f.approve(owner, other)
			return other, f.sign(other.key, other.token, http.MethodPost, snapshotsTarget, nil)
		}},
		{"a removed device", http.StatusForbidden, "sync_forbidden", func(f *fixture, owner, other device) (device, string) {
			f.approve(owner, other)
			f.activate(other)
			f.removeOnlyOther(owner, other)
			return other, f.sign(other.key, other.token, http.MethodPost, snapshotsTarget, nil)
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, syncv3http.WithTransferLimits(15<<20, 1))
			owner := newDevice(deviceAID, "a")
			other := newDevice(deviceBID, "b")
			f.createVault(owner)
			sender, signature := test.setup(f, owner, other)
			updates := f.storage.updates
			refused := f.startSlowUpload(sender, signature).answerWithoutReading(t)
			expectError(t, refused, test.status, test.code)
			if f.storage.updates != updates {
				t.Fatal("a refused upload changed storage")
			}
			f.expectSlotFree(owner)
		})
	}
}

func TestAForgedUploadHoldsOnlyItsOwnDevicesSlot(t *testing.T) {
	f := newFixture(t)
	owner := newDevice(deviceAID, "a")
	other := newDevice(deviceBID, "b")
	f.createVault(owner)
	f.approve(owner, other)
	f.activate(other)

	forger := ed25519.NewKeyFromSeed(seed("forger"))
	slow := f.startSlowUpload(owner, f.sign(forger, owner.token, http.MethodPost, snapshotsTarget, nil))
	slow.holding(t)

	second := &countingBody{reader: bytes.NewReader(f.uploadBody(owner, 1))}
	busy := f.serve(owner, http.MethodPost, snapshotsTarget, second, f.sign(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil))
	expectError(t, busy, http.StatusServiceUnavailable, "sync_unavailable")
	if second.read != 0 {
		t.Fatal("a second upload from the same device read its body")
	}

	if accepted := f.signed(other, http.MethodPost, snapshotsTarget, f.uploadBody(other, 1)); accepted.Code != http.StatusCreated {
		t.Fatalf("another device on the account could not upload while the forged one waited: %d %s", accepted.Code, accepted.Body.String())
	}
	expectError(t, slow.finish(), http.StatusBadRequest, "sync_invalid")
	f.expectSlotFree(owner)
}

func TestAForgedSignatureIsRefusedReleasesTheSlotAndLeavesTheNonceUnspent(t *testing.T) {
	f := newFixture(t, syncv3http.WithTransferLimits(15<<20, 1))
	owner := newDevice(deviceAID, "a")
	f.createVault(owner)
	now := uint64(testStart.Unix())
	nonce := randomBase64(t, syncproto.RequestNonceBytes)
	body := f.uploadBody(owner, 1)

	forger := ed25519.NewKeyFromSeed(seed("forger"))
	forged := f.serve(owner, http.MethodPost, snapshotsTarget, bytes.NewReader(body), f.signAt(forger, owner.token, http.MethodPost, snapshotsTarget, body, now, nonce))
	expectError(t, forged, http.StatusUnauthorized, "sync_signature_invalid")

	genuine := f.serve(owner, http.MethodPost, snapshotsTarget, bytes.NewReader(body), f.signAt(owner.key, owner.token, http.MethodPost, snapshotsTarget, body, now, nonce))
	if genuine.Code != http.StatusCreated {
		t.Fatalf("the device could not use a nonce a forged request carried: %d %s", genuine.Code, genuine.Body.String())
	}
}

func TestAnUploadWhoseCheckCannotReadStorageTakesNoSlot(t *testing.T) {
	outage := errors.New("fictional storage outage")
	for name, fail := range map[string]func(*storage, error){
		"the whole read fails": func(s *storage, err error) { s.fail = err },
		"the nonce read fails": func(s *storage, err error) { s.failNonceRead = err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, syncv3http.WithTransferLimits(15<<20, 1))
			owner := newDevice(deviceAID, "a")
			f.createVault(owner)
			fail(f.storage, outage)
			refused := f.startSlowUpload(owner, f.sign(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil)).answerWithoutReading(t)
			expectError(t, refused, http.StatusServiceUnavailable, "sync_unavailable")
			if refused.Header().Get("Retry-After") != "" {
				t.Fatal("a storage outage was answered as a busy upload slot")
			}
			fail(f.storage, nil)
			if accepted := f.signed(owner, http.MethodPost, snapshotsTarget, f.uploadBody(owner, 1)); accepted.Code != http.StatusCreated {
				t.Fatalf("the device could not upload after the outage: %d %s", accepted.Code, accepted.Body.String())
			}
		})
	}
}

func TestTwoDevicesOfOneAccountCannotTakeMoreThanHalfTheUploadBudget(t *testing.T) {
	f := newFixture(t)
	owner := newDevice(deviceAID, "a")
	other := newDevice(deviceBID, "b")
	f.createVault(owner)
	f.approve(owner, other)
	f.activate(other)

	slow := f.startSlowUpload(owner, f.sign(owner.key, owner.token, http.MethodPost, snapshotsTarget, nil))
	slow.holding(t)

	large := &countingBody{reader: bytes.NewReader(f.uploadBody(other, 1))}
	busy := f.serve(other, http.MethodPost, snapshotsTarget, large, f.sign(other.key, other.token, http.MethodPost, snapshotsTarget, nil))
	expectError(t, busy, http.StatusServiceUnavailable, "sync_unavailable")
	if large.read != 0 {
		t.Fatal("a second full upload from the same account read its body")
	}

	if accepted := f.signed(other, http.MethodPost, snapshotsTarget, f.uploadBody(other, 1)); accepted.Code != http.StatusCreated {
		t.Fatalf("a small upload from another device on the account was refused while the account had room: %d %s", accepted.Code, accepted.Body.String())
	}
	close(slow.body.release)
	expectError(t, <-slow.done, http.StatusBadRequest, "sync_invalid")
}
