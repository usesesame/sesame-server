CREATE TABLE IF NOT EXISTS sesame_mail_preferences (
  mailbox_id TEXT PRIMARY KEY REFERENCES sesame_mail_mailboxes(id) ON DELETE CASCADE,
  remote_images TEXT NOT NULL DEFAULT 'ask' CHECK (remote_images IN ('ask', 'never')),
  summary_cards BOOLEAN NOT NULL DEFAULT TRUE,
  version BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
