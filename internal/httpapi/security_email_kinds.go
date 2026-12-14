package httpapi

import "slices"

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

func noticeFor(accountID string, message AccountEmail) AccountEmail {
	message.AccountID = accountID
	return message
}
