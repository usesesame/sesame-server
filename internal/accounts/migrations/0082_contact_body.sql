ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_contact_body_empty
  CHECK (kind <> 'contact-code' OR body = '') NOT VALID;

UPDATE sesame_email_outbox
SET body = '', action_url = '', lease_until = NULL,
    error_message = CASE WHEN status IN ('pending', 'processing') THEN 'contact_code_upgrade' END,
    status = CASE WHEN status IN ('pending', 'processing') THEN 'failed' ELSE status END
WHERE kind = 'contact-code' AND body <> '';

ALTER TABLE sesame_email_outbox VALIDATE CONSTRAINT sesame_contact_body_empty;
