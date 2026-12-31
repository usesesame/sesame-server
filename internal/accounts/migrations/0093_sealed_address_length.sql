ALTER TABLE sesame_contact_codes DROP CONSTRAINT IF EXISTS sesame_contact_codes_email_check;
ALTER TABLE sesame_contact_codes ADD CONSTRAINT sesame_contact_codes_email_check CHECK (length(email) BETWEEN 3 AND 1000);
