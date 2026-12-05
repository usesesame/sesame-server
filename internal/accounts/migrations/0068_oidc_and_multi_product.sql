ALTER TABLE sesame_billing_prices
  ADD COLUMN IF NOT EXISTS product TEXT NOT NULL DEFAULT 'sync' CHECK (product ~ '^[a-z0-9_-]{1,32}$');

CREATE TABLE IF NOT EXISTS sesame_oidc_auth_requests (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  client_id TEXT NOT NULL CHECK (client_id ~ '^[a-z0-9_-]{2,64}$'),
  redirect_uri TEXT NOT NULL CHECK (length(redirect_uri) BETWEEN 1 AND 2048),
  state TEXT NOT NULL CHECK (length(state) BETWEEN 1 AND 512),
  nonce TEXT NOT NULL CHECK (length(nonce) BETWEEN 1 AND 512),
  scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
  code_challenge TEXT NOT NULL CHECK (code_challenge ~ '^[A-Za-z0-9_-]{43}$'),
  code_challenge_method TEXT NOT NULL CHECK (code_challenge_method = 'S256'),
  account_id TEXT REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  session_id TEXT,
  security_generation BIGINT NOT NULL DEFAULT 0 CHECK (security_generation >= 0),
  auth_time TIMESTAMPTZ,
  done BOOLEAN NOT NULL DEFAULT FALSE,
  code_hash BYTEA UNIQUE CHECK (code_hash IS NULL OR octet_length(code_hash) = 32),
  code_redeemed_at TIMESTAMPTZ,
  redemption_token TEXT,
  replay_detected BOOLEAN NOT NULL DEFAULT FALSE,
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_oidc_auth_requests_expires_idx
  ON sesame_oidc_auth_requests(expires_at);

CREATE INDEX IF NOT EXISTS sesame_oidc_auth_requests_account_idx
  ON sesame_oidc_auth_requests(account_id)
  WHERE account_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS sesame_oidc_auth_requests_session_idx
  ON sesame_oidc_auth_requests(session_id)
  WHERE session_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS sesame_oidc_refresh_tokens (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  family_id TEXT NOT NULL CHECK (family_id ~ '^[A-Za-z0-9_-]{16,128}$'),
  auth_request_id TEXT CHECK (auth_request_id IS NULL OR auth_request_id ~ '^[A-Za-z0-9_-]{16,128}$'),
  token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  session_id TEXT,
  client_id TEXT NOT NULL CHECK (client_id ~ '^[a-z0-9_-]{2,64}$'),
  security_generation BIGINT NOT NULL CHECK (security_generation >= 0),
  scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
  auth_time TIMESTAMPTZ NOT NULL,
  rotated_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ,
  expires_at TIMESTAMPTZ NOT NULL,
  absolute_expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_oidc_refresh_tokens_family_idx
  ON sesame_oidc_refresh_tokens(family_id);

CREATE INDEX IF NOT EXISTS sesame_oidc_refresh_tokens_account_idx
  ON sesame_oidc_refresh_tokens(account_id);

CREATE INDEX IF NOT EXISTS sesame_oidc_refresh_tokens_session_idx
  ON sesame_oidc_refresh_tokens(session_id)
  WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS sesame_oidc_refresh_tokens_auth_request_idx
  ON sesame_oidc_refresh_tokens(auth_request_id)
  WHERE auth_request_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS sesame_oidc_refresh_tokens_expires_idx
  ON sesame_oidc_refresh_tokens(expires_at);

CREATE TABLE IF NOT EXISTS sesame_oidc_access_tokens (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  family_id TEXT NOT NULL CHECK (family_id ~ '^[A-Za-z0-9_-]{16,128}$'),
  auth_request_id TEXT CHECK (auth_request_id IS NULL OR auth_request_id ~ '^[A-Za-z0-9_-]{16,128}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  session_id TEXT,
  client_id TEXT NOT NULL CHECK (client_id ~ '^[a-z0-9_-]{2,64}$'),
  security_generation BIGINT NOT NULL CHECK (security_generation >= 0),
  scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
  revoked_at TIMESTAMPTZ,
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_oidc_access_tokens_family_idx
  ON sesame_oidc_access_tokens(family_id);

CREATE INDEX IF NOT EXISTS sesame_oidc_access_tokens_account_idx
  ON sesame_oidc_access_tokens(account_id);

CREATE INDEX IF NOT EXISTS sesame_oidc_access_tokens_session_idx
  ON sesame_oidc_access_tokens(session_id)
  WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS sesame_oidc_access_tokens_auth_request_idx
  ON sesame_oidc_access_tokens(auth_request_id)
  WHERE auth_request_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS sesame_oidc_access_tokens_expires_idx
  ON sesame_oidc_access_tokens(expires_at);
