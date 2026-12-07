package server_test

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncproto"
)

type stalledBody struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (body *stalledBody) Read([]byte) (int, error) {
	body.once.Do(func() { close(body.entered) })
	<-body.release
	return 0, fmt.Errorf("fictional stalled body")
}

func (d *syncDevice) uploadSignature(timestamp uint64, key ed25519.PrivateKey) string {
	d.nonce++
	nonce := rawB64(bytes.Repeat([]byte{byte(d.nonce)}, syncproto.RequestNonceBytes))
	signed := syncproto.RequestSignature{Method: http.MethodPost, Target: "/v1/sync/snapshots", Token: d.token, Timestamp: timestamp, Nonce: nonce}
	return fmt.Sprintf("%d.%s.%s", timestamp, nonce, rawB64(ed25519.Sign(key, signed.SigningPayload())))
}

func (d *syncDevice) stalledUpload(t *testing.T, signature string) *httptest.ResponseRecorder {
	t.Helper()
	body := &stalledBody{entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan *httptest.ResponseRecorder, 1)
	header := bearer(d.token)
	header["Sesame-Request-Signature"] = signature
	go func() {
		done <- d.e.do(req{method: http.MethodPost, path: "/v1/sync/snapshots", reader: body, header: header})
	}()
	select {
	case recorder := <-done:
		return recorder
	case <-body.entered:
		close(body.release)
		<-done
		t.Fatal("the self-hosted server read an upload body before refusing it")
	case <-time.After(5 * time.Second):
		t.Fatal("the self-hosted server neither answered nor read the upload body")
	}
	return nil
}

func TestTheSelfHostedServerRefusesAnUploadItCannotAcceptBeforeReadingItsBody(t *testing.T) {
	e := newSQLiteEnv(t, withSync(t))
	issue, _ := e.setupStore.StartFirstSetup(t.Context())
	o := e.completeSetup(issue.Token, "Dana")
	enableSync(o)
	token, tokenID := e.pairedDevice(o)
	laptop := e.newSyncDevice(token, tokenID, "laptop")
	laptop.createVault()
	otherToken, otherTokenID := e.pairedDevice(o)
	outsider := e.newSyncDevice(otherToken, otherTokenID, "outsider")

	now := uint64(e.clock.Now().Unix())
	expectError(t, laptop.stalledUpload(t, laptop.uploadSignature(now-syncproto.RequestTimestampSkew-1, laptop.key)), http.StatusUnauthorized, "sync_signature_invalid")
	expectError(t, laptop.stalledUpload(t, "not-a-signature"), http.StatusUnauthorized, "sync_signature_invalid")
	expectError(t, outsider.stalledUpload(t, outsider.uploadSignature(now, outsider.key)), http.StatusForbidden, "sync_forbidden")

	if code, body := laptop.upload(1); code != http.StatusCreated {
		t.Fatalf("the laptop could not upload after the refusals: %d %v", code, body)
	}
	laptop.nonce--
	expectError(t, laptop.stalledUpload(t, laptop.uploadSignature(uint64(e.clock.Now().Unix()), laptop.key)), http.StatusConflict, "sync_replayed")
}
