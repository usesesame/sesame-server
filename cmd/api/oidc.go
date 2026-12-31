package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/oidcprovider"
)

type envOIDCClient struct {
	ID                     string   `json:"id"`
	RedirectURIs           []string `json:"redirectUris"`
	PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris,omitempty"`
	SecretSHA256Hex        string   `json:"secretSha256Hex,omitempty"`
	AllowedScopes          []string `json:"allowedScopes,omitempty"`
}

func oidcProviderFromEnvironment(getenv func(string) string, db *sql.DB, webOrigin string, storedText *authkit.TextSealer) (*oidcprovider.Provider, error) {
	issuer := strings.TrimSpace(getenv("SESAME_OIDC_ISSUER"))
	signingKeyRaw := strings.TrimSpace(getenv("SESAME_OIDC_SIGNING_KEY"))
	signingKeyID := strings.TrimSpace(getenv("SESAME_OIDC_SIGNING_KEY_ID"))
	subjectPepper := strings.TrimSpace(getenv("SESAME_OIDC_SUBJECT_PEPPER"))
	cryptoKeyRaw := strings.TrimSpace(getenv("SESAME_OIDC_CRYPTO_KEY"))
	clientsRaw := strings.TrimSpace(getenv("SESAME_OIDC_CLIENTS_JSON"))
	if issuer == "" && signingKeyRaw == "" && signingKeyID == "" && subjectPepper == "" && cryptoKeyRaw == "" && clientsRaw == "" {
		return nil, nil
	}
	if issuer == "" || signingKeyRaw == "" || signingKeyID == "" || subjectPepper == "" || cryptoKeyRaw == "" || clientsRaw == "" {
		return nil, errors.New("SESAME_OIDC_ISSUER, SESAME_OIDC_SIGNING_KEY, SESAME_OIDC_SIGNING_KEY_ID, SESAME_OIDC_SUBJECT_PEPPER, SESAME_OIDC_CRYPTO_KEY and SESAME_OIDC_CLIENTS_JSON must be configured together")
	}
	if db == nil {
		return nil, errors.New("database connection is required for OIDC provider")
	}
	signingKey, err := parseOIDCSigningKey(signingKeyRaw)
	if err != nil {
		return nil, err
	}
	cryptoBytes, err := base64.RawURLEncoding.DecodeString(cryptoKeyRaw)
	if err != nil || len(cryptoBytes) != 32 {
		return nil, errors.New("SESAME_OIDC_CRYPTO_KEY must contain a base64url 32-byte key")
	}
	var cryptoKey [32]byte
	copy(cryptoKey[:], cryptoBytes)

	var rawClients []envOIDCClient
	if err := json.Unmarshal([]byte(clientsRaw), &rawClients); err != nil || len(rawClients) == 0 {
		return nil, errors.New("SESAME_OIDC_CLIENTS_JSON must contain a non-empty JSON array of clients")
	}
	clients := make([]oidcprovider.ClientConfig, 0, len(rawClients))
	for _, entry := range rawClients {
		var secretHash []byte
		if entry.SecretSHA256Hex != "" {
			decoded, hexErr := hex.DecodeString(entry.SecretSHA256Hex)
			if hexErr != nil || len(decoded) != sha256.Size {
				return nil, errors.New("OIDC client secretSha256Hex must be 64 hex characters")
			}
			secretHash = decoded
		}
		clients = append(clients, oidcprovider.ClientConfig{
			ID:                     entry.ID,
			RedirectURIs:           entry.RedirectURIs,
			PostLogoutRedirectURIs: entry.PostLogoutRedirectURIs,
			SecretHash:             secretHash,
			AllowedScopes:          entry.AllowedScopes,
		})
	}
	loginBase := strings.TrimRight(webOrigin, "/") + "/oauth/login"
	allowLoopback := isLoopbackHTTPURL(issuer)
	return oidcprovider.New(oidcprovider.Config{
		Issuer:                issuer,
		LoginBaseURL:          loginBase,
		SigningKey:            signingKey,
		SigningKeyID:          signingKeyID,
		SubjectPepper:         []byte(subjectPepper),
		CryptoKey:             cryptoKey,
		AllowInsecureLoopback: allowLoopback,
		Clients:               clients,
		Backend:               oidcprovider.NewPostgresBackend(db).WithTextSealer(storedText),
	})
}

func isLoopbackHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func parseOIDCSigningKey(encoded string) (ed25519.PrivateKey, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("SESAME_OIDC_SIGNING_KEY must be base64url encoded")
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, errors.New("SESAME_OIDC_SIGNING_KEY must contain a 32-byte seed or 64-byte Ed25519 private key")
	}
}
