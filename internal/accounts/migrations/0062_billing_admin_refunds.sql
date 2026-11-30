CREATE TABLE IF NOT EXISTS sesame_billing_admin_refunds (
  provider_invoice_id TEXT PRIMARY KEY CHECK (provider_invoice_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider_subscription_id TEXT NOT NULL CHECK (provider_subscription_id ~ '^[A-Za-z0-9_]{1,255}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  action TEXT NOT NULL CHECK (action IN ('refund_keep', 'refund_end')),
  amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
  currency TEXT NOT NULL CHECK (currency ~ '^[a-z]{3}$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_admin_refunds_account_idx ON sesame_billing_admin_refunds(account_id);

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund'
));

ALTER TABLE sesame_licences DROP CONSTRAINT IF EXISTS sesame_licences_source_check;
ALTER TABLE sesame_licences ADD CONSTRAINT sesame_licences_source_check CHECK (source IN ('manual', 'billing', 'refund'));
