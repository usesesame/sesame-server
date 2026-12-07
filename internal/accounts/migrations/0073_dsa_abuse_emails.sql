ALTER TABLE sesame_email_outbox DROP CONSTRAINT IF EXISTS sesame_email_outbox_kind_check;
ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_email_outbox_kind_check CHECK (kind IN (
    'verify-email', 'recover-password', 'change-email',
    'security-sign-in', 'security-password-changed', 'security-email-changed',
    'security-passkey-added', 'security-passkey-removed', 'security-desktop-linked', 'security-desktop-revoked',
    'security-sync-vault-deleted', 'security-sync-device-added', 'security-sync-device-removed', 'security-sync-vault-reset',
    'beta-release', 'support-reply', 'product-announcement',
    'support-receipt', 'support-staff-notify',
    'billing-withdrawal', 'billing-refund',
    'abuse-warning', 'abuse-decision', 'statement-of-reasons'
));

ALTER TABLE sesame_support_requests
  ADD COLUMN IF NOT EXISTS abuse_decision_outcome TEXT,
  ADD COLUMN IF NOT EXISTS abuse_decided_at TIMESTAMPTZ;

ALTER TABLE sesame_support_requests DROP CONSTRAINT IF EXISTS sesame_support_requests_abuse_decision_outcome_check;
ALTER TABLE sesame_support_requests
  ADD CONSTRAINT sesame_support_requests_abuse_decision_outcome_check
  CHECK (abuse_decision_outcome IS NULL OR abuse_decision_outcome IN ('action_taken', 'no_action', 'referred'));

CREATE OR REPLACE FUNCTION sesame_forget_deleted_account()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM 1
  FROM sesame_support_requests
  WHERE account_id = OLD.id
     OR (OLD.email_verified_at IS NOT NULL AND account_id IS NULL AND LOWER(email) = LOWER(OLD.email))
  ORDER BY id
  FOR UPDATE;

  DELETE FROM sesame_email_outbox
  WHERE support_message_id IN (
    SELECT message.id
    FROM sesame_support_messages message
    JOIN sesame_support_requests request ON request.id = message.ticket_id
    WHERE request.account_id = OLD.id
       OR (OLD.email_verified_at IS NOT NULL AND request.account_id IS NULL AND LOWER(request.email) = LOWER(OLD.email))
  );
  DELETE FROM sesame_support_requests
  WHERE account_id = OLD.id
     OR (OLD.email_verified_at IS NOT NULL AND account_id IS NULL AND LOWER(email) = LOWER(OLD.email));
  DELETE FROM sesame_beta_eligibility
  WHERE OLD.email_verified_at IS NOT NULL AND LOWER(email) = LOWER(OLD.email) AND status = 'registered';
  UPDATE sesame_beta_eligibility SET status = 'eligible', registered_at = NULL
  WHERE OLD.email_verified_at IS NULL AND LOWER(email) = LOWER(OLD.email) AND status = 'registered';
  RETURN OLD;
END $$ LANGUAGE plpgsql;
