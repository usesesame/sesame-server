CREATE TABLE IF NOT EXISTS sesame_daily_totals (
  day DATE PRIMARY KEY,
  accounts INTEGER NOT NULL CHECK (accounts >= 0),
  verified_accounts INTEGER NOT NULL CHECK (verified_accounts >= 0),
  new_accounts INTEGER NOT NULL CHECK (new_accounts >= 0),
  web_active_30d INTEGER NOT NULL CHECK (web_active_30d >= 0),
  desktops_linked INTEGER NOT NULL CHECK (desktops_linked >= 0),
  desktops_active_7d INTEGER NOT NULL CHECK (desktops_active_7d >= 0),
  sync_vaults INTEGER NOT NULL CHECK (sync_vaults >= 0),
  sync_licences INTEGER NOT NULL CHECK (sync_licences >= 0),
  new_tickets INTEGER NOT NULL CHECK (new_tickets >= 0),
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_account_events_type_time_idx
  ON sesame_account_events (event_type, created_at);
