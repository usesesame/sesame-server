package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"usesesame.app/backend/internal/oidcprovider"
)

func TestOIDCProviderFromEnvironment(t *testing.T) {
	empty := func(string) string { return "" }
	provider, err := oidcProviderFromEnvironment(empty, nil, "https://account.example.invalid", nil)
	if err != nil || provider != nil {
		t.Fatalf("unset env = (%v, %v), want (nil, nil)", provider, err)
	}

	partial := map[string]string{"SESAME_OIDC_ISSUER": "https://account.example.invalid"}
	if _, err := oidcProviderFromEnvironment(func(k string) string { return partial[k] }, nil, "https://account.example.invalid", nil); err == nil {
		t.Fatal("partial OIDC env unexpectedly succeeded")
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	cryptoBytes := make([]byte, 32)
	if _, err := rand.Read(cryptoBytes); err != nil {
		t.Fatalf("crypto: %v", err)
	}
	secretHex := hex.EncodeToString(oidcprovider.HashSecret("fictional-env-secret-12345"))
	valid := map[string]string{
		"SESAME_OIDC_ISSUER":         "https://account.example.invalid",
		"SESAME_OIDC_SIGNING_KEY":    base64.RawURLEncoding.EncodeToString(priv.Seed()),
		"SESAME_OIDC_SIGNING_KEY_ID": "fictional-env-kid-1",
		"SESAME_OIDC_SUBJECT_PEPPER": strings.Repeat("p", 40),
		"SESAME_OIDC_CRYPTO_KEY":     base64.RawURLEncoding.EncodeToString(cryptoBytes),
		"SESAME_OIDC_CLIENTS_JSON":   `[{"id":"sesame-mail","redirectUris":["https://mail.example.invalid/callback"],"secretSha256Hex":"` + secretHex + `"}]`,
	}
	if _, err := oidcProviderFromEnvironment(func(k string) string { return valid[k] }, nil, "https://account.example.invalid", nil); err == nil {
		t.Fatal("valid env with nil db should fail")
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open dummy db handle: %v", err)
	}
	defer db.Close()

	configured, err := oidcProviderFromEnvironment(func(k string) string { return valid[k] }, db, "https://account.example.invalid", nil)
	if err != nil || configured == nil {
		t.Fatalf("valid env with db = (%v, %v), want non-nil provider", configured, err)
	}
	if configured.Issuer() != "https://account.example.invalid" {
		t.Fatalf("issuer = %q", configured.Issuer())
	}

	ipv6 := map[string]string{}
	for k, v := range valid {
		ipv6[k] = v
	}
	ipv6["SESAME_OIDC_ISSUER"] = "http://[::1]:8787"
	ipv6Provider, err := oidcProviderFromEnvironment(func(k string) string { return ipv6[k] }, db, "http://[::1]:8787", nil)
	if err != nil || ipv6Provider == nil {
		t.Fatalf("IPv6 loopback env = (%v, %v), want non-nil provider", ipv6Provider, err)
	}
}
