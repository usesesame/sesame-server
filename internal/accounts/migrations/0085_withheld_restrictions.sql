ALTER TABLE sesame_accounts
  ADD COLUMN IF NOT EXISTS suspended_until TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS suspension_extensions INTEGER NOT NULL DEFAULT 0;

ALTER TABLE sesame_mail_mailboxes
  ADD COLUMN IF NOT EXISTS outbound_paused_until TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS outbound_pause_extensions INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS sesame_owed_end_notices (
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  measure TEXT NOT NULL CHECK (measure IN ('account_suspend', 'mail_outbound_pause')),
  owed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (account_id, measure)
);

CREATE TABLE IF NOT EXISTS sesame_owed_start_notices (
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  measure TEXT NOT NULL CHECK (measure IN ('account_suspend', 'mail_outbound_pause')),
  started_at TIMESTAMPTZ,
  owed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (account_id, measure)
);

WITH converted AS (
  UPDATE sesame_accounts
  SET suspended_reason = 'reason_withheld', suspended_until = date_trunc('minute', NOW() + INTERVAL '48 hours')
  WHERE suspended_reason = 'legal_order'
  RETURNING id, suspended_at
)
INSERT INTO sesame_owed_start_notices (account_id, measure, started_at)
SELECT id, 'account_suspend', suspended_at FROM converted;

WITH converted AS (
  UPDATE sesame_mail_mailboxes
  SET outbound_paused_reason = 'staff_reason_withheld', outbound_paused_until = date_trunc('minute', NOW() + INTERVAL '48 hours')
  WHERE outbound_paused_reason = 'staff_legal_order'
  RETURNING account_id, outbound_paused_at
)
INSERT INTO sesame_owed_start_notices (account_id, measure, started_at)
SELECT account_id, 'mail_outbound_pause', outbound_paused_at FROM converted;

ALTER TABLE sesame_accounts
  DROP CONSTRAINT IF EXISTS sesame_accounts_withheld_suspension_ends;

ALTER TABLE sesame_accounts
  ADD CONSTRAINT sesame_accounts_withheld_suspension_ends CHECK (
    suspended_reason IS NULL
    OR (suspended_reason <> 'legal_order' AND (suspended_reason <> 'reason_withheld' OR suspended_until IS NOT NULL))
  );

ALTER TABLE sesame_mail_mailboxes
  DROP CONSTRAINT IF EXISTS sesame_mail_mailboxes_withheld_pause_ends;

ALTER TABLE sesame_mail_mailboxes
  ADD CONSTRAINT sesame_mail_mailboxes_withheld_pause_ends CHECK (
    outbound_paused_reason IS NULL
    OR (outbound_paused_reason <> 'staff_legal_order' AND (outbound_paused_reason <> 'staff_reason_withheld' OR outbound_paused_until IS NOT NULL))
  );
