package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/mailhealth"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/unsubscribe"
)

func startMail(ctx context.Context, getenv func(string) string, db *sql.DB, now time.Time, storedText *authkit.TextSealer, config *httpapi.Config) error {
	service, claims, internalSecret, origin, err := startMailDir(ctx, getenv, db, now)
	if err != nil {
		return err
	}
	healthSecret, err := mailHealthSecret(getenv)
	if err != nil {
		return err
	}
	config.Names = claims
	if service == nil {
		return nil
	}
	service.UseTextSealer(storedText)
	config.MailDir = service
	config.MailInternalSecret = internalSecret
	config.MailOrigin = origin
	config.MailHealth = mailhealth.NewStore(db)
	config.MailHealthSecret = healthSecret
	config.MailTestHealthFile = getenv("SESAME_MAIL_TEST_HEALTH_FILE")
	if getenv("SESAME_MAIL_RETRY") == "mail-test" {
		config.MailRetrySocket = "/run/sesame-mail-retry/engine.sock"
	}
	config.MailUnsubscribe = unsubscribe.NewSender()
	slog.Info("Sesame Mail directory is on", "primaryDomain", service.PrimaryDomain())
	return nil
}

func startMailDir(ctx context.Context, getenv func(string) string, db *sql.DB, now time.Time) (*maildir.Service, *names.Claims, string, string, error) {
	claims := &names.Claims{}
	if db != nil {
		opened, err := names.Open(ctx, db, strings.TrimSpace(getenv("SESAME_NAME_PEPPER")))
		if err != nil {
			return nil, claims, "", "", fmt.Errorf("check SESAME_NAME_PEPPER against the database: %w", err)
		}
		claims = opened
	}
	svc, secret, origin, err := mailDirFromEnvironment(getenv, db, claims)
	if err != nil || db == nil || !claims.Ready() {
		return svc, claims, secret, origin, err
	}
	var systemDomains []string
	if svc != nil {
		systemDomains = svc.SystemDomains()
	}
	added, err := claims.Backfill(ctx, db, systemDomains, now)
	if err != nil {
		return nil, claims, "", "", fmt.Errorf("record existing mail names: %w", err)
	}
	if added > 0 {
		slog.Info("Sesame recorded existing mail names", "count", added)
	}
	return svc, claims, secret, origin, nil
}

func mailDirFromEnvironment(getenv func(string) string, db *sql.DB, claims *names.Claims) (*maildir.Service, string, string, error) {
	limits, err := mailSendingLimits(getenv)
	if err != nil {
		return nil, "", "", err
	}
	primaryDomain := strings.TrimSpace(getenv("SESAME_MAIL_PRIMARY_DOMAIN"))
	internalSecret := strings.TrimSpace(getenv("SESAME_MAIL_INTERNAL_SECRET"))
	mailOriginRaw := strings.TrimSpace(getenv("SESAME_MAIL_ORIGIN"))
	if primaryDomain == "" && internalSecret == "" && mailOriginRaw == "" {
		return nil, "", "", nil
	}
	if len(internalSecret) < 32 {
		return nil, "", "", errors.New("SESAME_MAIL_INTERNAL_SECRET must be at least 32 characters when mail is enabled")
	}
	if db == nil {
		return nil, "", "", errors.New("database connection is required for mail directory")
	}
	subjectPepper := strings.TrimSpace(getenv("SESAME_OIDC_SUBJECT_PEPPER"))
	if subjectPepper == "" {
		subjectPepper = strings.TrimSpace(getenv("SESAME_MAIL_SUBJECT_PEPPER"))
	}
	if len(subjectPepper) < 16 {
		return nil, "", "", errors.New("SESAME_OIDC_SUBJECT_PEPPER or SESAME_MAIL_SUBJECT_PEPPER must be at least 16 bytes when mail is enabled")
	}
	if len(strings.TrimSpace(getenv("SESAME_NAME_PEPPER"))) < names.MinKeyLength {
		return nil, "", "", errors.New("SESAME_NAME_PEPPER must be at least 32 characters when mail is enabled")
	}
	var allowedDomains []string
	if rawAllowed := strings.TrimSpace(getenv("SESAME_MAIL_ALLOWED_DOMAINS")); rawAllowed != "" {
		for _, item := range strings.Split(rawAllowed, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				allowedDomains = append(allowedDomains, trimmed)
			}
		}
	}
	mailOrigin := ""
	if mailOriginRaw != "" {
		parsed, err := parseMailOrigin(mailOriginRaw)
		if err != nil {
			return nil, "", "", err
		}
		mailOrigin = parsed
	}
	svc, err := maildir.New(db, maildir.Config{
		SendingLimits:           limits,
		PrimaryDomain:           primaryDomain,
		AllowedDomains:          allowedDomains,
		OIDCClientID:            strings.TrimSpace(getenv("SESAME_MAIL_OIDC_CLIENT_ID")),
		SubjectPepper:           []byte(subjectPepper),
		Names:                   claims,
		InboundMissingKeyAction: strings.TrimSpace(getenv("SESAME_MAIL_INBOUND_MISSING_KEY_ACTION")),
	})
	if err != nil {
		return nil, "", "", err
	}
	return svc, internalSecret, mailOrigin, nil
}

func mailHealthSecret(getenv func(string) string) (string, error) {
	internalSecret := strings.TrimSpace(getenv("SESAME_MAIL_INTERNAL_SECRET"))
	secret := strings.TrimSpace(getenv("SESAME_MAIL_HEALTH_SECRET"))
	switch {
	case secret == "":
		return "", nil
	case internalSecret == "":
		return "", errors.New("SESAME_MAIL_HEALTH_SECRET needs Mail to be enabled")
	case utf8.RuneCountInString(secret) < 32:
		return "", errors.New("SESAME_MAIL_HEALTH_SECRET must be at least 32 characters")
	case secret == internalSecret:
		return "", errors.New("SESAME_MAIL_HEALTH_SECRET must differ from SESAME_MAIL_INTERNAL_SECRET")
	}
	return secret, nil
}

func parseMailOrigin(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("SESAME_MAIL_ORIGIN must be an absolute origin without credentials, a path, query, or fragment")
	}
	loopbackHTTP := parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1")
	if parsed.Scheme != "https" && !loopbackHTTP {
		return "", errors.New("SESAME_MAIL_ORIGIN must use HTTPS (HTTP is allowed only for loopback development)")
	}
	return strings.TrimSuffix(parsed.String(), "/"), nil
}

func mailSendingLimits(getenv func(string) string) (maildir.SendingLimits, error) {
	limits := maildir.DefaultSendingLimits()
	for name, pair := range map[string]*maildir.RecipientLimits{
		"SESAME_MAIL_NEW_FREE_LIMITS":         &limits.NewFree,
		"SESAME_MAIL_ESTABLISHED_FREE_LIMITS": &limits.EstablishedFree,
		"SESAME_MAIL_NEW_PLUS_LIMITS":         &limits.NewPlus,
		"SESAME_MAIL_ESTABLISHED_PLUS_LIMITS": &limits.EstablishedPlus,
	} {
		raw := getenv(name)
		if raw == "" {
			continue
		}
		h, d, _ := strings.Cut(raw, ",")
		hour, errHour := strconv.ParseUint(h, 10, 31)
		day, errDay := strconv.ParseUint(d, 10, 31)
		if errHour != nil || errDay != nil || hour == 0 || day < hour {
			return limits, fmt.Errorf("%s must contain positive hourly,daily recipient counts in ascending order", name)
		}
		*pair = maildir.RecipientLimits{Hour: int64(hour), Day: int64(day)}
	}
	return limits, nil
}
