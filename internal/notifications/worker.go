package notifications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

var errClaimSkipped = errors.New("outbox claim is no longer current")

type Worker struct {
	outbox       Outbox
	sender       httpapi.EmailSender
	sealer       *ActionURLSealer
	pollInterval time.Duration
	batchSize    int
}

func NewWorker(outbox Outbox, sender httpapi.EmailSender, sealer *ActionURLSealer) *Worker {
	return &Worker{
		outbox:       outbox,
		sender:       sender,
		sealer:       sealer,
		pollInterval: 30 * time.Second,
		batchSize:    25,
	}
}

type EmailBatch interface {
	httpapi.EmailSender
	Close() error
}

type batchOpener interface {
	OpenBatch() EmailBatch
}

func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	w.pollOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.pollOnce(ctx)
		}
	}
}

func (w *Worker) pollOnce(ctx context.Context) {
	for ctx.Err() == nil {
		if !w.deliverBatch(ctx) {
			return
		}
	}
}

func (w *Worker) deliverBatch(ctx context.Context) bool {
	items, err := w.outbox.Poll(ctx, w.batchSize)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("email outbox poll failed", "error", err)
		}
		return false
	}
	if len(items) == 0 {
		return false
	}
	sender := w.sender
	if opener, ok := sender.(batchOpener); ok {
		batch := opener.OpenBatch()
		defer func() {
			if closeErr := batch.Close(); closeErr != nil && ctx.Err() == nil {
				slog.Warn("email outbox connection close failed", "error", closeErr)
			}
		}()
		sender = batch
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return false
		}
		if err := w.deliver(ctx, sender, item); err != nil {
			if errors.Is(err, errClaimSkipped) {
				continue
			}
			if ctx.Err() != nil {
				return false
			}
			slog.Warn("email outbox delivery failed", "id", item.ID, "kind", item.Kind, "error", err)
			if markErr := w.outbox.MarkFailed(ctx, item, err); markErr != nil {
				slog.Warn("email outbox mark-failed failed", "id", item.ID, "error", markErr)
			}
			continue
		}
		if ctx.Err() != nil {
			return false
		}
		if markErr := w.outbox.MarkDelivered(ctx, item); markErr != nil {
			slog.Warn("email outbox mark-delivered failed", "id", item.ID, "error", markErr)
		}
	}
	return true
}

func (w *Worker) deliver(ctx context.Context, sender httpapi.EmailSender, item OutboxItem) error {
	if sender == nil {
		return errors.New("no email sender configured")
	}
	if w.sealer == nil {
		return errors.New("no action URL encryption configured")
	}
	if !item.LeaseUntil.IsZero() && !time.Now().Before(item.LeaseUntil) {
		return errClaimSkipped
	}
	purpose := item.Kind
	if item.Kind == "contact-code" {
		purpose = contactBodyPurpose(item.ID)
	}
	var actionURL string
	var err error
	if strings.HasPrefix(item.SealedActionURL, messageSealedPrefix) {
		var message sealedMessage
		message, err = w.sealer.OpenMessage(item.Kind, item.To, item.SealedActionURL)
		actionURL, item.Subject, item.Body = message.ActionURL, message.Subject, message.Body
	} else {
		actionURL, err = w.sealer.Open(purpose, item.To, item.SealedActionURL)
	}
	if err != nil {
		return fmt.Errorf("open action URL: %w", err)
	}
	var recovery RecoveryState
	if item.Kind == "contact-code" || item.Kind == "recover-password" {
		if actionURL == "" {
			return errors.New("missing recovery payload")
		}
		if item.Kind == "contact-code" {
			item.Body, actionURL = actionURL, ""
		}
		recovery, err = w.outbox.RecoveryPending(ctx, item, actionURL)
		if err != nil {
			return err
		}
		if !recovery.Pending {
			return errClaimSkipped
		}
	}
	message := httpapi.AccountEmail{
		Kind:      item.Kind,
		To:        item.To,
		ActionURL: actionURL,
		ExpiresAt: item.ExpiresAt,
		Subject:   item.Subject,
		Body:      item.Body,
	}
	if recovery.Suspended {
		if message, err = httpapi.SuspendedRecoveryEmail(message, recovery.Statement); err != nil {
			return err
		}
	}
	err = sender.SendAccountEmail(ctx, message)
	if err != nil && (item.Kind == "contact-code" || item.Kind == "recover-password") {
		return errors.New("recovery email delivery failed")
	}
	return err
}

// Synchronous helper for tests and graceful shutdown.
func (w *Worker) DeliverAllOnce(ctx context.Context) {
	w.pollOnce(ctx)
}
