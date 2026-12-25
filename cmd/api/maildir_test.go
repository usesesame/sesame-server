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

func TestMailLimitsWithoutDirectory(t *testing.T) {
	for _, name := range []string{
		"SESAME_MAIL_NEW_FREE_LIMITS", "SESAME_MAIL_ESTABLISHED_FREE_LIMITS",
		"SESAME_MAIL_NEW_PLUS_LIMITS", "SESAME_MAIL_ESTABLISHED_PLUS_LIMITS",
	} {
		t.Run(name, func(t *testing.T) {
			values := map[string]string{name: "4,12"}
			get := func(key string) string { return values[key] }
			svc, secret, origin, err := mailDirFromEnvironment(get, nil, nil)
			if err != nil || svc != nil || secret != "" || origin != "" {
				t.Fatal("valid limits alone must leave Mail off")
			}
			for _, invalid := range []string{"12,4", "4", "0,12"} {
				values[name] = invalid
				if _, _, _, err := mailDirFromEnvironment(get, nil, nil); err == nil || !strings.Contains(err.Error(), name) {
					t.Errorf("wanted an error naming %s for %q, got %v", name, invalid, err)
				}
			}
		})
	}
}

func TestMailSendingLimits(t *testing.T) {
	defaults, err := mailSendingLimits(func(string) string { return "" })
	if err != nil || defaults.NewFree.Hour != 15 || defaults.EstablishedFree.Day != 150 || defaults.NewPlus.Hour != 30 || defaults.EstablishedPlus.Day != 500 {
		t.Fatalf("defaults: %+v %v", defaults, err)
	}
	values := map[string]string{
		"SESAME_MAIL_NEW_FREE_LIMITS":         "1,2",
		"SESAME_MAIL_ESTABLISHED_FREE_LIMITS": "3,4",
		"SESAME_MAIL_NEW_PLUS_LIMITS":         "5,6",
		"SESAME_MAIL_ESTABLISHED_PLUS_LIMITS": "7,8",
	}
	get := func(key string) string { return values[key] }
	limits, err := mailSendingLimits(get)
	if err != nil || limits.NewFree.Hour != 1 || limits.NewFree.Day != 2 || limits.EstablishedFree.Hour != 3 || limits.EstablishedFree.Day != 4 || limits.NewPlus.Hour != 5 || limits.NewPlus.Day != 6 || limits.EstablishedPlus.Hour != 7 || limits.EstablishedPlus.Day != 8 {
		t.Fatalf("custom: %+v %v", limits, err)
	}
	for _, value := range []string{"0,1", "1,0", "-1,2", "3,2", "1", "1,", "1,2,3", "  ", "2,2147483648"} {
		values["SESAME_MAIL_NEW_FREE_LIMITS"] = value
		if _, err := mailSendingLimits(get); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
