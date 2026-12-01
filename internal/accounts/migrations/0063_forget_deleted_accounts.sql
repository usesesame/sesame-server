CREATE OR REPLACE FUNCTION sesame_forget_deleted_account()
RETURNS TRIGGER AS $$
BEGIN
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

DROP TRIGGER IF EXISTS sesame_accounts_forget_on_delete ON sesame_accounts;

CREATE TRIGGER sesame_accounts_forget_on_delete
BEFORE DELETE ON sesame_accounts
FOR EACH ROW EXECUTE FUNCTION sesame_forget_deleted_account();

CREATE INDEX IF NOT EXISTS sesame_support_requests_lower_email_idx
  ON sesame_support_requests (LOWER(email));

UPDATE sesame_accounts SET suspended_reason = NULL
WHERE suspended_reason IS NOT NULL
  AND suspended_reason NOT IN ('abuse', 'account_takeover', 'payment_fraud', 'legal_order', 'person_asked');
