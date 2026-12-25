CREATE TABLE IF NOT EXISTS sesame_mail_deletions (
  id TEXT PRIMARY KEY DEFAULT ('mdel_' || replace(gen_random_uuid()::text, '-', ''))
    CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  address TEXT NOT NULL CHECK (length(address) BETWEEN 3 AND 320),
  aliases TEXT[] NOT NULL DEFAULT '{}',
  deleted_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE OR REPLACE FUNCTION sesame_remove_deleted_account_mail()
RETURNS TRIGGER AS $$
DECLARE
  mailbox RECORD;
BEGIN
  SELECT id, primary_address INTO mailbox
  FROM sesame_mail_mailboxes
  WHERE account_id = OLD.id
  FOR UPDATE;
  IF NOT FOUND THEN
    RETURN OLD;
  END IF;

  INSERT INTO sesame_mail_deletions (address, aliases)
  SELECT mailbox.primary_address,
         COALESCE(array_agg(address ORDER BY address) FILTER (WHERE address <> mailbox.primary_address), '{}')
  FROM sesame_mail_aliases
  WHERE mailbox_id = mailbox.id;
  RETURN OLD;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS sesame_accounts_remove_mail_on_delete ON sesame_accounts;

CREATE TRIGGER sesame_accounts_remove_mail_on_delete
BEFORE DELETE ON sesame_accounts
FOR EACH ROW EXECUTE FUNCTION sesame_remove_deleted_account_mail();
