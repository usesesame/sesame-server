package main

import (
	"database/sql"
	"strings"
	"testing"

	"usesesame.app/backend/internal/names"
)

func TestMailDirFromEnvironmentValidation(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	svc, secret, origin, err := mailDirFromEnvironment(emptyEnv, nil, nil)
	if err != nil || svc != nil || secret != "" || origin != "" {
		t.Fatalf("disabled maildir got svc=%v secret=%q origin=%q err=%v", svc, secret, origin, err)
	}

	shortSecretEnv := func(k string) string {
		switch k {
		case "SESAME_MAIL_PRIMARY_DOMAIN":
			return "mail.example.test"
		case "SESAME_MAIL_INTERNAL_SECRET":
			return "too-short"
		default:
			return ""
		}
	}
	if _, _, _, err := mailDirFromEnvironment(shortSecretEnv, &sql.DB{}, &names.Claims{}); err == nil {
		t.Fatal("expected error for short internal secret")
	}

	httpOriginEnv := func(k string) string {
		switch k {
		case "SESAME_MAIL_PRIMARY_DOMAIN":
			return "mail.example.test"
		case "SESAME_MAIL_INTERNAL_SECRET":
			return "fictional-secret-at-least-thirty-two-bytes-long"
		case "SESAME_OIDC_SUBJECT_PEPPER":
			return "fictional-pepper-at-least-sixteen-bytes"
		case "SESAME_NAME_PEPPER":
			return "fictional-name-pepper-at-least-thirty-two-bytes"
		case "SESAME_MAIL_ORIGIN":
			return "http://mail.example.invalid"
		default:
			return ""
		}
	}
	if _, _, _, err := mailDirFromEnvironment(httpOriginEnv, &sql.DB{}, &names.Claims{}); err == nil {
		t.Fatal("expected error for non-loopback HTTP mail origin")
	}

	for _, namePepper := range []string{"", "fictional-short-name-pepper"} {
		noNamePepperEnv := func(k string) string {
			switch k {
			case "SESAME_MAIL_PRIMARY_DOMAIN":
				return "mail.example.test"
			case "SESAME_MAIL_INTERNAL_SECRET":
				return "fictional-secret-at-least-thirty-two-bytes-long"
			case "SESAME_OIDC_SUBJECT_PEPPER":
				return "fictional-pepper-at-least-sixteen-bytes"
			case "SESAME_NAME_PEPPER":
				return namePepper
			default:
				return ""
			}
		}
		_, _, _, err := mailDirFromEnvironment(noNamePepperEnv, &sql.DB{}, &names.Claims{})
		if err == nil || !strings.Contains(err.Error(), "SESAME_NAME_PEPPER") {
			t.Fatalf("name pepper %q: want a SESAME_NAME_PEPPER error, got %v", namePepper, err)
		}
	}
}
