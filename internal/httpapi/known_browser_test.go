package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const knownBrowserTestPepper = "fictional-known-browser-pepper-0123456789"

func knownBrowserTestAPI(pepper string, secure bool) *api {
	return &api{config: Config{AdminIPPepper: pepper, SessionSecure: secure}}
}

func knownBrowserTestUser(email string) accounts.User {
	return accounts.User{ID: "fictional-account-1", Email: email, SecurityGeneration: 4}
}

func issuedKnownBrowserCookie(t *testing.T, service *api, email string, now time.Time) *http.Cookie {
	t.Helper()
	recorder := httptest.NewRecorder()
	service.rememberBrowser(recorder, knownBrowserTestUser(email), now)
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies set = %d, want 1", len(cookies))
	}
	return cookies[0]
}

func requestWithCookie(cookie *http.Cookie) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	if cookie != nil {
		request.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	return request
}

func TestAKnownBrowserCookieOpensOnlyForItsEmail(t *testing.T) {
	service := knownBrowserTestAPI(knownBrowserTestPepper, true)
	now := time.Now()
	cookie := issuedKnownBrowserCookie(t, service, "Owner@Example.invalid", now)

	if cookie.Name != "__Host-sesame_browser" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode ||
		cookie.Path != "/" || cookie.Domain != "" || cookie.MaxAge != int(knownBrowserLifetime.Seconds()) {
		t.Fatalf("cookie attributes = %+v", cookie)
	}
	shared := &api{config: Config{AdminIPPepper: knownBrowserTestPepper, SessionSecure: true, SessionDomain: "example.invalid"}}
	if sharedCookie := issuedKnownBrowserCookie(t, shared, "owner@example.invalid", now); sharedCookie.Name != "sesame_browser" || sharedCookie.Domain != "example.invalid" || !sharedCookie.Secure {
		t.Fatalf("cookie with a session domain = %+v", sharedCookie)
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(cookie), "owner@example.invalid", now); !ok {
		t.Fatal("the browser that signed in is not known for its own email")
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(cookie), "someone-else@example.invalid", now); ok {
		t.Fatal("a cookie for one email opened another")
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(nil), "owner@example.invalid", now); ok {
		t.Fatal("a browser without the cookie is known")
	}

	other := knownBrowserTestAPI(strings.Repeat("x", 40), true)
	if _, ok := other.knownBrowserFor(requestWithCookie(cookie), "owner@example.invalid", now); ok {
		t.Fatal("a cookie signed under another pepper was accepted")
	}
}

func TestAKnownBrowserCookieEndsWhenTheAccountSecurityChanges(t *testing.T) {
	service := knownBrowserTestAPI(knownBrowserTestPepper, true)
	now := time.Now()
	owner := knownBrowserTestUser("owner@example.invalid")
	browser, ok := service.knownBrowserFor(requestWithCookie(issuedKnownBrowserCookie(t, service, owner.Email, now)), owner.Email, now)
	if !ok || !browser.belongsTo(owner) {
		t.Fatal("the cookie does not belong to the account that signed in")
	}
	raised := owner
	raised.SecurityGeneration++
	if browser.belongsTo(raised) {
		t.Fatal("a cookie from before a security change still counts")
	}
	recreated := owner
	recreated.ID = "fictional-account-2"
	if browser.belongsTo(recreated) {
		t.Fatal("a cookie from a deleted account counts for a new account with the same email")
	}
}

func TestATamperedOrStaleKnownBrowserCookieIsIgnored(t *testing.T) {
	service := knownBrowserTestAPI(knownBrowserTestPepper, false)
	now := time.Now()
	cookie := issuedKnownBrowserCookie(t, service, "owner@example.invalid", now)
	if cookie.Name != "sesame_browser" || cookie.Secure {
		t.Fatalf("an insecure test server set %+v", cookie)
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	for name, offset := range map[string]int{"issued time": 3, "nonce": 12, "generation": 8 + knownBrowserNonceBytes + 7, "account": knownBrowserPayloadBytes - 1, "mac": len(raw) - 1} {
		changed := append([]byte(nil), raw...)
		changed[offset] ^= 0x01
		forged := &http.Cookie{Name: cookie.Name, Value: base64.RawURLEncoding.EncodeToString(changed)}
		if _, ok := service.knownBrowserFor(requestWithCookie(forged), "owner@example.invalid", now); ok {
			t.Fatalf("a cookie with a changed %s was accepted", name)
		}
	}
	for name, value := range map[string]string{
		"empty":      "",
		"short":      cookie.Value[:20],
		"long":       cookie.Value + "AAAA",
		"not base64": strings.Repeat("*", len(cookie.Value)),
	} {
		if _, ok := service.knownBrowserFor(requestWithCookie(&http.Cookie{Name: cookie.Name, Value: value}), "owner@example.invalid", now); ok {
			t.Fatalf("a %s cookie was accepted", name)
		}
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(cookie), "owner@example.invalid", now.Add(knownBrowserLifetime+time.Minute)); ok {
		t.Fatal("an expired cookie was accepted")
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(cookie), "owner@example.invalid", now.Add(knownBrowserLifetime-time.Minute)); !ok {
		t.Fatal("a cookie inside its lifetime was refused")
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(cookie), "owner@example.invalid", now.Add(-time.Hour)); ok {
		t.Fatal("a cookie issued in the future was accepted")
	}
}

func TestNoKnownBrowserCookieWithoutAStrongPepper(t *testing.T) {
	strong := knownBrowserTestAPI(knownBrowserTestPepper, true)
	now := time.Now()
	cookie := issuedKnownBrowserCookie(t, strong, "owner@example.invalid", now)
	for _, pepper := range []string{"", strings.Repeat("p", knownBrowserMinimumPepper-1)} {
		weak := knownBrowserTestAPI(pepper, true)
		recorder := httptest.NewRecorder()
		weak.rememberBrowser(recorder, knownBrowserTestUser("owner@example.invalid"), now)
		if cookies := recorder.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("a pepper of %d characters issued %v", len(pepper), cookies)
		}
		mintedWithWeakKey := issuedKnownBrowserCookieWithKey(t, []byte(pepper), "owner@example.invalid", now)
		if _, ok := weak.knownBrowserFor(requestWithCookie(&http.Cookie{Name: cookie.Name, Value: mintedWithWeakKey}), "owner@example.invalid", now); ok {
			t.Fatalf("a pepper of %d characters accepted a cookie", len(pepper))
		}
	}
}

func issuedKnownBrowserCookieWithKey(t *testing.T, pepper []byte, email string, now time.Time) string {
	t.Helper()
	derived := hmac.New(sha256.New, pepper)
	derived.Write([]byte("sesame known browser key v1"))
	key := derived.Sum(nil)
	user := knownBrowserTestUser(email)
	raw := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
	raw = append(raw, make([]byte, knownBrowserNonceBytes)...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(user.SecurityGeneration))
	raw = append(raw, knownBrowserAccountTag(key, user.ID)...)
	raw = append(raw, knownBrowserMAC(key, email, raw)...)
	return base64.RawURLEncoding.EncodeToString(raw)
}
