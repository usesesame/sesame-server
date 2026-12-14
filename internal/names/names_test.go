package names

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestNormalizeFoldsCaseAndSpaces(t *testing.T) {
	for _, raw := range []string{"Rasa", " rasa ", "RASA"} {
		got, err := Normalize(raw)
		if err != nil || got != "rasa" {
			t.Fatalf("Normalize(%q) = %q, %v; want rasa", raw, got, err)
		}
	}
}

func TestNormalizeRefusesReservedAndMalformedNames(t *testing.T) {
	for _, raw := range []string{"postmaster", "Abuse", "admin", "privacy", "sesame", "r", "", "-rasa", "rasa.", "ra..sa", "ra sa", "rasa@mail", "räsa", string(make([]byte, 65))} {
		if got, err := Normalize(raw); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Normalize(%q) = %q, %v; want ErrInvalid", raw, got, err)
		}
	}
	for _, raw := range []string{"ra", "rasa.k", "rasa_k", "rasa-k", "r2d2"} {
		if _, err := Normalize(raw); err != nil {
			t.Fatalf("Normalize(%q) refused a valid name: %v", raw, err)
		}
	}
}

func TestHashDependsOnTheKey(t *testing.T) {
	first := &Claims{key: []byte("fictional-first-name-pepper-0000000001")}
	second := &Claims{key: []byte("fictional-second-name-pepper-000000002")}
	if bytes.Equal(first.hash("rasa"), second.hash("rasa")) {
		t.Fatal("two peppers gave the same hash")
	}
	if len(first.hash("rasa")) != 32 || bytes.Contains(first.hash("rasa"), []byte("rasa")) {
		t.Fatal("hash is not a 32 byte digest")
	}
	if bytes.Equal(first.hash("rasa"), first.hash("rasb")) {
		t.Fatal("two names gave the same hash")
	}
}

func TestShortOrMissingKeyIsNotReady(t *testing.T) {
	var none *Claims
	for _, claims := range []*Claims{none, {}, {key: []byte("short")}} {
		if claims.Ready() {
			t.Fatalf("claims %v reported ready", claims)
		}
		if err := claims.Claim(t.Context(), nil, "rasa", time.Time{}); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("closed claims answered %v", err)
		}
	}
}
