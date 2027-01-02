ALTER TABLE sesame_accounts ADD COLUMN IF NOT EXISTS mail_invited BOOLEAN NOT NULL DEFAULT TRUE;

CREATE OR REPLACE FUNCTION sesame_refuse_uninvited_mailbox()
RETURNS TRIGGER AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM sesame_accounts WHERE id = NEW.account_id AND NOT mail_invited) THEN
    RAISE EXCEPTION 'the account was not invited to open a mailbox';
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS sesame_mailboxes_need_an_invitation ON sesame_mail_mailboxes;

CREATE TRIGGER sesame_mailboxes_need_an_invitation
BEFORE INSERT ON sesame_mail_mailboxes
FOR EACH ROW EXECUTE FUNCTION sesame_refuse_uninvited_mailbox();

UPDATE sesame_product_plans
SET price = '0',
    annual_price = NULL,
    billing = 'none',
    available = TRUE,
    description = 'Keeps your vault the same on every device you approve.',
    includes = '["End-to-end encryption","Device approval","Conflict review","Use our server when it is open, or your own"]',
    updated_at = NOW()
WHERE id = 'sync';
