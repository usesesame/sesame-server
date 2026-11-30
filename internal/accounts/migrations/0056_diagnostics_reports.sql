CREATE TABLE IF NOT EXISTS sesame_diagnostics_reports (
  id TEXT PRIMARY KEY,
  report_code TEXT NOT NULL UNIQUE CHECK (report_code ~ '^SD-[0-9A-HJKMNP-TV-Z]{5}-[0-9A-HJKMNP-TV-Z]{5}$'),
  account_id TEXT REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  device_id TEXT,
  tied_by TEXT NOT NULL CHECK (tied_by IN ('desktop', 'session', 'none')),
  app_version TEXT NOT NULL CHECK (app_version ~ '^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$'),
  platform TEXT NOT NULL CHECK (platform IN ('linux', 'windows', 'macos')),
  sync_state TEXT CHECK (sync_state ~ '^[a-z_]{1,32}$'),
  dropped_lines INTEGER NOT NULL DEFAULT 0 CHECK (dropped_lines BETWEEN 0 AND 100000),
  events JSONB NOT NULL CHECK (jsonb_typeof(events) = 'array'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  expires_at TIMESTAMPTZ NOT NULL,
  CONSTRAINT sesame_diagnostics_reports_tie CHECK (
    (tied_by = 'none' AND account_id IS NULL AND device_id IS NULL)
    OR (tied_by = 'session' AND account_id IS NOT NULL AND device_id IS NULL)
    OR (tied_by = 'desktop' AND account_id IS NOT NULL AND device_id IS NOT NULL)
  )
);

CREATE INDEX IF NOT EXISTS sesame_diagnostics_reports_expires_idx ON sesame_diagnostics_reports(expires_at);
CREATE INDEX IF NOT EXISTS sesame_diagnostics_reports_anonymous_idx ON sesame_diagnostics_reports(expires_at) WHERE account_id IS NULL;
CREATE INDEX IF NOT EXISTS sesame_diagnostics_reports_account_idx ON sesame_diagnostics_reports(account_id) WHERE account_id IS NOT NULL;

ALTER TABLE sesame_support_requests
  ADD COLUMN IF NOT EXISTS diagnostic_report_id TEXT REFERENCES sesame_diagnostics_reports(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS sesame_support_requests_diagnostic_report_idx ON sesame_support_requests(diagnostic_report_id) WHERE diagnostic_report_id IS NOT NULL;
