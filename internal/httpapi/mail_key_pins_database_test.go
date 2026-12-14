package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"usesesame.app/backend/internal/pgpcheck"
)

const keyPinsSealedFixture = `-----BEGIN PGP MESSAGE-----

wV4D65OrMHIRoGMSAQdAF4Ehp+iU4wHDZVf9m58hBws65yJU83AZwc0BT1HV
+Qww9oAKbQpNDdhzfs/BCZIzrUMfWHfl+NABJzKEdDxyywUoCYeGz0U1bgPb
JG4Y6X1C0sC/AfDMfDNF+KZ9odXNDHfGHfCK9zyDebkNIT4R3JReVKN6Bapq
QfNWnpCq6GHd+RD+RXgYfplKCcA8JFuPSrnzExDpkh84D4GW87qsDMaHINDf
DtUzp77GHdV3ncDKmQKURmJljPnv0escbVmMIMQ70NVtmv1utpzanYgYqKKp
6+730jC859FZ6aOhXhIL8OkRfszQwqMA9SrT7t3l/54I3vsxAeAHGoBNRQF7
iCvtyjGhOPCC39jL5YteMv39jTZxAmahzFwgChAl8X/qEVreApx//4YLGStL
6ke4gszp5p9Ft+WC6BMgSfKjlXL1Oq66mVhI1yNFg4NQwY3Zdy0ZBNx3hl7d
pv2vyf3Sh1pXNx68eWvgXvbsZnZeBNVfHVpRH2iGAlG/a3oQVABrwPYHZxOt
2zB3QA+pMuba7m1LGomJ5G9iUD8TAdPdFAoStYIDRwIRddYR06rnGoHS2Lsj
bcuLC2xV8zMBj+T2+C87+BrP49fzV0nOLh0ogx0QEjE=
=J/a2
-----END PGP MESSAGE-----`

func keyPinsRequest(t *testing.T, handler http.Handler, method, token, origin, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/v1/mail/key-pins", strings.NewReader(body))
	req.RemoteAddr = prefsClientAddr(t)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func keyPinsBody(t *testing.T, version int64, sealed string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version": version, "sealed": sealed})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

type keyPinsReply struct {
	Version int64   `json:"version"`
	Sealed  *string `json:"sealed"`
}

func decodeKeyPins(t *testing.T, rec *httptest.ResponseRecorder) keyPinsReply {
	t.Helper()
	var reply keyPinsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode key pins: %v body=%s", err, rec.Body.String())
	}
	return reply
}

func storedKeyPins(t *testing.T, handler http.Handler, token string) keyPinsReply {
	t.Helper()
	rec := keyPinsRequest(t, handler, http.MethodGet, token, mailOriginForPins, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET key pins status=%d body=%s", rec.Code, rec.Body.String())
	}
	return decodeKeyPins(t, rec)
}

const mailOriginForPins = "https://mail.example.invalid"

func TestMailKeyPinsNeedATokenAndAMailbox(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsauth")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	other := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-other", "fictional-other-client-secret-12345", "https://other.example.invalid/auth/callback")
	body := keyPinsBody(t, 0, keyPinsSealedFixture)

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		for _, origin := range []string{mailOriginForPins, ""} {
			rec := keyPinsRequest(t, handler, method, "", origin, body)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"origin_not_allowed"`) {
				t.Fatalf("%s without a token from %q status=%d body=%s, want 403 origin_not_allowed", method, origin, rec.Code, rec.Body.String())
			}
		}
		if rec := keyPinsRequest(t, handler, method, other, mailOriginForPins, body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s with another client token status=%d, want 401", method, rec.Code)
		}
		if rec := keyPinsRequest(t, handler, method, token, mailOriginForPins, body); rec.Code != http.StatusNotFound {
			t.Fatalf("%s without a mailbox status=%d, want 404 body=%s", method, rec.Code, rec.Body.String())
		}
	}

	activateMailboxForPrefs(t, handler, store, aliceID, token, "pins-auth")
	rec := keyPinsRequest(t, handler, http.MethodGet, token, mailOriginForPins, "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"version":0,"sealed":null}` {
		t.Fatalf("new mailbox key pins = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("key pins Cache-Control=%q", rec.Header().Get("Cache-Control"))
	}
	for _, origin := range []string{"https://evil.example.invalid", "null"} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			if rec := keyPinsRequest(t, handler, method, token, origin, body); rec.Code != http.StatusForbidden {
				t.Fatalf("%s from %s status=%d, want 403", method, origin, rec.Code)
			}
		}
	}
	if got := storedKeyPins(t, handler, token); got.Version != 0 || got.Sealed != nil {
		t.Fatalf("refused requests stored key pins: %+v", got)
	}
}

func TestMailKeyPinsSaveWithVersionChecksPerMailbox(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsver")
	bobID, _, bobCookies, bobCSRF := seedSessionCookies(t, handler, store, "pinsbob")
	cleanupPrefsAccounts(t, store, aliceID, bobID)
	alice := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	bob := mintOIDCAccessTokenForClient(t, handler, bobCookies, bobCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, alice, "pins-alice")
	activateMailboxForPrefs(t, handler, store, bobID, bob, "pins-bob")

	rec := keyPinsRequest(t, handler, http.MethodPut, alice, mailOriginForPins, keyPinsBody(t, 0, keyPinsSealedFixture))
	if rec.Code != http.StatusOK {
		t.Fatalf("first save status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := decodeKeyPins(t, rec); got.Version != 1 || got.Sealed == nil || *got.Sealed != keyPinsSealedFixture {
		t.Fatalf("first save reply = %+v", got)
	}
	second := keyPinsSealedFixture + "\n"
	for _, stale := range []int64{0, 2, 7} {
		if rec := keyPinsRequest(t, handler, http.MethodPut, alice, mailOriginForPins, keyPinsBody(t, stale, second)); rec.Code != http.StatusConflict || errorCode(t, rec) != "mail_key_pins_changed" {
			t.Fatalf("stale version %d status=%d body=%s", stale, rec.Code, rec.Body.String())
		}
	}
	if got := storedKeyPins(t, handler, alice); got.Version != 1 || *got.Sealed != keyPinsSealedFixture {
		t.Fatalf("stale writes changed the list: %+v", got)
	}
	rec = keyPinsRequest(t, handler, http.MethodPut, alice, mailOriginForPins, keyPinsBody(t, 1, second))
	if rec.Code != http.StatusOK || decodeKeyPins(t, rec).Version != 2 {
		t.Fatalf("second save = %d %s", rec.Code, rec.Body.String())
	}
	if got := storedKeyPins(t, handler, alice); got.Version != 2 || *got.Sealed != second {
		t.Fatalf("second save stored %+v", got)
	}
	if got := storedKeyPins(t, handler, bob); got.Version != 0 || got.Sealed != nil {
		t.Fatalf("bob sees alice's key pins: %+v", got)
	}
}

func TestMailKeyPinsRefuseMalformedBodies(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsbad")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "pins-bad")

	huge := "-----BEGIN PGP MESSAGE-----\n\n" + strings.Repeat("wV4D65Or\n", 600*1024/9) + "-----END PGP MESSAGE-----"
	cases := map[string]string{
		"plain text":     keyPinsBody(t, 0, "lena@mail.example.test=ABCDEF"),
		"public key":     keyPinsBody(t, 0, strings.ReplaceAll(keyPinsSealedFixture, "PGP MESSAGE", "PGP PUBLIC KEY BLOCK")),
		"two messages":   keyPinsBody(t, 0, keyPinsSealedFixture+"\n"+keyPinsSealedFixture),
		"non ascii":      keyPinsBody(t, 0, strings.Replace(keyPinsSealedFixture, "\n\n", "\n\u00e9\n", 1)),
		"control":        keyPinsBody(t, 0, strings.Replace(keyPinsSealedFixture, "\n\n", "\n\u0007\n", 1)),
		"oversized":      keyPinsBody(t, 0, huge),
		"negative":       keyPinsBody(t, -1, keyPinsSealedFixture),
		"missing sealed": `{"version":0}`,
		"missing version": func() string {
			raw, _ := json.Marshal(map[string]any{"sealed": keyPinsSealedFixture})
			return string(raw)
		}(),
		"null sealed":   `{"version":0,"sealed":null}`,
		"unknown field": strings.TrimSuffix(keyPinsBody(t, 0, keyPinsSealedFixture), "}") + `,"pins":{}}`,
		"not json":      "version=0",
		"trailing":      keyPinsBody(t, 0, keyPinsSealedFixture) + `{}`,
	}
	for name, body := range cases {
		rec := keyPinsRequest(t, handler, http.MethodPut, token, mailOriginForPins, body)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s status=%d, want 400 body=%s", name, rec.Code, rec.Body.String())
		}
	}
	if got := storedKeyPins(t, handler, token); got.Version != 0 || got.Sealed != nil {
		t.Fatalf("malformed bodies stored key pins: %+v", got)
	}
}

func largestSealedKeyPins(t *testing.T) string {
	t.Helper()
	payload := make([]byte, 8590*45)
	payload[0] = 0xc1
	payload[1] = 0x5e
	encoded := base64.StdEncoding.EncodeToString(payload)
	var armored strings.Builder
	armored.WriteString("-----BEGIN PGP MESSAGE-----\n\n")
	for start := 0; start < len(encoded); start += 60 {
		armored.WriteString(encoded[start:min(start+60, len(encoded))])
		armored.WriteString("\n")
	}
	armored.WriteString("-----END PGP MESSAGE-----")
	sealed := armored.String()
	if len(sealed) > pgpcheck.MaxSealedMessageBytes {
		t.Fatalf("fixture is %d bytes, over the sealed limit", len(sealed))
	}
	return sealed
}

func TestMailKeyPinsAcceptTheLargestSealedListAsJSON(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsbig")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "pins-big")

	sealed := largestSealedKeyPins(t)
	body := keyPinsBody(t, 0, sealed)
	if len(body) <= pgpcheck.MaxSealedMessageBytes+8*1024 {
		t.Fatalf("body is %d bytes, want it over the sealed limit plus the old margin", len(body))
	}
	rec := keyPinsRequest(t, handler, http.MethodPut, token, mailOriginForPins, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("largest sealed list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := storedKeyPins(t, handler, token); got.Version != 1 || got.Sealed == nil || *got.Sealed != sealed {
		t.Fatalf("largest sealed list was not stored: version=%d", got.Version)
	}
}

func TestMailKeyPinsAllowOneWriterPerVersion(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsrace")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, token, "pins-race")

	for _, version := range []int64{0, 1} {
		var wg sync.WaitGroup
		codes := make(chan int, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes <- keyPinsRequest(t, handler, http.MethodPut, token, mailOriginForPins, keyPinsBody(t, version, keyPinsSealedFixture)).Code
			}()
		}
		wg.Wait()
		close(codes)
		ok, conflicts := 0, 0
		for code := range codes {
			switch code {
			case http.StatusOK:
				ok++
			case http.StatusConflict:
				conflicts++
			default:
				t.Fatalf("version %d concurrent write status=%d", version, code)
			}
		}
		if ok != 1 || conflicts != 7 {
			t.Fatalf("version %d concurrent writes ok=%d conflicts=%d, want 1 and 7", version, ok, conflicts)
		}
		if got := storedKeyPins(t, handler, token); got.Version != version+1 {
			t.Fatalf("after concurrent writes version=%d, want %d", got.Version, version+1)
		}
	}
}

func TestMailKeyPinsAreDeletedWithTheAccount(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "pinsgone")
	cleanupPrefsAccounts(t, store, aliceID)
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	mb := activateMailboxForPrefs(t, handler, store, aliceID, token, "pins-gone")
	if rec := keyPinsRequest(t, handler, http.MethodPut, token, mailOriginForPins, keyPinsBody(t, 0, keyPinsSealedFixture)); rec.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, aliceID); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	var rows int
	if err := store.DB().QueryRowContext(ctx, `SELECT count(*) FROM sesame_mail_key_pins WHERE mailbox_id = $1`, mb.ID).Scan(&rows); err != nil {
		t.Fatalf("count key pins: %v", err)
	}
	if rows != 0 {
		t.Fatalf("key pins left after account deletion: %d", rows)
	}
}
