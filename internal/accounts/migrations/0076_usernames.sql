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
