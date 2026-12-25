ALTER TABLE sesame_support_requests
  ADD COLUMN IF NOT EXISTS abuse_released_at TIMESTAMPTZ;

ALTER TABLE sesame_support_requests DROP CONSTRAINT IF EXISTS sesame_support_requests_abuse_released_check;
ALTER TABLE sesame_support_requests
  ADD CONSTRAINT sesame_support_requests_abuse_released_check
  CHECK (abuse_released_at IS NULL OR COALESCE(abuse_decision_outcome, '') = 'referred');

CREATE OR REPLACE FUNCTION sesame_keep_referred_report()
RETURNS TRIGGER AS $$
BEGIN
  IF OLD.abuse_decision_outcome = 'referred' AND OLD.abuse_released_at IS NULL THEN
    RETURN NULL;
  END IF;
  RETURN OLD;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS sesame_support_requests_keep_referred ON sesame_support_requests;
CREATE TRIGGER sesame_support_requests_keep_referred
BEFORE DELETE ON sesame_support_requests
FOR EACH ROW EXECUTE FUNCTION sesame_keep_referred_report();
