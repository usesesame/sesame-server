ALTER TABLE sesame_accounts ADD COLUMN IF NOT EXISTS mail_invited BOOLEAN;
UPDATE sesame_accounts SET mail_invited = TRUE WHERE mail_invited IS NULL;
ALTER TABLE sesame_accounts ALTER COLUMN mail_invited SET DEFAULT FALSE;
ALTER TABLE sesame_accounts ALTER COLUMN mail_invited SET NOT NULL;

UPDATE sesame_product_plans
SET price = '0',
    annual_price = NULL,
    billing = 'none',
    available = TRUE,
    includes = '["Sync server run by us","End-to-end encryption","Device approval","Conflict review"]',
    updated_at = NOW()
WHERE id = 'sync';
