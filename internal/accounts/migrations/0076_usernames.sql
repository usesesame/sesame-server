ALTER TABLE sesame_accounts ADD COLUMN IF NOT EXISTS username TEXT;

ALTER TABLE sesame_accounts DROP CONSTRAINT IF EXISTS sesame_accounts_username_check;
ALTER TABLE sesame_accounts ADD CONSTRAINT sesame_accounts_username_check
  CHECK (username IS NULL OR (username = lower(username) AND length(username) BETWEEN 2 AND 64));

CREATE UNIQUE INDEX IF NOT EXISTS sesame_accounts_username_idx ON sesame_accounts (username);

ALTER TABLE sesame_accounts ALTER COLUMN email DROP NOT NULL;

ALTER TABLE sesame_accounts DROP CONSTRAINT IF EXISTS sesame_accounts_identity_check;
ALTER TABLE sesame_accounts ADD CONSTRAINT sesame_accounts_identity_check
  CHECK (username IS NOT NULL OR email IS NOT NULL);

CREATE UNIQUE INDEX IF NOT EXISTS sesame_accounts_email_owner_idx
  ON sesame_accounts (email)
  WHERE username IS NULL OR email_verified_at IS NOT NULL;

ALTER TABLE sesame_accounts DROP CONSTRAINT IF EXISTS sesame_accounts_email_key;

ALTER TABLE sesame_accounts ADD COLUMN IF NOT EXISTS ready BOOLEAN
  GENERATED ALWAYS AS (username IS NOT NULL OR email_verified_at IS NOT NULL) STORED;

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
  WHERE OLD.email_verified_at IS NULL AND OLD.username IS NULL AND LOWER(email) = LOWER(OLD.email) AND status = 'registered';
  RETURN OLD;
END $$ LANGUAGE plpgsql;
