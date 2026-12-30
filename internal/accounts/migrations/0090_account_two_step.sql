CREATE TABLE IF NOT EXISTS sesame_account_two_step (
  account_id TEXT PRIMARY KEY REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  method TEXT NOT NULL CHECK (method IN ('code', 'passkey')),
  sealed_secret BYTEA,
  last_used_counter BIGINT NOT NULL DEFAULT -1,
  started_at TIMESTAMPTZ NOT NULL,
  confirmed_at TIMESTAMPTZ,
  recent_failures INTEGER NOT NULL DEFAULT 0 CHECK (recent_failures >= 0),
  recent_failures_since TIMESTAMPTZ,
  daily_failures INTEGER NOT NULL DEFAULT 0 CHECK (daily_failures >= 0),
  daily_failures_since TIMESTAMPTZ,
  CHECK ((method = 'code') = (sealed_secret IS NOT NULL)),
  CHECK (method = 'code' OR confirmed_at IS NOT NULL)
);

ALTER TABLE sesame_account_tokens DROP CONSTRAINT IF EXISTS sesame_account_tokens_purpose_check;
ALTER TABLE sesame_account_tokens ADD CONSTRAINT sesame_account_tokens_purpose_check
  CHECK (purpose IN ('verify_email', 'recover_password', 'change_email', 'second_step'));

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email', 'contact-code',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'security-recovery-code', 'security-username', 'security-recovery-email',
    'security-two-step-on', 'security-two-step-off', 'security-passkey-only',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning', 'abuse-decision', 'statement-of-reasons'
));
