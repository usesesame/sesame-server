CREATE TABLE IF NOT EXISTS sesame_billing_customers (
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  livemode BOOLEAN NOT NULL,
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  provider_customer_id TEXT NOT NULL CHECK (provider_customer_id ~ '^[A-Za-z0-9_]{1,255}$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (account_id, livemode),
  UNIQUE (provider, provider_customer_id)
);

CREATE TABLE IF NOT EXISTS sesame_billing_subscriptions (
  provider_subscription_id TEXT PRIMARY KEY CHECK (provider_subscription_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  livemode BOOLEAN NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('incomplete', 'incomplete_expired', 'trialing', 'active', 'past_due', 'canceled', 'unpaid', 'paused')),
  price_id TEXT NOT NULL DEFAULT '' CHECK (price_id ~ '^[A-Za-z0-9_]{0,255}$'),
  current_period_end TIMESTAMPTZ,
  cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
  first_failure_at TIMESTAMPTZ,
  reconcile_after TIMESTAMPTZ,
  reconcile_failures INTEGER NOT NULL DEFAULT 0 CHECK (reconcile_failures >= 0),
  missing_checks INTEGER NOT NULL DEFAULT 0 CHECK (missing_checks >= 0),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_subscriptions_account_idx ON sesame_billing_subscriptions(account_id);

CREATE TABLE IF NOT EXISTS sesame_billing_events (
  provider_event_id TEXT PRIMARY KEY CHECK (provider_event_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  type TEXT NOT NULL CHECK (type ~ '^[a-z0-9_.]{1,128}$'),
  received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_events_received_idx ON sesame_billing_events(received_at);

CREATE TABLE IF NOT EXISTS sesame_billing_pending_cancels (
  provider_subscription_id TEXT PRIMARY KEY CHECK (provider_subscription_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  refund BOOLEAN NOT NULL DEFAULT FALSE,
  completed BOOLEAN NOT NULL DEFAULT FALSE,
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_pending_cancels_due_idx ON sesame_billing_pending_cancels(next_attempt_at);

CREATE TABLE IF NOT EXISTS sesame_billing_checkouts (
  provider_session_id TEXT PRIMARY KEY CHECK (provider_session_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_checkouts_account_idx ON sesame_billing_checkouts(account_id);

CREATE TABLE IF NOT EXISTS sesame_billing_prices (
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  price_id TEXT NOT NULL CHECK (price_id ~ '^[A-Za-z0-9_]{1,255}$'),
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (provider, price_id)
);

CREATE TABLE IF NOT EXISTS sesame_billing_created_checkouts (
  provider_session_id TEXT PRIMARY KEY CHECK (provider_session_id ~ '^[A-Za-z0-9_]{1,255}$'),
  provider TEXT NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_billing_created_checkouts_created_idx ON sesame_billing_created_checkouts(created_at);

CREATE TABLE IF NOT EXISTS sesame_billing_checkout_generations (
  account_id TEXT PRIMARY KEY REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  generation BIGINT NOT NULL DEFAULT 0 CHECK (generation >= 0)
);
