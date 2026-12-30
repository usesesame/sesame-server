package httpapi

import (
	"context"
	"database/sql"
	"slices"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

var SecurityEmailKinds = []string{
	"security-sign-in",
	"security-password-changed",
	"security-email-changed",
	"security-passkey-added",
	"security-passkey-removed",
	"security-desktop-linked",
	"security-desktop-revoked",
	"security-sync-vault-deleted",
	"security-sync-device-added",
	"security-sync-device-removed",
	"security-sync-vault-reset",
	"security-recovery-code",
	"security-username",
	"security-recovery-email",
	"security-two-step-on",
	"security-two-step-off",
	"security-passkey-only",
	"security-mail-app-password",
}

var accountNoticeKinds = map[string]bool{
	"billing-withdrawal":   true,
	"billing-refund":       true,
	"abuse-warning":        true,
	"statement-of-reasons": true,
}

func IsAccountNoticeKind(kind string) bool {
	return accountNoticeKinds[kind] || slices.Contains(SecurityEmailKinds, kind)
}

type storedNotices struct{ text *authkit.TextSealer }

func (n storedNotices) SendAccountEmailTx(ctx context.Context, tx *sql.Tx, message AccountEmail) error {
	_, err := accounts.RecordNotice(ctx, tx, n.text, accounts.NoticeEntry{
		AccountID: message.AccountID, Kind: message.Kind, Subject: message.Subject, Body: message.Body,
		SuspensionReason: message.SuspensionReason,
	})
	return err
}

func (a *api) restrictionSender() (TransactionalEmailSender, bool) {
	if a.config.EmailSender == nil {
		return storedNotices{text: a.config.StoredText}, true
	}
	sender, ok := a.config.EmailSender.(TransactionalEmailSender)
	return sender, ok
}

func noticeFor(accountID string, message AccountEmail) AccountEmail {
	message.AccountID = accountID
	return message
}
