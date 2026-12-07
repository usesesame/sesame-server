CREATE TABLE IF NOT EXISTS sesame_mail_mailboxes (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  account_id TEXT NOT NULL UNIQUE REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  oidc_sub TEXT NOT NULL UNIQUE CHECK (length(oidc_sub) BETWEEN 8 AND 255),
  primary_address TEXT NOT NULL UNIQUE CHECK (length(primary_address) BETWEEN 3 AND 320),
  mail_shard TEXT NOT NULL DEFAULT 'default' CHECK (mail_shard ~ '^[a-z0-9_-]{1,32}$'),
  pgp_fingerprint TEXT CHECK (pgp_fingerprint IS NULL OR pgp_fingerprint ~ '^[0-9A-F]{40,64}$'),
  pgp_public_key_armor TEXT,
  pgp_public_key_binary BYTEA,
  pgp_key_uploaded_at TIMESTAMPTZ,
  pgp_expires_at TIMESTAMPTZ,
  quota_bytes BIGINT NOT NULL CHECK (quota_bytes > 0),
  used_bytes BIGINT NOT NULL DEFAULT 0 CHECK (used_bytes >= 0),
  outbound_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  outbound_paused_reason TEXT,
  outbound_paused_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS sesame_mail_aliases (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  mailbox_id TEXT NOT NULL REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  address TEXT NOT NULL UNIQUE CHECK (length(address) BETWEEN 3 AND 320),
  local_part TEXT NOT NULL CHECK (length(local_part) BETWEEN 1 AND 64),
  domain TEXT NOT NULL CHECK (length(domain) BETWEEN 1 AND 253),
  wkd_hash TEXT NOT NULL CHECK (wkd_hash ~ '^[a-z0-9]{32}$'),
  active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_mail_aliases_mailbox_idx
  ON sesame_mail_aliases(mailbox_id);

CREATE INDEX IF NOT EXISTS sesame_mail_aliases_wkd_idx
  ON sesame_mail_aliases(domain, wkd_hash)
  WHERE active = TRUE;

CREATE TABLE IF NOT EXISTS sesame_mail_custom_domains (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  mailbox_id TEXT NOT NULL REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  domain TEXT NOT NULL CHECK (length(domain) BETWEEN 3 AND 253),
  verification_token TEXT NOT NULL CHECK (length(verification_token) BETWEEN 16 AND 128),
  verified_at TIMESTAMPTZ,
  dkim_selector TEXT NOT NULL DEFAULT 'sesame1' CHECK (dkim_selector ~ '^[a-z0-9-]{1,63}$'),
  dkim_public_key TEXT,
  status TEXT NOT NULL DEFAULT 'pending_dns' CHECK (status IN ('pending_dns', 'verified', 'suspended')),
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (mailbox_id, domain)
);

CREATE UNIQUE INDEX IF NOT EXISTS sesame_mail_custom_domains_verified_domain_idx
  ON sesame_mail_custom_domains(domain)
  WHERE status IN ('verified', 'suspended');

CREATE INDEX IF NOT EXISTS sesame_mail_custom_domains_mailbox_idx
  ON sesame_mail_custom_domains(mailbox_id);

CREATE INDEX IF NOT EXISTS sesame_mail_custom_domains_pending_expires_idx
  ON sesame_mail_custom_domains(expires_at)
  WHERE status = 'pending_dns';

CREATE TABLE IF NOT EXISTS sesame_mail_app_passwords (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  account_id TEXT NOT NULL REFERENCES sesame_accounts(id) ON DELETE CASCADE,
  label TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 80),
  secret_hash TEXT NOT NULL CHECK (length(secret_hash) BETWEEN 20 AND 512),
  security_generation BIGINT NOT NULL CHECK (security_generation >= 0),
  revoked_at TIMESTAMPTZ,
  last_used_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_mail_app_passwords_account_idx
  ON sesame_mail_app_passwords(account_id);

CREATE TABLE IF NOT EXISTS sesame_mail_outbound_events (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  mailbox_id TEXT NOT NULL REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  event_type TEXT NOT NULL CHECK (event_type IN ('sent', 'bounce_hard', 'bounce_soft', 'complaint')),
  recipient_count INTEGER NOT NULL CHECK (recipient_count > 0),
  occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS sesame_mail_outbound_events_mailbox_type_time_idx
  ON sesame_mail_outbound_events(mailbox_id, event_type, occurred_at DESC);

CREATE TABLE IF NOT EXISTS sesame_mail_operator_alerts (
  id TEXT PRIMARY KEY CHECK (id ~ '^[A-Za-z0-9_-]{16,128}$'),
  mailbox_id TEXT NOT NULL REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  severity TEXT NOT NULL CHECK (severity IN ('warning', 'critical')),
  code TEXT NOT NULL CHECK (code ~ '^[a-z0-9_]{2,64}$'),
  message TEXT NOT NULL CHECK (length(message) BETWEEN 1 AND 512),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  acknowledged_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS sesame_mail_operator_alerts_mailbox_idx
  ON sesame_mail_operator_alerts(mailbox_id, created_at DESC);
