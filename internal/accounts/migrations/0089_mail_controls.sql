ALTER TABLE sesame_mail_mailboxes
  ADD COLUMN IF NOT EXISTS outbound_limit_hour INTEGER,
  ADD COLUMN IF NOT EXISTS outbound_limit_day INTEGER,
  ADD COLUMN IF NOT EXISTS outbound_limit_set_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS outbound_limit_until TIMESTAMPTZ;

ALTER TABLE sesame_mail_mailboxes
  DROP CONSTRAINT IF EXISTS sesame_mail_mailboxes_own_limit;

ALTER TABLE sesame_mail_mailboxes
  ADD CONSTRAINT sesame_mail_mailboxes_own_limit CHECK (
    num_nonnulls(outbound_limit_hour, outbound_limit_day, outbound_limit_set_at, outbound_limit_until) = 0
    OR (
      num_nonnulls(outbound_limit_hour, outbound_limit_day, outbound_limit_set_at, outbound_limit_until) = 4
      AND outbound_limit_hour >= 1
      AND outbound_limit_day >= outbound_limit_hour
      AND outbound_limit_until > outbound_limit_set_at
      AND outbound_limit_until <= outbound_limit_set_at + INTERVAL '91 days'
    )
  );

CREATE TABLE IF NOT EXISTS sesame_mail_outgoing_pause (
  single BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (single),
  started_at TIMESTAMPTZ NOT NULL,
  set_at TIMESTAMPTZ NOT NULL,
  ends_at TIMESTAMPTZ NOT NULL,
  CHECK (started_at <= set_at),
  CHECK (ends_at > set_at AND ends_at <= set_at + INTERVAL '24 hours')
);
