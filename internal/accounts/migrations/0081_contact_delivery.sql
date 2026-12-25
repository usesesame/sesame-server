ALTER TABLE sesame_contact_codes ADD COLUMN delivery_id UUID NOT NULL DEFAULT gen_random_uuid();
CREATE UNIQUE INDEX sesame_contact_codes_delivery_idx ON sesame_contact_codes (delivery_id);

UPDATE sesame_email_outbox
SET body = '', action_url = '', lease_until = NULL,
    error_message = CASE WHEN status IN ('pending', 'processing') THEN 'contact_code_upgrade' END,
    status = CASE WHEN status IN ('pending', 'processing') THEN 'failed' ELSE status END
WHERE kind = 'contact-code';
