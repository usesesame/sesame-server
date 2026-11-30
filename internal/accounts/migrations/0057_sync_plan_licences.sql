ALTER TABLE sesame_product_plans
  ADD COLUMN IF NOT EXISTS currency TEXT NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$');

ALTER TABLE sesame_licences
  ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'billing'));

CREATE UNIQUE INDEX IF NOT EXISTS sesame_licences_one_live_idx
  ON sesame_licences(account_id, product, source)
  WHERE status IN ('pending', 'active', 'grace_period');

CREATE OR REPLACE FUNCTION sesame_record_entitlement_transition()
RETURNS TRIGGER AS $$
BEGIN
  IF TG_OP = 'INSERT'
     OR NEW.status <> OLD.status
     OR NEW.expires_at IS DISTINCT FROM OLD.expires_at
     OR NEW.grace_ends_at IS DISTINCT FROM OLD.grace_ends_at THEN
    INSERT INTO sesame_entitlement_events (licence_id, account_id, from_status, to_status, reason, provider_event_reference)
    VALUES (
      NEW.id,
      NEW.account_id,
      CASE WHEN TG_OP = 'INSERT' THEN NULL ELSE OLD.status END,
      NEW.status,
      LEFT(COALESCE(current_setting('sesame.entitlement_reason', true), ''), 64),
      NEW.receipt_reference
    );
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
