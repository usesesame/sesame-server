package notifications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/httpapi"
)

// Durable account-action email queue; the only component that mutates sesame_email_outbox.
type Outbox interface {
	Ping(ctx context.Context) error
	Enqueue(ctx context.Context, message httpapi.AccountEmail) (string, error)
	// Atomically leases due messages so concurrent workers cannot deliver the same row.
	Poll(ctx context.Context, limit int) ([]OutboxItem, error)
	RecoveryPending(ctx context.Context, item OutboxItem, action string) (RecoveryState, error)
	MarkDelivered(ctx context.Context, item OutboxItem) error
	MarkFailed(ctx context.Context, item OutboxItem, attemptErr error) error
	PurgeDeliveredOlderThan(ctx context.Context, age time.Duration) (int64, error)
	PurgeFailedOlderThan(ctx context.Context, age time.Duration) (int64, error)
}

// Queues a message inside a caller-owned transaction, so the row commits or rolls back with it.
type TransactionalOutbox interface {
	EnqueueTx(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) (string, error)
}

type OutboxItem struct {
	ID              string
	Kind            string
	To              string
	SealedActionURL string
	Subject         string
	Body            string
	ExpiresAt       time.Time
	Attempts        int
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LeaseUntil      time.Time
}

type PostgresOutbox struct {
	db               *sql.DB
	sealer           *ActionURLSealer
	text             *authkit.TextSealer
	maxRetryInterval time.Duration
	leaseDuration    time.Duration
	maxAttempts      int
}

func NewPostgresOutbox(db *sql.DB, sealer *ActionURLSealer) *PostgresOutbox {
	if db == nil {
		panic("outbox requires a non-nil *sql.DB")
	}
	if sealer == nil {
		panic("outbox requires a non-nil action URL sealer")
	}
	return &PostgresOutbox{
		db:               db,
		sealer:           sealer,
		maxRetryInterval: 24 * time.Hour,
		leaseDuration:    5 * time.Minute,
		maxAttempts:      8,
	}
}

func (o *PostgresOutbox) WithTextSealer(sealer *authkit.TextSealer) *PostgresOutbox {
	o.text = sealer
	return o
}

func (o *PostgresOutbox) Ping(ctx context.Context) error {
	var available bool
	if err := o.db.QueryRowContext(ctx, `SELECT to_regclass('sesame_email_outbox') IS NOT NULL`).Scan(&available); err != nil {
		return fmt.Errorf("email outbox table is not available: %w", err)
	}
	if !available {
		return errors.New("email outbox table is not available")
	}
	return nil
}

func (o *PostgresOutbox) OperationalSummary(ctx context.Context) (httpapi.OperationalEmailOutbox, error) {
	var pending, failed int
	err := o.db.QueryRowContext(ctx, `SELECT LEAST(COUNT(*) FILTER (WHERE status IN ('pending', 'processing')), 100), LEAST(COUNT(*) FILTER (WHERE status = 'failed'), 100) FROM sesame_email_outbox`).Scan(&pending, &failed)
	if err != nil {
		return httpapi.OperationalEmailOutbox{}, err
	}
	status := httpapi.OperationalReady
	if failed > 0 {
		status = httpapi.OperationalDegraded
	}
	return httpapi.OperationalEmailOutbox{Status: status, Pending: pending, Failed: failed}, nil
}

func (o *PostgresOutbox) Enqueue(ctx context.Context, message httpapi.AccountEmail) (string, error) {
	if message.Kind == "contact-code" {
		return "", errors.New("contact confirmation needs a transaction")
	}
	return enqueueOutboxMessage(ctx, o.db, o.sealer, o.text, message)
}

func (o *PostgresOutbox) EnqueueTx(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) (string, error) {
	if message.Kind == "contact-code" {
		return o.enqueueContact(ctx, tx, message)
	}
	return enqueueOutboxMessage(ctx, tx, o.sealer, o.text, message)
}

type outboxInserter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func enqueueOutboxMessage(ctx context.Context, db outboxInserter, sealer *ActionURLSealer, text *authkit.TextSealer, message httpapi.AccountEmail) (string, error) {
	sealedActionURL, err := sealer.Seal(message.Kind, message.To, message.ActionURL)
	if err != nil {
		return "", fmt.Errorf("seal email outbox action URL: %w", err)
	}
	if message.Discard {
		return "", accounts.CommitLikeAWrite(ctx, db)
	}
	var id string
	err = db.QueryRowContext(ctx, `
		INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, subject, body, support_message_id, status, next_attempt_at)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), 'pending', now())
		RETURNING id`,
		message.Kind, text.StoredAddress(message.To), sealedActionURL, message.ExpiresAt.UTC(), message.Subject, message.Body, message.SupportMessageID,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("enqueue email outbox message: %w", err)
	}
	return id, nil
}

func (o *PostgresOutbox) Poll(ctx context.Context, limit int) ([]OutboxItem, error) {
	if limit <= 0 {
		limit = 25
	}
	if _, err := o.db.ExecContext(ctx, `
		UPDATE sesame_email_outbox
		SET status = 'failed', error_message = 'message_expired', lease_until = NULL, updated_at = now()
		WHERE status IN ('pending', 'processing') AND expires_at <= now()`); err != nil {
		return nil, fmt.Errorf("expire email outbox messages: %w", err)
	}
	if _, err := o.db.ExecContext(ctx, `
		UPDATE sesame_email_outbox
		SET status = 'failed', error_message = 'action_url_not_sealed', lease_until = NULL, action_url = '', updated_at = now()
		WHERE status IN ('pending', 'processing') AND action_url <> '' AND action_url NOT LIKE $1`, actionURLSealedPrefix+"%"); err != nil {
		return nil, fmt.Errorf("clear unsealed email outbox action URLs: %w", err)
	}
	rows, err := o.db.QueryContext(ctx, `
		WITH candidates AS (
			SELECT id
			FROM sesame_email_outbox
			WHERE expires_at > now()
			  AND (
				(status = 'pending' AND next_attempt_at <= now())
				OR (status = 'processing' AND lease_until <= now())
			  )
			ORDER BY CASE WHEN kind IN ('verify-email', 'recover-password', 'change-email', 'contact-code') THEN 0 WHEN kind = 'service-change' THEN 2 ELSE 1 END,
			         next_attempt_at ASC, created_at ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		),
		claimed AS (
			UPDATE sesame_email_outbox AS message
			SET status = 'processing',
			    lease_until = now() + make_interval(secs => $2),
			    updated_at = now()
			FROM candidates
			WHERE message.id = candidates.id
			RETURNING message.id, message.kind, message.to_email, message.action_url, message.subject, message.body,
			          message.expires_at, message.attempts, message.created_at, message.updated_at, message.next_attempt_at, message.lease_until
		)
		SELECT id, kind, to_email, action_url, subject, body, expires_at, attempts, created_at, updated_at, lease_until
		FROM claimed
		ORDER BY CASE WHEN kind IN ('verify-email', 'recover-password', 'change-email', 'contact-code') THEN 0 WHEN kind = 'service-change' THEN 2 ELSE 1 END,
		         next_attempt_at ASC, created_at ASC`,
		limit, o.leaseDuration.Seconds())
	if err != nil {
		return nil, fmt.Errorf("poll email outbox: %w", err)
	}
	defer rows.Close()

	var items []OutboxItem
	for rows.Next() {
		var item OutboxItem
		if err := rows.Scan(&item.ID, &item.Kind, o.text.ReadAddress(&item.To), &item.SealedActionURL, &item.Subject, &item.Body, &item.ExpiresAt, &item.Attempts, &item.CreatedAt, &item.UpdatedAt, &item.LeaseUntil); err != nil {
			return nil, fmt.Errorf("scan email outbox row: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate email outbox rows: %w", err)
	}
	return items, nil
}

func (o *PostgresOutbox) MarkDelivered(ctx context.Context, item OutboxItem) error {
	res, err := o.db.ExecContext(ctx, `
		UPDATE sesame_email_outbox
		SET status = 'delivered', attempts = attempts + 1, error_message = NULL,
		    lease_until = NULL, updated_at = now()
		WHERE id = $1 AND status = 'processing' AND lease_until = $2`, item.ID, item.LeaseUntil)
	if err != nil {
		return fmt.Errorf("mark outbox message delivered: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("mark outbox message delivered: %w", err)
	} else if n == 0 {
		return errors.New("outbox message not found")
	}
	return nil
}

func (o *PostgresOutbox) MarkFailed(ctx context.Context, item OutboxItem, attemptErr error) error {
	errorMessage := ""
	if attemptErr != nil {
		errorMessage = attemptErr.Error()
		if len(errorMessage) > 512 {
			errorMessage = errorMessage[:512]
		}
	}
	res, err := o.db.ExecContext(ctx, `
		UPDATE sesame_email_outbox
		SET status = CASE
		        WHEN attempts + 1 >= $3 OR expires_at <= now() THEN 'failed'
		        ELSE 'pending'
		    END,
		    attempts = attempts + 1,
		    error_message = $2,
		    next_attempt_at = now() + LEAST(
		        power(2, attempts) * interval '1 minute',
		        make_interval(secs => $4)
		    ),
		    lease_until = NULL,
		    updated_at = now()
		WHERE id = $1 AND status = 'processing' AND lease_until = $5`,
		item.ID, errorMessage, o.maxAttempts, o.maxRetryInterval.Seconds(), item.LeaseUntil)
	if err != nil {
		return fmt.Errorf("mark outbox message failed: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("mark outbox message failed: %w", err)
	} else if n == 0 {
		return errors.New("outbox message not found")
	}
	return nil
}

func (o *PostgresOutbox) PurgeDeliveredOlderThan(ctx context.Context, age time.Duration) (int64, error) {
	res, err := o.db.ExecContext(ctx, `
		DELETE FROM sesame_email_outbox
		WHERE status = 'delivered' AND updated_at < now() - $1::interval`, age.String())
	if err != nil {
		return 0, fmt.Errorf("purge delivered outbox messages: %w", err)
	}
	return res.RowsAffected()
}

func (o *PostgresOutbox) PurgeFailedOlderThan(ctx context.Context, age time.Duration) (int64, error) {
	res, err := o.db.ExecContext(ctx, `
		DELETE FROM sesame_email_outbox
		WHERE status = 'failed' AND updated_at < now() - $1::interval`, age.String())
	if err != nil {
		return 0, fmt.Errorf("purge failed outbox messages: %w", err)
	}
	return res.RowsAffected()
}

type OutboxEmailSender struct {
	outbox Outbox
}

func NewOutboxEmailSender(outbox Outbox) *OutboxEmailSender {
	return &OutboxEmailSender{outbox: outbox}
}

func (s *OutboxEmailSender) SendAccountEmail(ctx context.Context, message httpapi.AccountEmail) error {
	if httpapi.IsAccountNoticeKind(message.Kind) {
		notices, err := s.noticeOutbox(message)
		if err != nil {
			return err
		}
		return notices.EnqueueAccountNotice(ctx, message)
	}
	if strings.TrimSpace(message.To) == "" {
		return nil
	}
	_, err := s.outbox.Enqueue(ctx, message)
	return err
}

func (s *OutboxEmailSender) SendAccountEmailTx(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) error {
	if httpapi.IsAccountNoticeKind(message.Kind) {
		notices, err := s.noticeOutbox(message)
		if err != nil {
			return err
		}
		return notices.EnqueueAccountNoticeTx(ctx, tx, message)
	}
	if strings.TrimSpace(message.To) == "" {
		return nil
	}
	transactional, ok := s.outbox.(TransactionalOutbox)
	if !ok {
		return errors.New("email outbox does not support transactional enqueue")
	}
	_, err := transactional.EnqueueTx(ctx, tx, message)
	return err
}

func (s *OutboxEmailSender) noticeOutbox(message httpapi.AccountEmail) (AccountNoticeOutbox, error) {
	if strings.TrimSpace(message.AccountID) == "" {
		return nil, errors.New("an account notice needs an account")
	}
	notices, ok := s.outbox.(AccountNoticeOutbox)
	if !ok {
		return nil, errors.New("email outbox does not record account notices")
	}
	return notices, nil
}

type AccountNoticeOutbox interface {
	EnqueueAccountNotice(ctx context.Context, message httpapi.AccountEmail) error
	EnqueueAccountNoticeTx(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) error
}

func (o *PostgresOutbox) EnqueueAccountNotice(ctx context.Context, message httpapi.AccountEmail) error {
	tx, err := o.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := o.EnqueueAccountNoticeTx(ctx, tx, message); err != nil {
		return err
	}
	return tx.Commit()
}

func (o *PostgresOutbox) EnqueueServiceChangeTx(ctx context.Context, tx *sql.Tx, accountID string, ready bool, subject, body string, expiresAt time.Time, emailed map[string]bool) error {
	if err := accounts.RecordNotice(ctx, tx, accounts.NoticeEntry{AccountID: accountID, Kind: "service-change", Subject: subject, Body: body}); err != nil || !ready {
		return err
	}
	addresses, err := accounts.NoticeAddresses(ctx, tx, o.text, accountID)
	if err != nil {
		return err
	}
	for _, address := range addresses {
		recipient := strings.ToLower(address)
		if emailed[recipient] {
			continue
		}
		emailed[recipient] = true
		if _, err := enqueueOutboxMessage(ctx, tx, o.sealer, o.text, httpapi.AccountEmail{
			Kind: "service-change", To: address, Subject: subject, Body: strings.ReplaceAll(body, "\n", queuedLineBreak), ExpiresAt: expiresAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (o *PostgresOutbox) EnqueueAccountNoticeTx(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) error {
	if err := accounts.RecordNotice(ctx, tx, accounts.NoticeEntry{
		AccountID: message.AccountID, Kind: message.Kind, Subject: message.Subject, Body: message.Body,
		SuspensionReason: message.SuspensionReason,
	}); err != nil {
		return err
	}
	addresses, err := accounts.NoticeAddresses(ctx, tx, o.text, message.AccountID)
	if err != nil {
		return err
	}
	if copyTo := strings.TrimSpace(message.CopyTo); copyTo != "" && !slices.ContainsFunc(addresses, func(address string) bool { return strings.EqualFold(address, copyTo) }) {
		addresses = append(addresses, copyTo)
	}
	for _, address := range addresses {
		delivery := message
		delivery.To = address
		delivery.CopyTo = ""
		if _, err := enqueueOutboxMessage(ctx, tx, o.sealer, o.text, delivery); err != nil {
			return err
		}
	}
	return nil
}
