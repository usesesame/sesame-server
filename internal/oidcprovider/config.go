package oidcprovider

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zitadel/oidc/v3/pkg/oidc"
)

const (
	ScopeOpenID        = "openid"
	ScopeEmail         = "email"
	ScopeProfile       = "profile"
	ScopeOfflineAccess = "offline_access"
	ScopeProducts      = "sesame:products"

	DefaultAuthRequestTTL     = 10 * time.Minute
	DefaultAccessTokenTTL     = 15 * time.Minute
	DefaultIDTokenTTL         = 15 * time.Minute
	DefaultRefreshTokenTTL    = 30 * 24 * time.Hour
	DefaultAbsoluteRefreshTTL = 90 * 24 * time.Hour

	minPepperBytes    = 32
	maxAuthParamBytes = 512
)

var (
	clientIDPattern      = regexp.MustCompile(`^[a-z0-9_-]{2,64}$`)
	s256ChallengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

	ErrInvalidConfig       = errors.New("invalid oidc provider configuration")
	ErrUnknownClient       = errors.New("unknown oidc client")
	ErrInvalidRedirectURI  = errors.New("redirect uri is not registered for this client")
	ErrPKCERequired        = errors.New("pkce S256 is required")
	ErrAuthRequestNotFound = errors.New("authorization request is invalid or expired")
	ErrSignInRequired      = errors.New("authorization request needs a new sign-in")
	ErrAuthRequestOwner    = errors.New("authorization request does not belong to this account")
	ErrAccountIneligible   = errors.New("account cannot complete sign-in")
	ErrCodeReplayed        = errors.New("authorization code was already used")
	ErrTokenReused         = errors.New("refresh token was already rotated")
	ErrInvalidToken        = errors.New("token is invalid or revoked")
)

type ClientConfig struct {
	ID                     string
	RedirectURIs           []string
	PostLogoutRedirectURIs []string
	SecretHash             []byte
	AllowedScopes          []string
	AccessTokenTTL         time.Duration
	IDTokenTTL             time.Duration
	RefreshTokenTTL        time.Duration
	AbsoluteRefreshTTL     time.Duration
}

type Config struct {
	Issuer                   string
	LoginBaseURL             string
	DefaultLogoutRedirectURL string
	SigningKey               ed25519.PrivateKey
	SigningKeyID             string
	SubjectPepper            []byte
	CryptoKey                [32]byte
	AllowInsecureLoopback    bool
	Clients                  []ClientConfig
	Backend                  Backend
	AuthRequestTTL           time.Duration
	Now                      func() time.Time
}

func (c *Config) validateAndNormalize() error {
	if c == nil || c.Backend == nil {
		return ErrInvalidConfig
	}
	issuer, err := validateAbsoluteURL(c.Issuer, c.AllowInsecureLoopback, false)
	if err != nil {
		return ErrInvalidConfig
	}
	c.Issuer = strings.TrimRight(issuer, "/")
	if strings.TrimSpace(c.LoginBaseURL) == "" {
		c.LoginBaseURL = c.Issuer + "/oauth/login"
	}
	loginBase, err := validateAbsoluteURL(c.LoginBaseURL, c.AllowInsecureLoopback, false)
	if err != nil {
		return ErrInvalidConfig
	}
	c.LoginBaseURL = strings.TrimRight(loginBase, "/")
	if strings.TrimSpace(c.DefaultLogoutRedirectURL) == "" {
		parsedLogin, parseErr := url.Parse(c.LoginBaseURL)
		if parseErr != nil {
			return ErrInvalidConfig
		}
		c.DefaultLogoutRedirectURL = parsedLogin.Scheme + "://" + parsedLogin.Host + "/login"
	}
	logoutRedirect, err := validateAbsoluteURL(c.DefaultLogoutRedirectURL, c.AllowInsecureLoopback, true)
	if err != nil {
		return ErrInvalidConfig
	}
	c.DefaultLogoutRedirectURL = logoutRedirect
	if len(c.SigningKey) != ed25519.PrivateKeySize || strings.TrimSpace(c.SigningKeyID) == "" {
		return ErrInvalidConfig
	}
	if len(c.SubjectPepper) < minPepperBytes {
		return ErrInvalidConfig
	}
	var zeroKey [32]byte
	if c.CryptoKey == zeroKey {
		return ErrInvalidConfig
	}
	if c.AuthRequestTTL <= 0 {
		c.AuthRequestTTL = DefaultAuthRequestTTL
	}
	if c.Now == nil {
		c.Now = func() time.Time { return time.Now().UTC() }
	}
	seen := make(map[string]bool, len(c.Clients))
	for i := range c.Clients {
		if err := normalizeClientConfig(&c.Clients[i], c.AllowInsecureLoopback); err != nil {
			return err
		}
		if seen[c.Clients[i].ID] {
			return ErrInvalidConfig
		}
		seen[c.Clients[i].ID] = true
	}
	return nil
}

func normalizeClientConfig(client *ClientConfig, allowInsecureLoopback bool) error {
	if !clientIDPattern.MatchString(client.ID) || len(client.RedirectURIs) == 0 {
		return ErrInvalidConfig
	}
	if len(client.SecretHash) != 0 && len(client.SecretHash) != sha256.Size {
		return ErrInvalidConfig
	}
	redirects := make([]string, 0, len(client.RedirectURIs))
	for _, raw := range client.RedirectURIs {
		validated, err := validateAbsoluteURL(raw, allowInsecureLoopback, true)
		if err != nil {
			return ErrInvalidConfig
		}
		if !slices.Contains(redirects, validated) {
			redirects = append(redirects, validated)
		}
	}
	client.RedirectURIs = redirects

	postLogouts := make([]string, 0, len(client.PostLogoutRedirectURIs))
	for _, raw := range client.PostLogoutRedirectURIs {
		validated, err := validateAbsoluteURL(raw, allowInsecureLoopback, true)
		if err != nil {
			return ErrInvalidConfig
		}
		if !slices.Contains(postLogouts, validated) {
			postLogouts = append(postLogouts, validated)
		}
	}
	client.PostLogoutRedirectURIs = postLogouts

	if len(client.AllowedScopes) == 0 {
		client.AllowedScopes = []string{ScopeOpenID, ScopeEmail, ScopeProfile, ScopeOfflineAccess, ScopeProducts}
	} else {
		scopes := make([]string, 0, len(client.AllowedScopes)+1)
		for _, scope := range client.AllowedScopes {
			if !isKnownScope(scope) {
				return ErrInvalidConfig
			}
			if !slices.Contains(scopes, scope) {
				scopes = append(scopes, scope)
			}
		}
		if !slices.Contains(scopes, ScopeOpenID) {
			scopes = append(scopes, ScopeOpenID)
		}
		client.AllowedScopes = scopes
	}
	if client.AccessTokenTTL <= 0 {
		client.AccessTokenTTL = DefaultAccessTokenTTL
	}
	if client.IDTokenTTL <= 0 {
		client.IDTokenTTL = DefaultIDTokenTTL
	}
	if client.RefreshTokenTTL <= 0 {
		client.RefreshTokenTTL = DefaultRefreshTokenTTL
	}
	if client.AbsoluteRefreshTTL <= 0 {
		client.AbsoluteRefreshTTL = DefaultAbsoluteRefreshTTL
	}
	if client.AbsoluteRefreshTTL < client.RefreshTokenTTL {
		client.AbsoluteRefreshTTL = client.RefreshTokenTTL
	}
	return nil
}

func isKnownScope(scope string) bool {
	switch scope {
	case ScopeOpenID, ScopeEmail, ScopeProfile, ScopeOfflineAccess, ScopeProducts:
		return true
	}
	return false
}

func validateAbsoluteURL(raw string, allowInsecureLoopback bool, allowQuery bool) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", ErrInvalidConfig
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", ErrInvalidConfig
	}
	if !allowQuery && parsed.RawQuery != "" {
		return "", ErrInvalidConfig
	}
	switch parsed.Scheme {
	case "https":
		return raw, nil
	case "http":
		host := parsed.Hostname()
		if allowInsecureLoopback && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
			return raw, nil
		}
	}
	return "", ErrInvalidConfig
}

func PairwiseSubject(pepper []byte, clientID, accountID string) string {
	mac := hmac.New(sha256.New, pepper)
	_, _ = mac.Write([]byte("sesame-oidc-sub-v1\x00"))
	_, _ = mac.Write([]byte(clientID))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(accountID))
	return "sub_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func HashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func normalizeScopes(requested []string, allowed []string) []string {
	out := make([]string, 0, len(requested))
	for _, scope := range requested {
		if slices.Contains(allowed, scope) && !slices.Contains(out, scope) {
			out = append(out, scope)
		}
	}
	return out
}

func scopesToString(scopes []string) string {
	return strings.Join(scopes, " ")
}

func stringToScopes(value string) []string {
	return strings.Fields(value)
}

func hasScope(scopes []string, wanted string) bool {
	return slices.Contains(scopes, wanted)
}

func authMethodForClient(client ClientConfig) oidc.AuthMethod {
	if len(client.SecretHash) == sha256.Size {
		return oidc.AuthMethodBasic
	}
	return oidc.AuthMethodNone
}
