ALTER TABLE sesame_email_outbox ADD CONSTRAINT sesame_contact_body_empty
  CHECK (kind <> 'contact-code' OR body = '') NOT VALID;

SET LOCAL enable_seqscan = off;
UPDATE sesame_email_outbox
SET body = '', action_url = '', lease_until = NULL,
    error_message = 'contact_code_upgrade', status = 'failed'
WHERE status IN ('pending', 'processing') AND kind = 'contact-code' AND body <> '';
