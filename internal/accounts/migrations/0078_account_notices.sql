CREATE TABLE IF NOT EXISTS sesame_account_notices (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (length(kind) BETWEEN 1 AND 64),
  subject TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 300),
  body TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 20000),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_account_notices_account_idx
  ON sesame_account_notices (account_id, created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS sesame_contact_codes (
  account_id TEXT PRIMARY KEY REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  email TEXT NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
  code_hash BYTEA NOT NULL CHECK (octet_length(code_hash) = 32),
  security_generation BIGINT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  expires_at TIMESTAMPTZ NOT NULL
);

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email', 'contact-code',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'security-recovery-code', 'security-username', 'security-recovery-email',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning', 'abuse-decision', 'statement-of-reasons'
));
