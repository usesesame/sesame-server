CREATE TABLE IF NOT EXISTS sesame_mail_key_backups (
  mailbox_id TEXT PRIMARY KEY REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  fingerprint TEXT CHECK (fingerprint <> ''),
  sealed TEXT CHECK (octet_length(sealed) BETWEEN 1 AND 131072),
  version BIGINT NOT NULL CHECK (version >= 1),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK ((fingerprint IS NULL) = (sealed IS NULL))
);
