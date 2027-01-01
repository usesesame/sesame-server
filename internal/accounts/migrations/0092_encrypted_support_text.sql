ALTER TABLE sesame_support_requests ADD COLUMN IF NOT EXISTS text_encrypted BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sesame_support_messages ADD COLUMN IF NOT EXISTS text_encrypted BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sesame_support_notes ADD COLUMN IF NOT EXISTS text_encrypted BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE sesame_support_messages DROP CONSTRAINT IF EXISTS sesame_support_messages_body_check;
ALTER TABLE sesame_support_messages ADD CONSTRAINT sesame_support_messages_body_check CHECK (body <> '');

ALTER TABLE sesame_support_notes DROP CONSTRAINT IF EXISTS sesame_support_notes_body_check;
ALTER TABLE sesame_support_notes ADD CONSTRAINT sesame_support_notes_body_check CHECK (body <> '');
