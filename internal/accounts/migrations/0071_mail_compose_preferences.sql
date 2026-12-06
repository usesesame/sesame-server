ALTER TABLE sesame_mail_preferences
  ADD COLUMN IF NOT EXISTS compose_mode TEXT NOT NULL DEFAULT 'docked' CHECK (compose_mode IN ('docked', 'expanded')),
  ADD COLUMN IF NOT EXISTS undo_send_seconds INTEGER NOT NULL DEFAULT 10 CHECK (undo_send_seconds IN (0, 5, 10, 20, 30));
