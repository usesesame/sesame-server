CREATE TABLE IF NOT EXISTS sesame_mail_key_pins (
  mailbox_id TEXT PRIMARY KEY REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  sealed TEXT NOT NULL CHECK (octet_length(sealed) BETWEEN 1 AND 524288),
  version BIGINT NOT NULL CHECK (version >= 1),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
