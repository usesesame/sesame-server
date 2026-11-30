ALTER TABLE sesame_billing_subscriptions ADD COLUMN IF NOT EXISTS started_at TIMESTAMPTZ;
ALTER TABLE sesame_billing_subscriptions ADD COLUMN IF NOT EXISTS withdrawn_at TIMESTAMPTZ;

ALTER TABLE sesame_billing_pending_cancels ADD COLUMN IF NOT EXISTS refund_since TIMESTAMPTZ;
ALTER TABLE sesame_billing_pending_cancels ADD COLUMN IF NOT EXISTS cancel_done BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal'
));
