package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const (
	knownBrowserCookieBase    = "sesame_browser"
	knownBrowserLifetime      = 90 * 24 * time.Hour
	knownBrowserNonceBytes    = 16
	knownBrowserMinimumPepper = 32
	knownBrowserFutureSkew    = 5 * time.Minute
	knownBrowserAccountBytes  = 16
	knownBrowserPayloadBytes  = 8 + knownBrowserNonceBytes + 8 + knownBrowserAccountBytes
)

var knownBrowserEncodedLength = base64.RawURLEncoding.EncodedLen(knownBrowserPayloadBytes + sha256.Size)

type knownBrowser struct {
	nonce      [knownBrowserNonceBytes]byte
	generation int64
	account    [knownBrowserAccountBytes]byte
	key        []byte
}

type accountLookup struct {
	user         accounts.User
	passwordHash string
	err          error
}

func (a *api) knownBrowserKey() ([]byte, bool) {
	if len(a.config.AdminIPPepper) < knownBrowserMinimumPepper {
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(a.config.AdminIPPepper))
	mac.Write([]byte("sesame known browser key v1"))
	return mac.Sum(nil), true
}

func (a *api) knownBrowserCookieName() string {
	return hostOnlySecureCookieName(knownBrowserCookieBase, a.config.SessionDomain, a.config.SessionSecure)
}

func knownBrowserAccountTag(key []byte, accountID string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("sesame known browser account v1\x00"))
	mac.Write([]byte(accountID))
	return mac.Sum(nil)[:knownBrowserAccountBytes]
}

func knownBrowserMAC(key []byte, signInName string, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("sesame known browser v1\x00"))
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(signInName))))
	mac.Write([]byte{0})
	mac.Write(payload)
	return mac.Sum(nil)
}

func (a *api) knownBrowserFor(request *http.Request, signInName string, now time.Time) (knownBrowser, bool) {
	key, ok := a.knownBrowserKey()
	if !ok {
		return knownBrowser{}, false
	}
	cookie, err := request.Cookie(a.knownBrowserCookieName())
	if err != nil || len(cookie.Value) != knownBrowserEncodedLength {
		return knownBrowser{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(raw) != knownBrowserPayloadBytes+sha256.Size {
		return knownBrowser{}, false
	}
	payload := raw[:knownBrowserPayloadBytes]
	if !hmac.Equal(raw[knownBrowserPayloadBytes:], knownBrowserMAC(key, signInName, payload)) {
		return knownBrowser{}, false
	}
	issued := binary.BigEndian.Uint64(payload[:8])
	if issued > uint64(now.Add(knownBrowserFutureSkew).Unix()) || now.Sub(time.Unix(int64(issued), 0)) > knownBrowserLifetime {
		return knownBrowser{}, false
	}
	browser := knownBrowser{key: key, generation: int64(binary.BigEndian.Uint64(payload[8+knownBrowserNonceBytes : 16+knownBrowserNonceBytes]))}
	copy(browser.nonce[:], payload[8:8+knownBrowserNonceBytes])
	copy(browser.account[:], payload[16+knownBrowserNonceBytes:])
	return browser, true
}

func (b knownBrowser) belongsTo(user accounts.User) bool {
	return b.generation == user.SecurityGeneration && hmac.Equal(b.account[:], knownBrowserAccountTag(b.key, user.ID))
}

type accountFinder func(ctx context.Context, signInName string) (accounts.User, string, error)

func (a *api) knownBrowserForAccount(request *http.Request, signInName string, now time.Time, find accountFinder) (knownBrowser, *accountLookup, bool) {
	browser, ok := a.knownBrowserFor(request, signInName, now)
	if !ok {
		return knownBrowser{}, nil, false
	}
	user, passwordHash, err := find(request.Context(), signInName)
	lookup := &accountLookup{user: user, passwordHash: passwordHash, err: err}
	return browser, lookup, err == nil && browser.belongsTo(user)
}

func (b knownBrowser) budgetIdentity() string {
	return base64.RawURLEncoding.EncodeToString(b.nonce[:])
}

func (a *api) rememberBrowser(response http.ResponseWriter, user accounts.User, now time.Time) {
	key, ok := a.knownBrowserKey()
	if !ok {
		return
	}
	nonce := make([]byte, knownBrowserNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	raw := make([]byte, 0, knownBrowserPayloadBytes+sha256.Size)
	raw = binary.BigEndian.AppendUint64(raw, uint64(now.Unix()))
	raw = append(raw, nonce...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(user.SecurityGeneration))
	raw = append(raw, knownBrowserAccountTag(key, user.ID)...)
	raw = append(raw, knownBrowserMAC(key, user.SignInName(), raw)...)
	http.SetCookie(response, &http.Cookie{
		Name:     a.knownBrowserCookieName(),
		Value:    base64.RawURLEncoding.EncodeToString(raw),
		Path:     "/",
		Domain:   a.config.SessionDomain,
		MaxAge:   int(knownBrowserLifetime.Seconds()),
		HttpOnly: true,
		Secure:   a.config.SessionSecure,
		SameSite: http.SameSiteLaxMode,
	})
}
