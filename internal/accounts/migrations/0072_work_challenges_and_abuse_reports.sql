CREATE TABLE IF NOT EXISTS sesame_spent_work_challenges (
  digest BYTEA PRIMARY KEY CHECK (octet_length(digest) = 32),
  expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS sesame_spent_work_challenges_expiry_idx
  ON sesame_spent_work_challenges(expires_at);

ALTER TABLE sesame_support_requests DROP CONSTRAINT IF EXISTS sesame_support_requests_category_check;

ALTER TABLE sesame_support_requests
  ADD CONSTRAINT sesame_support_requests_category_check
  CHECK (category IN ('general', 'account', 'import', 'sync', 'browser_helper', 'billing', 'bug', 'abuse'));

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning'
));

ALTER TABLE sesame_mail_mailboxes ADD COLUMN IF NOT EXISTS outbound_resumed_at TIMESTAMPTZ;
