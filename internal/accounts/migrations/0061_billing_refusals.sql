CREATE TABLE IF NOT EXISTS sesame_billing_refusals (
  provider_subscription_id TEXT PRIMARY KEY CHECK (provider_subscription_id ~ '^[A-Za-z0-9_]{1,255}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  livemode BOOLEAN NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_refusals_account_idx ON sesame_billing_refusals(account_id, created_at);

ALTER TABLE sesame_billing_checkout_generations ADD COLUMN IF NOT EXISTS last_checkout_at TIMESTAMPTZ;
