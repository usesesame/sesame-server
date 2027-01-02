ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email', 'contact-code',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'security-recovery-code', 'security-username', 'security-recovery-email',
    'security-two-step-on', 'security-two-step-off', 'security-passkey-only', 'security-mail-app-password',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning', 'abuse-decision', 'statement-of-reasons', 'service-change'
));
