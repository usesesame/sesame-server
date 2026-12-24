ALTER TABLE sesame_accounts
  ADD COLUMN IF NOT EXISTS suspended_until TIMESTAMPTZ;

ALTER TABLE sesame_mail_mailboxes
  ADD COLUMN IF NOT EXISTS outbound_paused_until TIMESTAMPTZ;

UPDATE sesame_accounts
SET suspended_reason = 'reason_withheld', suspended_until = NOW() + INTERVAL '48 hours'
WHERE suspended_reason = 'legal_order';

UPDATE sesame_mail_mailboxes
SET outbound_paused_reason = 'staff_reason_withheld', outbound_paused_until = NOW() + INTERVAL '48 hours'
WHERE outbound_paused_reason = 'staff_legal_order';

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
