CREATE TABLE IF NOT EXISTS sesame_name_claims (
  name_hash BYTEA PRIMARY KEY CHECK (octet_length(name_hash) = 32),
  claimed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS sesame_name_key_check (
  id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
  digest TEXT NOT NULL CHECK (digest <> ''),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
