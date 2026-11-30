CREATE TABLE IF NOT EXISTS sesame_sync3_owner_key_check (
  id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
  digest TEXT NOT NULL CHECK (digest <> ''),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
