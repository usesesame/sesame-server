ALTER TABLE sesame_accounts
  ADD COLUMN IF NOT EXISTS recovery_code_hash BYTEA
  CHECK (recovery_code_hash IS NULL OR octet_length(recovery_code_hash) = 32);

ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'security-recovery-code', 'security-username',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning', 'abuse-decision', 'statement-of-reasons'
));
