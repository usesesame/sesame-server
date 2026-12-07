package main

import (
	"database/sql"
	"testing"
)

func TestMailDirFromEnvironmentValidation(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	svc, secret, origin, err := mailDirFromEnvironment(emptyEnv, nil)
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
	if _, _, _, err := mailDirFromEnvironment(shortSecretEnv, &sql.DB{}); err == nil {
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
		case "SESAME_MAIL_ORIGIN":
			return "http://mail.example.invalid"
		default:
			return ""
		}
	}
	if _, _, _, err := mailDirFromEnvironment(httpOriginEnv, &sql.DB{}); err == nil {
		t.Fatal("expected error for non-loopback HTTP mail origin")
	}
}
