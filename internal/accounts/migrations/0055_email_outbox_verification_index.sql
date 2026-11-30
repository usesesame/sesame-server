CREATE INDEX IF NOT EXISTS idx_email_outbox_verification_recipient
    ON sesame_email_outbox (to_email, created_at, id)
    WHERE kind = 'verify-email';
