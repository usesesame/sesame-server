package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/bits"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/pgpcheck"
	"usesesame.app/backend/internal/testdb"
)

const testMailInternalSecret = "fictional-mail-internal-secret-at-least-32-chars!"

func newMailHTTPTestEnv(t *testing.T, configure ...func(*Config)) (http.Handler, *accounts.PostgresStore, *oidcprovider.Provider, *maildir.Service) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("signing key: %v", err)
	}
	var cryptoKey [32]byte
	if _, err := rand.Read(cryptoKey[:]); err != nil {
		t.Fatalf("crypto key: %v", err)
	}
	pepper := make([]byte, 32)
	if _, err := rand.Read(pepper); err != nil {
		t.Fatalf("pepper: %v", err)
	}
	provider, err := oidcprovider.New(oidcprovider.Config{
		Issuer:        "https://account.example.invalid",
		LoginBaseURL:  "https://account.example.invalid/oauth/login",
		SigningKey:    priv,
		SigningKeyID:  "fictional-mail-http-key-1",
		SubjectPepper: pepper,
		CryptoKey:     cryptoKey,
		Clients: []oidcprovider.ClientConfig{
			{
				ID:           "sesame-mail",
				RedirectURIs: []string{"https://mail.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-mail-client-secret-12345"),
			},
			{
				ID:           "sesame-other",
				RedirectURIs: []string{"https://other.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-other-client-secret-12345"),
			},
		},
		Backend: oidcprovider.NewPostgresBackend(store.DB()),
	})
	if err != nil {
		t.Fatalf("new oidc provider: %v", err)
	}
	mailSvc, err := maildir.New(store.DB(), maildir.Config{
		PrimaryDomain: "mail.example.test",
		OIDCClientID:  "sesame-mail",
		SubjectPepper: pepper,
		Names:         openTestNames(t, store.DB()),
	})
	if err != nil {
		t.Fatalf("new maildir: %v", err)
	}
	config := Config{
		DeploymentProfile:  DeploymentProfileProject,
		AllowedOrigin:      "https://account.example.invalid",
		MailOrigin:         "https://mail.example.invalid",
		WebBaseURL:         "https://account.example.invalid",
		SessionSecure:      true,
		Accounts:           store,
		OIDC:               provider,
		MailDir:            mailSvc,
		MailInternalSecret: testMailInternalSecret,
	}
	for _, apply := range configure {
		apply(&config)
	}
	handler := New(config)
	t.Cleanup(func() {
		if err := forgetClientRateLimits(store.DB(), config.AdminIPPepper, "192.0.2.1:1234"); err != nil {
			t.Error(err)
		}
	})
	return handler, store, provider, mailSvc
}

func mintOIDCAccessTokenForClient(t *testing.T, handler http.Handler, cookies []*http.Cookie, csrf, clientID, clientSecret, redirectURI string) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authParams := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {"openid email products"},
		"state":                 {"state-mail-test-123456"},
		"nonce":                 {"nonce-mail-test-123456"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	authReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+authParams.Encode(), nil)
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusFound {
		t.Fatalf("authorize status=%d body=%s", authRec.Code, authRec.Body.String())
	}
	loc, err := url.Parse(authRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login location: %v", err)
	}
	reqID := loc.Query().Get("id")
	approveBody, _ := json.Marshal(map[string]string{"requestId": reqID})
	approveReq := httptest.NewRequest(http.MethodPost, "/v1/account/oidc/approve", bytes.NewReader(approveBody))
	approveReq.RemoteAddr = prefsClientAddr(t)
	approveReq.Header.Set("Origin", "https://account.example.invalid")
	approveReq.Header.Set("Content-Type", "application/json")
	approveReq.Header.Set("X-Sesame-CSRF", csrf)
	for _, c := range cookies {
		approveReq.AddCookie(c)
	}
	approveRec := httptest.NewRecorder()
	handler.ServeHTTP(approveRec, approveReq)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", approveRec.Code, approveRec.Body.String())
	}
	var approved struct {
		RedirectURL string `json:"redirectUrl"`
	}
	if err := json.Unmarshal(approveRec.Body.Bytes(), &approved); err != nil {
		t.Fatalf("decode approve: %v", err)
	}
	cbURL, _ := url.Parse(approved.RedirectURL)
	cbReq := httptest.NewRequest(http.MethodGet, cbURL.RequestURI(), nil)
	for _, c := range cookies {
		cbReq.AddCookie(c)
	}
	cbRec := httptest.NewRecorder()
	handler.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("callback status=%d body=%s", cbRec.Code, cbRec.Body.String())
	}
	finalLoc, _ := url.Parse(cbRec.Header().Get("Location"))
	code := finalLoc.Query().Get("code")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	tokReq := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.SetBasicAuth(clientID, clientSecret)
	tokRec := httptest.NewRecorder()
	handler.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token status=%d body=%s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	return tokResp.AccessToken
}

func makeValidPGPArmorForHTTPTest(t *testing.T) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519: %v", err)
	}
	created := uint32(time.Now().UTC().Add(-time.Hour).Unix())
	oidEd := []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0xda, 0x47, 0x0f, 0x01}
	oidCv := []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0x97, 0x55, 0x01, 0x05, 0x01}
	wrap := func(tag byte, body []byte) []byte {
		var out bytes.Buffer
		out.WriteByte(0xC0 | tag)
		if len(body) < 192 {
			out.WriteByte(byte(len(body)))
		} else {
			adj := len(body) - 192
			out.WriteByte(byte((adj >> 8) + 192))
			out.WriteByte(byte(adj & 0xFF))
		}
		out.Write(body)
		return out.Bytes()
	}
	mpi := func(raw []byte) []byte {
		for len(raw) > 0 && raw[0] == 0 {
			raw = raw[1:]
		}
		bitLen := (len(raw)-1)*8 + bits.Len8(raw[0])
		out := make([]byte, 2+len(raw))
		binary.BigEndian.PutUint16(out[:2], uint16(bitLen))
		copy(out[2:], raw)
		return out
	}
	sub := func(typ byte, payload []byte) []byte {
		out := make([]byte, 2+len(payload))
		out[0] = byte(1 + len(payload))
		out[1] = typ
		copy(out[2:], payload)
		return out
	}
	u32 := func(typ byte, v uint32) []byte {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		return sub(typ, b[:])
	}
	v4Prefix := func(body []byte) []byte {
		out := make([]byte, 3+len(body))
		out[0] = 0x99
		binary.BigEndian.PutUint16(out[1:3], uint16(len(body)))
		copy(out[3:], body)
		return out
	}
	uidPrefix := func(uid []byte) []byte {
		out := make([]byte, 5+len(uid))
		out[0] = 0xB4
		binary.BigEndian.PutUint32(out[1:5], uint32(len(uid)))
		copy(out[5:], uid)
		return out
	}
	sign := func(sigType byte, hs []byte, prefixes ...[]byte) []byte {
		var hdr bytes.Buffer
		hdr.WriteByte(4)
		hdr.WriteByte(sigType)
		hdr.WriteByte(22)
		hdr.WriteByte(8)
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(hs)))
		hdr.Write(l[:])
		hdr.Write(hs)
		var tr [6]byte
		tr[0] = 4
		tr[1] = 0xFF
		binary.BigEndian.PutUint32(tr[2:6], uint32(hdr.Len()))
		h := sha256.New()
		for _, p := range prefixes {
			h.Write(p)
		}
		h.Write(hdr.Bytes())
		h.Write(tr[:])
		digest := h.Sum(nil)
		sig := ed25519.Sign(priv, digest)
		var pkt bytes.Buffer
		pkt.Write(hdr.Bytes())
		pkt.Write([]byte{0, 0})
		pkt.Write(digest[:2])
		pkt.Write(mpi(sig[:32]))
		pkt.Write(mpi(sig[32:]))
		return pkt.Bytes()
	}
	crc24 := func(data []byte) uint32 {
		crc := uint32(0xB704CE)
		for _, b := range data {
			crc ^= uint32(b) << 16
			for i := 0; i < 8; i++ {
				crc <<= 1
				if crc&0x1000000 != 0 {
					crc ^= 0x1864CFB
				}
			}
		}
		return crc & 0xFFFFFF
	}

	var pBody bytes.Buffer
	pBody.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	pBody.Write(ts[:])
	pBody.WriteByte(22)
	pBody.WriteByte(byte(len(oidEd)))
	pBody.Write(oidEd)
	pBody.Write(mpi(append([]byte{0x40}, pub...)))

	uid := []byte("HTTP Test <http@example.test>")
	var ss bytes.Buffer
	ss.Write(u32(2, created))
	ss.Write(sub(27, []byte{0x03}))
	selfSig := sign(0x13, ss.Bytes(), v4Prefix(pBody.Bytes()), uidPrefix(uid))

	var subBody bytes.Buffer
	subBody.WriteByte(4)
	subBody.Write(ts[:])
	subBody.WriteByte(18)
	subBody.WriteByte(byte(len(oidCv)))
	subBody.Write(oidCv)
	pt := make([]byte, 33)
	pt[0] = 0x40
	for i := 1; i < len(pt); i++ {
		pt[i] = byte(i + 9)
	}
	subBody.Write(mpi(pt))
	subBody.Write([]byte{3, 1, 8, 9})
	var bs bytes.Buffer
	bs.Write(u32(2, created))
	bs.Write(sub(27, []byte{0x0C}))
	bindSig := sign(0x18, bs.Bytes(), v4Prefix(pBody.Bytes()), v4Prefix(subBody.Bytes()))

	var raw bytes.Buffer
	raw.Write(wrap(6, pBody.Bytes()))
	raw.Write(wrap(13, uid))
	raw.Write(wrap(2, selfSig))
	raw.Write(wrap(14, subBody.Bytes()))
	raw.Write(wrap(2, bindSig))

	crc := crc24(raw.Bytes())
	crcB64 := base64.StdEncoding.EncodeToString([]byte{byte(crc >> 16), byte(crc >> 8), byte(crc)})
	return "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\n" + base64.StdEncoding.EncodeToString(raw.Bytes()) + "\n=" + crcB64 + "\n-----END PGP PUBLIC KEY BLOCK-----\n"
}

func TestMailHTTPEndToEndBearerSessionInternalSecretAndWKD(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "mailalice")
	bobID, _, bobCookies, bobCSRF := seedSessionCookies(t, handler, store, "mailbob")
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id IN ($1, $2)`, aliceID, bobID)
	})

	mailToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", "fictional-mail-client-secret-12345", "https://mail.example.invalid/auth/callback")
	otherToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-other", "fictional-other-client-secret-12345", "https://other.example.invalid/auth/callback")

	wrongAudReq := httptest.NewRequest(http.MethodGet, "/v1/mail/mailbox", nil)
	wrongAudReq.Header.Set("Authorization", "Bearer "+otherToken)
	wrongAudRec := httptest.NewRecorder()
	handler.ServeHTTP(wrongAudRec, wrongAudReq)
	if wrongAudRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong OIDC audience status = %d, want 401", wrongAudRec.Code)
	}

	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET username = 'alice-http' WHERE id = $1`, aliceID); err != nil {
		t.Fatalf("name alice: %v", err)
	}
	actReq := httptest.NewRequest(http.MethodPost, "/v1/mail/mailbox", strings.NewReader(`{"localPart":"alice-http"}`))
	actReq.Header.Set("Authorization", "Bearer "+mailToken)
	actReq.Header.Set("Origin", "https://mail.example.invalid")
	actReq.Header.Set("Content-Type", "application/json")
	actRec := httptest.NewRecorder()
	handler.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusCreated {
		t.Fatalf("activate status = %d body=%s", actRec.Code, actRec.Body.String())
	}
	var mb maildir.Mailbox
	if err := json.Unmarshal(actRec.Body.Bytes(), &mb); err != nil {
		t.Fatalf("decode mailbox: %v", err)
	}

	keyArmor := makeValidPGPArmorForHTTPTest(t)
	keyBody, _ := json.Marshal(map[string]string{"publicKey": keyArmor})
	keyReq := httptest.NewRequest(http.MethodPut, "/v1/mail/pgp-key", bytes.NewReader(keyBody))
	keyReq.Header.Set("Authorization", "Bearer "+mailToken)
	keyReq.Header.Set("Content-Type", "application/json")
	keyRec := httptest.NewRecorder()
	handler.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusOK {
		t.Fatalf("register pgp key status = %d body=%s", keyRec.Code, keyRec.Body.String())
	}

	hash := pgpcheck.WKDHash("alice-http")
	wkdAdv := httptest.NewRequest(http.MethodGet, "/.well-known/openpgpkey/mail.example.test/hu/"+hash, nil)
	wkdAdv.Header.Set("Origin", "https://account.example.invalid")
	wkdAdvRec := httptest.NewRecorder()
	handler.ServeHTTP(wkdAdvRec, wkdAdv)
	if wkdAdvRec.Code != http.StatusOK || wkdAdvRec.Header().Get("Content-Type") != "application/octet-stream" || len(wkdAdvRec.Body.Bytes()) == 0 {
		t.Fatalf("WKD advanced status=%d ct=%q len=%d", wkdAdvRec.Code, wkdAdvRec.Header().Get("Content-Type"), wkdAdvRec.Body.Len())
	}
	if wkdAdvRec.Header().Get("Access-Control-Allow-Origin") != "*" || wkdAdvRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("WKD CORS headers invalid: ACAO=%q ACAC=%q", wkdAdvRec.Header().Get("Access-Control-Allow-Origin"), wkdAdvRec.Header().Get("Access-Control-Allow-Credentials"))
	}

	unknownPolicy := httptest.NewRequest(http.MethodGet, "/.well-known/openpgpkey/unhosted.example.invalid/policy", nil)
	unknownPolicyRec := httptest.NewRecorder()
	handler.ServeHTTP(unknownPolicyRec, unknownPolicy)
	if unknownPolicyRec.Code != http.StatusNotFound {
		t.Fatalf("WKD unknown domain policy status=%d, want 404", unknownPolicyRec.Code)
	}

	wkdDirect := httptest.NewRequest(http.MethodGet, "/.well-known/openpgpkey/hu/"+hash, nil)
	wkdDirect.Host = "openpgpkey.mail.example.test:443"
	wkdDirectRec := httptest.NewRecorder()
	handler.ServeHTTP(wkdDirectRec, wkdDirect)
	if wkdDirectRec.Code != http.StatusOK || !bytes.Equal(wkdDirectRec.Body.Bytes(), wkdAdvRec.Body.Bytes()) {
		t.Fatalf("WKD direct status=%d bytesMatch=%v", wkdDirectRec.Code, bytes.Equal(wkdDirectRec.Body.Bytes(), wkdAdvRec.Body.Bytes()))
	}

	aliasReq := httptest.NewRequest(http.MethodPost, "/v1/mail/aliases", strings.NewReader(`{"localPart":"shop-http"}`))
	aliasReq.Header.Set("Origin", "https://account.example.invalid")
	aliasReq.Header.Set("Content-Type", "application/json")
	aliasReq.Header.Set("X-Sesame-CSRF", aliceCSRF)
	for _, c := range aliceCookies {
		aliasReq.AddCookie(c)
	}
	aliasRec := httptest.NewRecorder()
	handler.ServeHTTP(aliasRec, aliasReq)
	if aliasRec.Code != http.StatusCreated {
		t.Fatalf("cookie-session alias create status=%d body=%s", aliasRec.Code, aliasRec.Body.String())
	}
	var alias maildir.Alias
	if err := json.Unmarshal(aliasRec.Body.Bytes(), &alias); err != nil {
		t.Fatalf("decode alias: %v", err)
	}

	idorReq := httptest.NewRequest(http.MethodDelete, "/v1/mail/aliases/"+alias.ID, nil)
	idorReq.Header.Set("Origin", "https://account.example.invalid")
	idorReq.Header.Set("X-Sesame-CSRF", bobCSRF)
	for _, c := range bobCookies {
		idorReq.AddCookie(c)
	}
	idorRec := httptest.NewRecorder()
	handler.ServeHTTP(idorRec, idorReq)
	if idorRec.Code != http.StatusNotFound {
		t.Fatalf("cross-account alias delete status=%d, want 404", idorRec.Code)
	}

	unauthInternal := httptest.NewRequest(http.MethodGet, "/v1/internal/mail/directory/subject/"+mb.OIDCSub, nil)
	unauthInternalRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthInternalRec, unauthInternal)
	if unauthInternalRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing internal secret status=%d, want 401", unauthInternalRec.Code)
	}

	browserInternal := httptest.NewRequest(http.MethodGet, "/v1/internal/mail/directory/subject/"+mb.OIDCSub, nil)
	browserInternal.Header.Set("Origin", "https://account.example.invalid")
	browserInternal.Header.Set(mailInternalAuthHeader, testMailInternalSecret)
	browserInternalRec := httptest.NewRecorder()
	handler.ServeHTTP(browserInternalRec, browserInternal)
	if browserInternalRec.Code != http.StatusForbidden {
		t.Fatalf("browser origin on internal route status=%d, want 403", browserInternalRec.Code)
	}

	authInternal := httptest.NewRequest(http.MethodGet, "/v1/internal/mail/directory/subject/"+mb.OIDCSub, nil)
	authInternal.Header.Set(mailInternalAuthHeader, testMailInternalSecret)
	authInternalRec := httptest.NewRecorder()
	handler.ServeHTTP(authInternalRec, authInternal)
	if authInternalRec.Code != http.StatusOK {
		t.Fatalf("internal directory lookup status=%d body=%s", authInternalRec.Code, authInternalRec.Body.String())
	}

	stalwartPayload := `{"context":{"stage":"DATA","protocol":{"version":1},"tls":{"cipher":"TLS_AES_256_GCM_SHA384"},"queue":{"id":"q1"}},"envelope":{"from":{"address":"ext@partner.test","parameters":null},"to":[{"address":"alice-http@mail.example.test","parameters":null}]},"message":{"size":2048}}`
	hookReq := httptest.NewRequest(http.MethodPost, "/v1/internal/mail/mta-hook", strings.NewReader(stalwartPayload))
	hookReq.Header.Set("Content-Type", "application/json")
	hookReq.Header.Set(mailInternalAuthHeader, testMailInternalSecret)
	hookRec := httptest.NewRecorder()
	handler.ServeHTTP(hookRec, hookReq)
	if hookRec.Code != http.StatusOK {
		t.Fatalf("internal mta-hook status=%d body=%s", hookRec.Code, hookRec.Body.String())
	}
	var hookDecision maildir.MTAHookResponse
	if err := json.Unmarshal(hookRec.Body.Bytes(), &hookDecision); err != nil {
		t.Fatalf("decode hook decision: %v", err)
	}
	if hookDecision.Action != "accept" {
		t.Fatalf("inbound stalwart v1.2.3 hook action = %q, want accept", hookDecision.Action)
	}

	_ = context.Background()
}

func TestMailWKDErrorRepliesAllowAnyOrigin(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	check := func(label string, rec *httptest.ResponseRecorder, wantStatus int) {
		t.Helper()
		if rec.Code != wantStatus {
			t.Fatalf("%s status=%d, want %d body=%s", label, rec.Code, wantStatus, rec.Body.String())
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("%s Access-Control-Allow-Origin=%q, want *", label, got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("%s Access-Control-Allow-Credentials=%q, want none", label, got)
		}
	}
	client := make([]byte, 3)
	if _, err := rand.Read(client); err != nil {
		t.Fatalf("client address: %v", err)
	}
	remote := fmt.Sprintf("10.%d.%d.%d:40000", client[0], client[1], client[2])
	get := func(path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.RemoteAddr = remote
		request.Header.Set("Origin", "https://mail.example.invalid")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		return rec
	}
	missingKey := "/.well-known/openpgpkey/mail.example.test/hu/" + pgpcheck.WKDHash("nobody-here")
	check("missing key", get(missingKey), http.StatusNotFound)
	check("unknown path", get("/.well-known/openpgpkey/mail.example.test/other"), http.StatusNotFound)
	check("unhosted policy", get("/.well-known/openpgpkey/unhosted.example.invalid/policy"), http.StatusNotFound)
	closed, err := sql.Open("pgx", testdb.URL(t))
	if err != nil {
		t.Fatalf("open second handle: %v", err)
	}
	broken, err := maildir.New(closed, maildir.Config{PrimaryDomain: "mail.example.test", OIDCClientID: "sesame-mail", SubjectPepper: make([]byte, 32), Names: &names.Claims{}})
	if err != nil {
		t.Fatalf("new maildir on second handle: %v", err)
	}
	_ = closed.Close()
	failingHandler := New(Config{
		DeploymentProfile: DeploymentProfileProject,
		AllowedOrigin:     "https://account.example.invalid",
		MailOrigin:        "https://mail.example.invalid",
		WebBaseURL:        "https://account.example.invalid",
		SessionSecure:     true,
		Accounts:          store,
		MailDir:           broken,
	})
	failing := httptest.NewRequest(http.MethodGet, missingKey, nil)
	failing.RemoteAddr = remote
	failing.Header.Set("Origin", "https://mail.example.invalid")
	failingRec := httptest.NewRecorder()
	failingHandler.ServeHTTP(failingRec, failing)
	check("lookup failure", failingRec, http.StatusInternalServerError)
	var limited *httptest.ResponseRecorder
	for range 301 {
		limited = get(missingKey)
	}
	check("rate limited", limited, http.StatusTooManyRequests)
}

const testNameKey = "fictional-name-pepper-shared-by-database-tests"

func openTestNames(t *testing.T, db *sql.DB) *names.Claims {
	t.Helper()
	claims, err := names.Open(context.Background(), db, testNameKey)
	if err != nil || !claims.Ready() {
		t.Fatalf("open name claims: ready=%v err=%v", claims.Ready(), err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
	})
	return claims
}

func postMailboxActivation(t *testing.T, handler http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/mail/mailbox", strings.NewReader(body))
	req.RemoteAddr = prefsClientAddr(t)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://mail.example.invalid")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAStrangerIsToldThatMailIsByInvitation(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "mailstranger")
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET username = 'mail-stranger', mail_invited = FALSE WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", "fictional-mail-client-secret-12345", "https://mail.example.invalid/auth/callback")
	rec := postMailboxActivation(t, handler, token, `{"localPart":"mail-stranger"}`)
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "mail_invitation_required" || !strings.Contains(rec.Body.String(), "open by invitation") {
		t.Fatalf("activation = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAMailboxOpensOnTheUsernameOverHTTP(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "mailnamed")
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, aliceID)
	})
	token := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", "fictional-mail-client-secret-12345", "https://mail.example.invalid/auth/callback")

	if rec := postMailboxActivation(t, handler, token, `{"localPart":"mail-named"}`); rec.Code != http.StatusConflict || errorCode(t, rec) != "username_required" {
		t.Fatalf("activation without a username = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET username = 'mail-named' WHERE id = $1`, aliceID); err != nil {
		t.Fatalf("name the account: %v", err)
	}
	if rec := postMailboxActivation(t, handler, token, `{"localPart":"mail-other"}`); rec.Code != http.StatusConflict || errorCode(t, rec) != "mailbox_name_mismatch" {
		t.Fatalf("activation on another name = %d %s", rec.Code, rec.Body.String())
	}
	rec := postMailboxActivation(t, handler, token, `{}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("activation with no name = %d %s", rec.Code, rec.Body.String())
	}
	var mb maildir.Mailbox
	if err := json.Unmarshal(rec.Body.Bytes(), &mb); err != nil || !strings.HasPrefix(mb.PrimaryAddress, "mail-named@") {
		t.Fatalf("mailbox = %+v, %v", mb, err)
	}
}

func TestTheMailboxSaysWhetherBillingIsOn(t *testing.T) {
	for name, test := range map[string]struct {
		configure []func(*Config)
		want      bool
	}{
		"off": {nil, false},
		"on": {[]func(*Config){func(config *Config) {
			config.Billing = billing.NewStore(config.Accounts.(*accounts.PostgresStore).DB(), "price_fictionalMonthly", "price_fictionalYearly")
			config.Stripe = newFakeStripe(t).client(t)
		}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			handler, store, _, _ := newMailHTTPTestEnv(t, test.configure...)
			accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "mailbilling"+name)
			cleanupPrefsAccounts(t, store, accountID)
			token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
			if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET username = $2 WHERE id = $1`, accountID, "mail-billing-"+name); err != nil {
				t.Fatal(err)
			}
			opened := postMailboxActivation(t, handler, token, `{}`)
			request := httptest.NewRequest(http.MethodGet, "/v1/mail/mailbox", nil)
			request.RemoteAddr = prefsClientAddr(t)
			request.Header.Set("Authorization", "Bearer "+token)
			read := httptest.NewRecorder()
			handler.ServeHTTP(read, request)
			for answer, status := range map[*httptest.ResponseRecorder]int{opened: http.StatusCreated, read: http.StatusOK} {
				var mailbox struct {
					Billing        *bool  `json:"billing"`
					PrimaryAddress string `json:"primaryAddress"`
				}
				if err := json.Unmarshal(answer.Body.Bytes(), &mailbox); err != nil || answer.Code != status {
					t.Fatalf("mailbox = %d %s", answer.Code, answer.Body.String())
				}
				if mailbox.Billing == nil || *mailbox.Billing != test.want || mailbox.PrimaryAddress != "mail-billing-"+name+"@mail.example.test" {
					t.Fatalf("mailbox answer = %s, want billing %v", answer.Body.String(), test.want)
				}
			}
		})
	}
}

func TestThePersonAndTheEngineNeverSeeAPauseReason(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	ctx := context.Background()
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "mailquiet")
	cleanupPrefsAccounts(t, store, accountID)
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET username = 'mail-quiet' WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if rec := postMailboxActivation(t, handler, token, `{}`); rec.Code != http.StatusCreated {
		t.Fatalf("activation = %d %s", rec.Code, rec.Body.String())
	}
	engine := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set(mailInternalAuthHeader, testMailInternalSecret)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		return rec
	}
	recipient := "/v1/internal/mail/directory/recipient?address=mail-quiet%40mail.example.test"
	for _, reason := range []string{"staff_reason_withheld", "staff_abuse", "complaint_threshold_exceeded"} {
		if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_reason = $2, outbound_paused_at = NOW(), outbound_paused_until = NOW() + INTERVAL '1 hour' WHERE account_id = $1`, accountID, reason); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/v1/mail/mailbox", nil)
		request.RemoteAddr = prefsClientAddr(t)
		request.Header.Set("Authorization", "Bearer "+token)
		read := httptest.NewRecorder()
		handler.ServeHTTP(read, request)
		for who, rec := range map[string]*httptest.ResponseRecorder{"person reads": read, "person opens": postMailboxActivation(t, handler, token, `{}`), "engine": engine(recipient)} {
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"outboundEnabled":false`) {
				t.Fatalf("%s with %s = %d %s", who, reason, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), reason) || strings.Contains(rec.Body.String(), "Reason") {
				t.Fatalf("%s learns the reason %s: %s", who, reason, rec.Body.String())
			}
		}
	}
}

func TestTheEngineRetriesMailToASuspendedAccountForTwoDays(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	ctx := context.Background()
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, "mailretry")
	cleanupPrefsAccounts(t, store, accountID)
	token := mintOIDCAccessTokenForClient(t, handler, cookies, csrf, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET username = 'mail-retry' WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if rec := postMailboxActivation(t, handler, token, `{}`); rec.Code != http.StatusCreated {
		t.Fatalf("activation = %d %s", rec.Code, rec.Body.String())
	}
	engine := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set(mailInternalAuthHeader, testMailInternalSecret)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		return rec
	}
	recipient := "/v1/internal/mail/directory/recipient?address=mail-retry%40mail.example.test"

	identities := map[string]func(*http.Request){
		"a token": func(request *http.Request) { request.Header.Set("Authorization", "Bearer "+token) },
		"a session": func(request *http.Request) {
			request.Header.Set("Origin", "https://account.example.invalid")
			for _, cookie := range cookies {
				request.AddCookie(cookie)
			}
		},
	}
	person := func(identify func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/v1/mail/mailbox", nil)
		request.RemoteAddr = prefsClientAddr(t)
		identify(request)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		return rec
	}
	for how, identify := range identities {
		if rec := person(identify); rec.Code != http.StatusOK {
			t.Fatalf("active person with %s = %d %s", how, rec.Code, rec.Body.String())
		}
	}
	for age, want := range map[string]int{"1 hour": http.StatusLocked, "49 hours": http.StatusNotFound} {
		if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() - $2::interval, suspended_reason = 'reason_withheld', suspended_until = NOW() + INTERVAL '1 hour' WHERE id = $1`, accountID, age); err != nil {
			t.Fatal(err)
		}
		for how, identify := range identities {
			if rec := person(identify); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "restrict") || strings.Contains(rec.Body.String(), "suspend") {
				t.Fatalf("suspended person with %s = %d %s, want 401", how, rec.Code, rec.Body.String())
			}
		}
		if rec := engine(recipient); rec.Code != want || strings.Contains(rec.Body.String(), "restrict") || strings.Contains(rec.Body.String(), "suspend") {
			t.Fatalf("recipient lookup %s after the suspension = %d %s, want %d", age, rec.Code, rec.Body.String(), want)
		}
	}
}
