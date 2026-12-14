ALTER TABLE sesame_account_notices
  ADD COLUMN IF NOT EXISTS suspension_reason TEXT
  CHECK (suspension_reason IS NULL OR length(suspension_reason) BETWEEN 1 AND 64);
