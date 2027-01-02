package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/notifications"
)

const (
	noticeSubjectLimit = 150
	noticeBodyLimit    = 10000
	notifyAllUsage     = `adminctl notify-all "<subject>" [--send] < notice.txt`
)

func runNotifyAll(args []string, input io.Reader, output io.Writer) error {
	if len(args) == 0 || len(args) > 2 || (len(args) == 2 && args[1] != "--send") {
		return errors.New("usage: " + notifyAllUsage)
	}
	address := strings.TrimSpace(os.Getenv("SESAME_SMTP_ADDR"))
	if address == "" {
		return errors.New("SESAME_SMTP_ADDR is not set, so this server sends no email")
	}
	if _, err := notifications.NewSMTP(address, "", "", strings.TrimSpace(os.Getenv("SESAME_SMTP_FROM"))); err != nil {
		return fmt.Errorf("check SESAME_SMTP_ADDR and SESAME_SMTP_FROM: %w", err)
	}
	subject, body, err := readNotice(args[0], input)
	if err != nil {
		return err
	}
	key, err := adminstore.ParseEncryptionKey(strings.TrimSpace(os.Getenv("SESAME_ADMIN_ENCRYPTION_KEY")))
	if err != nil {
		return err
	}
	sealer, err := notifications.NewActionURLSealer(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	accountStore, err := accounts.OpenWithoutMigrate(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer accountStore.Close()
	store, err := adminstore.Open(ctx, databaseURL, key)
	if err != nil {
		return err
	}
	defer store.Close()
	followAddressSetting(store)
	outbox := notifications.NewPostgresOutbox(accountStore.DB(), sealer).WithTextSealer(store.TextSealer())
	return notifyAll(ctx, store, outbox, subject, body, len(args) == 2, output)
}

func readNotice(subject string, input io.Reader) (string, string, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" || strings.HasPrefix(subject, "-") || strings.ContainsAny(subject, "\r\n") || !utf8.ValidString(subject) || utf8.RuneCountInString(subject) > noticeSubjectLimit {
		return "", "", fmt.Errorf("the subject must be one line of at most %d characters", noticeSubjectLimit)
	}
	raw, err := io.ReadAll(io.LimitReader(input, 4*noticeBodyLimit+1))
	if err != nil {
		return "", "", err
	}
	body := strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(raw)))
	if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > noticeBodyLimit {
		return "", "", fmt.Errorf("the text on standard input must have between 1 and %d characters", noticeBodyLimit)
	}
	return subject, body, nil
}

func notifyAll(ctx context.Context, store *adminstore.Store, outbox *notifications.PostgresOutbox, subject, body string, send bool, output io.Writer) error {
	expiresAt := time.Now().UTC().Add(7 * 24 * time.Hour)
	emailed := map[string]bool{}
	count, err := store.NotifyAll(ctx, subject, send, func(tx *sql.Tx, accountID string, ready bool) error {
		return outbox.EnqueueServiceChangeTx(ctx, tx, accountID, ready, subject, body, expiresAt, emailed)
	})
	if errors.Is(err, adminstore.ErrNoticeAlreadySent) {
		return fmt.Errorf("%w, so nothing was saved or queued", err)
	}
	if err != nil {
		return err
	}
	if send {
		fmt.Fprintf(output, "Saved for %d accounts and queued %d emails.\n", count, len(emailed))
		return nil
	}
	fmt.Fprintf(output, "%s\n\n%s\n\nNothing was sent. %d accounts would get this, whatever their email choices are.\nUse it only for a change people have to know about, never for advertising.\nRun it again with --send to send it.\n", subject, body, count)
	return nil
}
