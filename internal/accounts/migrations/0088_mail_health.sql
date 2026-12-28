CREATE TABLE IF NOT EXISTS sesame_mail_health_latest (
  single BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (single),
  sampled_at TIMESTAMPTZ NOT NULL,
  queued BIGINT CHECK (queued >= 0),
  overdue_seconds BIGINT CHECK (overdue_seconds >= 0),
  mailbox_bytes BIGINT CHECK (mailbox_bytes >= 0),
  disk_used_bytes BIGINT CHECK (disk_used_bytes >= 0),
  disk_total_bytes BIGINT CHECK (disk_total_bytes > 0),
  backup_age_seconds BIGINT CHECK (backup_age_seconds >= 0),
  offsite_backup_age_seconds BIGINT CHECK (offsite_backup_age_seconds >= 0),
  certificate_days_left BIGINT CHECK (certificate_days_left >= 0),
  CHECK ((disk_used_bytes IS NULL) = (disk_total_bytes IS NULL)),
  CHECK (disk_used_bytes <= disk_total_bytes)
);

CREATE TABLE IF NOT EXISTS sesame_mail_health_hours (
  hour TIMESTAMPTZ PRIMARY KEY,
  readings INTEGER NOT NULL CHECK (readings > 0),
  queued_peak BIGINT CHECK (queued_peak >= 0),
  overdue_seconds_peak BIGINT CHECK (overdue_seconds_peak >= 0),
  mailbox_bytes_last BIGINT CHECK (mailbox_bytes_last >= 0),
  disk_free_bytes_min BIGINT CHECK (disk_free_bytes_min >= 0)
);
