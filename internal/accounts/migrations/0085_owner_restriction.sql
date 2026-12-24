UPDATE sesame_accounts SET suspended_reason = 'owner_restriction'
WHERE suspended_reason = 'legal_order';

UPDATE sesame_mail_mailboxes SET outbound_paused_reason = 'staff_owner_restriction'
WHERE outbound_paused_reason = 'staff_legal_order';
