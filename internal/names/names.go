package names

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const MinKeyLength = 32

var (
	ErrInvalid     = errors.New("name is invalid")
	ErrTaken       = errors.New("name is taken")
	ErrUnavailable = errors.New("name claims are unavailable")
)

var reserved = map[string]struct{}{}

func init() {
	for _, name := range []string{
		"abuse", "account", "accounts", "admin", "administrator", "billing", "contact", "dmarc", "dpo",
		"help", "hostmaster", "imap", "info", "legal", "mail", "mailer-daemon", "moderator", "mta-sts",
		"news", "no-reply", "nobody", "noreply", "notifications", "official", "postmaster", "press",
		"privacy", "root", "security", "sesame", "smtp", "social", "ssl", "staff", "status", "support",
		"sysadmin", "system", "team", "usesesame", "verify", "webmaster", "www",
	} {
		reserved[name] = struct{}{}
	}
}

func Normalize(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if len(name) < 2 || len(name) > 64 {
		return "", ErrInvalid
	}
	if _, ok := reserved[name]; ok {
		return "", ErrInvalid
	}
	if !alphaNum(name[0]) || !alphaNum(name[len(name)-1]) {
		return "", ErrInvalid
	}
	previousDot := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case alphaNum(c) || c == '_' || c == '-':
			previousDot = false
		case c == '.' && !previousDot:
			previousDot = true
		default:
			return "", ErrInvalid
		}
	}
	return name, nil
}

func day(now time.Time) time.Time {
	return now.UTC().Truncate(24 * time.Hour)
}

func alphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

type Claims struct {
	key []byte
	db  *sql.DB
}

func (c *Claims) Ready() bool {
	return c != nil && len(c.key) >= MinKeyLength
}

func (c *Claims) hash(name string) []byte {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte("sesame-name-v1\x00"))
	mac.Write([]byte(name))
	return mac.Sum(nil)
}

func (c *Claims) keyCheck() string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte("sesame-name-key-check-v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *Claims) Claim(ctx context.Context, tx *sql.Tx, raw string, now time.Time) error {
	if !c.Ready() {
		return ErrUnavailable
	}
	name, err := Normalize(raw)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_name_claims (name_hash, claimed_at) VALUES ($1, $2)
		ON CONFLICT (name_hash) DO NOTHING`, c.hash(name), day(now))
	if err != nil {
		return fmt.Errorf("claim name: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("claim name: %w", err)
	}
	if inserted == 0 {
		return ErrTaken
	}
	return nil
}

func (c *Claims) Taken(ctx context.Context, raw string) (bool, error) {
	if !c.Ready() || c.db == nil {
		return false, ErrUnavailable
	}
	name, err := Normalize(raw)
	if err != nil {
		return false, err
	}
	var taken bool
	if err := c.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_name_claims WHERE name_hash = $1)`, c.hash(name)).Scan(&taken); err != nil {
		return false, fmt.Errorf("check name: %w", err)
	}
	return taken, nil
}

func Open(ctx context.Context, db *sql.DB, key string) (*Claims, error) {
	if len(key) < MinKeyLength {
		if key != "" {
			slog.Warn("Sesame name claims stay closed because SESAME_NAME_PEPPER is too short", "minimumLength", MinKeyLength)
		}
		return &Claims{}, nil
	}
	claims := &Claims{key: []byte(key), db: db}
	check := claims.keyCheck()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_name_key_check (id, digest) VALUES (TRUE, $1)
		ON CONFLICT (id) DO NOTHING`, check); err != nil {
		return nil, fmt.Errorf("bind name key check: %w", err)
	}
	var bound string
	if err := db.QueryRowContext(ctx, `SELECT digest FROM sesame_name_key_check WHERE id`).Scan(&bound); err != nil {
		return nil, fmt.Errorf("read name key check: %w", err)
	}
	if !hmac.Equal([]byte(bound), []byte(check)) {
		slog.Error("Sesame name claims stay closed because SESAME_NAME_PEPPER differs from the value this database first used", "fix", "restore the SESAME_NAME_PEPPER this database first used")
		return &Claims{}, nil
	}
	return claims, nil
}

func (c *Claims) Backfill(ctx context.Context, db *sql.DB, systemDomains []string, now time.Time) (int, error) {
	if !c.Ready() {
		return 0, ErrUnavailable
	}
	domains := make([]string, 0, len(systemDomains))
	for _, domain := range systemDomains {
		if trimmed := strings.ToLower(strings.TrimSpace(domain)); trimmed != "" {
			domains = append(domains, trimmed)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin name backfill: %w", err)
	}
	defer tx.Rollback()
	var done sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT backfilled_at FROM sesame_name_key_check WHERE id FOR UPDATE`).Scan(&done); err != nil {
		return 0, fmt.Errorf("read name backfill state: %w", err)
	}
	if done.Valid {
		return 0, nil
	}
	hashes, err := c.existingNameHashes(ctx, tx, domains)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, hash := range hashes {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_name_claims (name_hash, claimed_at) VALUES ($1, $2)
			ON CONFLICT (name_hash) DO NOTHING`, hash, day(now))
		if err != nil {
			return 0, fmt.Errorf("backfill name: %w", err)
		}
		if inserted, _ := result.RowsAffected(); inserted > 0 {
			added++
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_name_key_check SET backfilled_at = $1 WHERE id`, now.UTC()); err != nil {
		return 0, fmt.Errorf("record name backfill: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit name backfill: %w", err)
	}
	return added, nil
}

func (c *Claims) existingNameHashes(ctx context.Context, tx *sql.Tx, domains []string) ([][]byte, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT alias.local_part FROM sesame_mail_aliases AS alias
		WHERE lower(alias.domain) = ANY($1) OR NOT EXISTS (
			SELECT 1 FROM sesame_mail_custom_domains AS custom
			WHERE custom.mailbox_id = alias.mailbox_id AND lower(custom.domain) = lower(alias.domain))
		UNION
		SELECT DISTINCT split_part(primary_address, '@', 1) FROM sesame_mail_mailboxes`, domains)
	if err != nil {
		return nil, fmt.Errorf("list names to backfill: %w", err)
	}
	defer rows.Close()
	var hashes [][]byte
	for rows.Next() {
		var local string
		if err := rows.Scan(&local); err != nil {
			return nil, fmt.Errorf("read name to backfill: %w", err)
		}
		hashes = append(hashes, c.hash(strings.ToLower(strings.TrimSpace(local))))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list names to backfill: %w", err)
	}
	return hashes, nil
}
