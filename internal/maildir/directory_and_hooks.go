package maildir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/mail"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const (
	complaintPauseThreshold   int64 = 2
	hardBounceAbsoluteCeiling int64 = 5
	hardBounceRatioMinSent    int64 = 10
	hardBounceRatioPercent    int64 = 5
	outboundFeedbackWindow          = 24 * time.Hour
	suspensionRetryWindow           = 48 * time.Hour
)

func (s *Service) LookupDirectoryBySubject(ctx context.Context, subjectOrAddress string) (DirectoryRecord, error) {
	now := s.now()
	raw := strings.TrimSpace(subjectOrAddress)
	if raw == "" {
		return DirectoryRecord{}, ErrNotFound
	}
	lowered := strings.ToLower(raw)
	var accountID, mailboxID string
	var matchedAliasDomain sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT
			mb.account_id,
			mb.id,
			CASE
				WHEN mb.oidc_sub = $1 OR lower(mb.primary_address) = $2 THEN NULL
				ELSE (
					SELECT al.domain FROM sesame_mail_aliases al
					WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
					LIMIT 1
				)
			END
		FROM sesame_mail_mailboxes mb
		WHERE mb.oidc_sub = $1
			OR lower(mb.primary_address) = $2
			OR EXISTS (
				SELECT 1 FROM sesame_mail_aliases al
				WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
			)
		LIMIT 1
	`, raw, lowered).Scan(&accountID, &mailboxID, &matchedAliasDomain)
	if errors.Is(err, sql.ErrNoRows) {
		return DirectoryRecord{}, ErrNotFound
	}
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("lookup directory by subject: %w", err)
	}
	if matchedAliasDomain.Valid {
		usable, err := s.aliasDomainUsable(ctx, s.db, mailboxID, matchedAliasDomain.String)
		if err != nil {
			return DirectoryRecord{}, err
		}
		if !usable {
			return DirectoryRecord{}, ErrNotFound
		}
	}
	return s.loadDirectoryRecordByAccountID(ctx, accountID, now)
}

func (s *Service) LookupDirectoryByRecipient(ctx context.Context, rawAddress string) (DirectoryRecord, error) {
	now := s.now()
	address := normalizeEmailAddress(rawAddress)
	if address == "" {
		return DirectoryRecord{}, ErrNotFound
	}
	var accountID, mailboxID, domain string
	err := s.db.QueryRowContext(ctx, `
		SELECT mb.account_id, mb.id, al.domain
		FROM sesame_mail_aliases al
		JOIN sesame_mail_mailboxes mb ON mb.id = al.mailbox_id
		WHERE lower(al.address) = $1 AND al.active = TRUE
	`, address).Scan(&accountID, &mailboxID, &domain)
	if errors.Is(err, sql.ErrNoRows) {
		return DirectoryRecord{}, ErrNotFound
	}
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("lookup directory by recipient: %w", err)
	}
	if !s.isSystemDomain(domain) {
		var verified bool
		if err := s.db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM sesame_mail_custom_domains
				WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
			)
		`, mailboxID, domain).Scan(&verified); err != nil {
			return DirectoryRecord{}, fmt.Errorf("verify recipient custom domain: %w", err)
		}
		if !verified {
			return DirectoryRecord{}, ErrNotFound
		}
	}
	return s.loadDirectoryRecordByAccountID(ctx, accountID, now)
}

func (s *Service) loadDirectoryRecordByAccountID(ctx context.Context, accountID string, now time.Time) (DirectoryRecord, error) {
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return DirectoryRecord{}, err
	}
	if state.RecentlySuspended && state.Ready {
		return DirectoryRecord{}, ErrRecentlySuspended
	}
	if state.Suspended {
		return DirectoryRecord{}, ErrAccountSuspended
	}
	if !state.Ready {
		return DirectoryRecord{}, ErrEmailUnverified
	}
	var rec DirectoryRecord
	var fp, armor sql.NullString
	var pgpExpires sql.NullTime
	err = s.db.QueryRowContext(ctx, `
		SELECT
			id, oidc_sub, primary_address, mail_shard,
			used_bytes, pgp_fingerprint, pgp_public_key_armor, pgp_expires_at,
			outbound_enabled
		FROM sesame_mail_mailboxes
		WHERE account_id = $1
	`, accountID).Scan(
		&rec.MailboxID, &rec.Subject, &rec.PrimaryAddress, &rec.MailShard,
		&rec.UsedBytes, &fp, &armor, &pgpExpires,
		&rec.OutboundEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DirectoryRecord{}, ErrNotFound
	}
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("load directory record: %w", err)
	}
	rec.Active = true
	rec.PlanTier = planTierString(state.PaidMail)
	rec.QuotaBytes = s.quotaForPlan(state.PaidMail)
	if fp.Valid && armor.Valid && (!pgpExpires.Valid || pgpExpires.Time.After(now)) {
		rec.PGPFingerprint = fp.String
		rec.PGPPublicKeyArmor = armor.String
		if pgpExpires.Valid {
			t := pgpExpires.Time.UTC()
			rec.PGPExpiresAt = &t
		}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT al.address, al.domain
		FROM sesame_mail_aliases al
		WHERE al.mailbox_id = $1 AND al.active = TRUE
			AND (
				NOT EXISTS (
					SELECT 1 FROM sesame_mail_custom_domains cd
					WHERE cd.mailbox_id = al.mailbox_id AND cd.domain = al.domain
				)
				OR EXISTS (
					SELECT 1 FROM sesame_mail_custom_domains cd
					WHERE cd.mailbox_id = al.mailbox_id AND cd.domain = al.domain AND cd.status = 'verified'
				)
			)
		ORDER BY al.created_at ASC, al.id ASC
	`, rec.MailboxID)
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("list directory emails: %w", err)
	}
	defer rows.Close()
	emails := []string{}
	for rows.Next() {
		var addr, domain string
		if err := rows.Scan(&addr, &domain); err != nil {
			return DirectoryRecord{}, fmt.Errorf("scan directory email: %w", err)
		}
		if !s.isSystemDomain(domain) {
			var verified bool
			if err := s.db.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM sesame_mail_custom_domains
					WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
				)
			`, rec.MailboxID, domain).Scan(&verified); err != nil {
				return DirectoryRecord{}, fmt.Errorf("verify alias domain: %w", err)
			}
			if !verified {
				continue
			}
		}
		emails = append(emails, addr)
	}
	if err := rows.Err(); err != nil {
		return DirectoryRecord{}, fmt.Errorf("iterate directory emails: %w", err)
	}
	rec.Emails = emails
	return rec, nil
}

func (s *Service) LookupWKDKey(ctx context.Context, rawDomain, rawHash string) ([]byte, error) {
	now := s.now()
	domain := normalizeDomain(rawDomain)
	wkdHash := strings.ToLower(strings.TrimSpace(rawHash))
	if !isValidDomain(domain) || len(wkdHash) != 32 {
		return nil, ErrNotFound
	}
	var keyBytes []byte
	var pgpExpires sql.NullTime
	var mailboxID string
	err := s.db.QueryRowContext(ctx, `
		SELECT mb.id, mb.pgp_public_key_binary, mb.pgp_expires_at
		FROM sesame_mail_aliases al
		JOIN sesame_mail_mailboxes mb ON mb.id = al.mailbox_id
		JOIN sesame_accounts a ON a.id = mb.account_id
		WHERE al.domain = $1
			AND al.wkd_hash = $2
			AND al.active = TRUE
			AND a.suspended_at IS NULL
			AND a.ready
			AND mb.pgp_public_key_binary IS NOT NULL
		LIMIT 1
	`, domain, wkdHash).Scan(&mailboxID, &keyBytes, &pgpExpires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup wkd key: %w", err)
	}
	if len(keyBytes) == 0 || (pgpExpires.Valid && !pgpExpires.Time.After(now)) {
		return nil, ErrNotFound
	}
	if !s.isSystemDomain(domain) {
		var verified bool
		if err := s.db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM sesame_mail_custom_domains
				WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
			)
		`, mailboxID, domain).Scan(&verified); err != nil {
			return nil, fmt.Errorf("verify wkd custom domain: %w", err)
		}
		if !verified {
			return nil, ErrNotFound
		}
	}
	return keyBytes, nil
}

type recipientMailState struct {
	MailboxID       string
	AccountID       string
	Suspended       bool
	SuspendedLately bool
	Ready           bool
	PaidMail        bool
	HasPGPKey       bool
	PGPExpiresAt    *time.Time
	UsedBytes       int64
	QuotaBytes      int64
	OutboundEnabled bool
	CreatedAt       time.Time
}

func (s *Service) lookupRecipientState(ctx context.Context, q queryRower, address string, now time.Time) (recipientMailState, bool, error) {
	var st recipientMailState
	var pgpExpires, suspendedAt sql.NullTime
	var aliasDomain string
	err := q.QueryRowContext(ctx, `
		SELECT
			mb.id,
			mb.account_id,
			al.domain,
			a.suspended_at,
			a.ready,
			EXISTS (
				SELECT 1 FROM sesame_licences l
				WHERE l.account_id = a.id
					AND l.product = $2
					AND (
						(l.status = 'active' AND (l.expires_at IS NULL OR l.expires_at > $3))
						OR (l.status = 'grace_period' AND l.grace_ends_at IS NOT NULL AND l.grace_ends_at > $3)
					)
			),
			mb.pgp_public_key_binary IS NOT NULL AND octet_length(mb.pgp_public_key_binary) > 0,
			mb.pgp_expires_at,
			mb.used_bytes,
			mb.outbound_enabled,
			mb.created_at
		FROM sesame_mail_aliases al
		JOIN sesame_mail_mailboxes mb ON mb.id = al.mailbox_id
		JOIN sesame_accounts a ON a.id = mb.account_id
		WHERE lower(al.address) = $1 AND al.active = TRUE
		LIMIT 1
	`, address, accounts.MailProduct, now).Scan(
		&st.MailboxID, &st.AccountID, &aliasDomain, &suspendedAt, &st.Ready, &st.PaidMail,
		&st.HasPGPKey, &pgpExpires, &st.UsedBytes, &st.OutboundEnabled, &st.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return recipientMailState{}, false, nil
	}
	if err != nil {
		return recipientMailState{}, false, fmt.Errorf("lookup recipient mail state: %w", err)
	}
	st.Suspended = suspendedAt.Valid
	st.SuspendedLately = recentlySuspended(suspendedAt, now)
	if !s.isSystemDomain(aliasDomain) {
		var verified bool
		if err := q.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM sesame_mail_custom_domains
				WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
			)
		`, st.MailboxID, aliasDomain).Scan(&verified); err != nil {
			return recipientMailState{}, false, fmt.Errorf("verify recipient custom domain: %w", err)
		}
		if !verified {
			return recipientMailState{}, false, nil
		}
	}
	if pgpExpires.Valid {
		t := pgpExpires.Time.UTC()
		st.PGPExpiresAt = &t
	}
	st.QuotaBytes = s.quotaForPlan(st.PaidMail)
	return st, true, nil
}

func (s *Service) lookupSenderState(ctx context.Context, q queryRower, saslLogin string, now time.Time) (recipientMailState, bool, error) {
	raw := strings.TrimSpace(saslLogin)
	if raw == "" {
		return recipientMailState{}, false, nil
	}
	lowered := strings.ToLower(raw)
	var st recipientMailState
	var pgpExpires sql.NullTime
	var matchedAliasDomain sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT
			mb.id,
			mb.account_id,
			a.suspended_at IS NOT NULL,
			a.ready,
			EXISTS (
				SELECT 1 FROM sesame_licences l
				WHERE l.account_id = a.id
					AND l.product = $3
					AND (
						(l.status = 'active' AND (l.expires_at IS NULL OR l.expires_at > $4))
						OR (l.status = 'grace_period' AND l.grace_ends_at IS NOT NULL AND l.grace_ends_at > $4)
					)
			),
			mb.pgp_public_key_binary IS NOT NULL AND octet_length(mb.pgp_public_key_binary) > 0,
			mb.pgp_expires_at,
			mb.used_bytes,
			mb.outbound_enabled,
			mb.created_at,
			CASE
				WHEN mb.oidc_sub = $1 OR lower(mb.primary_address) = $2 THEN NULL
				ELSE (
					SELECT al.domain FROM sesame_mail_aliases al
					WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
					LIMIT 1
				)
			END
		FROM sesame_mail_mailboxes mb
		JOIN sesame_accounts a ON a.id = mb.account_id
		WHERE mb.oidc_sub = $1
			OR lower(mb.primary_address) = $2
			OR EXISTS (
				SELECT 1 FROM sesame_mail_aliases al
				WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
			)
		LIMIT 1
	`, raw, lowered, accounts.MailProduct, now).Scan(
		&st.MailboxID, &st.AccountID, &st.Suspended, &st.Ready, &st.PaidMail,
		&st.HasPGPKey, &pgpExpires, &st.UsedBytes, &st.OutboundEnabled, &st.CreatedAt,
		&matchedAliasDomain,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return recipientMailState{}, false, nil
	}
	if err != nil {
		return recipientMailState{}, false, fmt.Errorf("lookup sender mail state: %w", err)
	}
	if matchedAliasDomain.Valid {
		usable, err := s.aliasDomainUsable(ctx, q, st.MailboxID, matchedAliasDomain.String)
		if err != nil {
			return recipientMailState{}, false, err
		}
		if !usable {
			return recipientMailState{}, false, nil
		}
	}
	if pgpExpires.Valid {
		t := pgpExpires.Time.UTC()
		st.PGPExpiresAt = &t
	}
	st.QuotaBytes = s.quotaForPlan(st.PaidMail)
	return st, true, nil
}

func (s *Service) EvaluateMTAHook(ctx context.Context, req MTAHookRequest) (MTAHookResponse, error) {
	now := s.now()
	stage := strings.ToUpper(strings.TrimSpace(req.Context.Stage))
	switch stage {
	case "MAIL", "RCPT", "DATA":
	default:
		return rejectHook(550, "5.7.1", "Unsupported MTA hook stage"), nil
	}

	var msgSize int64
	if stage == "DATA" {
		if req.Message == nil || req.Message.Size < 0 {
			return rejectHook(550, "5.7.1", "Message size is missing or invalid"), nil
		}
		msgSize = req.Message.Size
	}

	authenticated := req.Context.SASL != nil && strings.TrimSpace(req.Context.SASL.Login) != ""
	if authenticated {
		return s.evaluateAuthenticatedSubmission(ctx, stage, req.Context.SASL.Login, req.Envelope.From, req.Envelope.To, req.Message, msgSize, now)
	}
	if stage == "MAIL" {
		return acceptHook(), nil
	}
	return s.evaluateInboundDelivery(ctx, stage, req.Envelope.To, msgSize, now)
}

func (s *Service) evaluateInboundDelivery(ctx context.Context, stage string, recipients []MTAHookAddress, msgSize int64, now time.Time) (MTAHookResponse, error) {
	if len(recipients) == 0 {
		return rejectHook(550, "5.1.1", "Recipient required"), nil
	}
	for _, rcpt := range recipients {
		addr := normalizeEmailAddress(rcpt.Address)
		if addr == "" {
			return rejectHook(550, "5.1.1", "Invalid recipient address"), nil
		}
		st, found, err := s.lookupRecipientState(ctx, s.db, addr, now)
		if err != nil {
			return MTAHookResponse{}, err
		}
		if resp, blocked := checkRecipientAvailable(st, found); blocked {
			return resp, nil
		}
		if resp, blocked := s.checkRecipientEncryptionAndQuota(st, stage, msgSize, now); blocked {
			return resp, nil
		}
	}
	return acceptHook(), nil
}

func (s *Service) evaluateAuthenticatedSubmission(ctx context.Context, stage, saslLogin string, from *MTAHookAddress, recipients []MTAHookAddress, message *MTAHookMessage, msgSize int64, now time.Time) (MTAHookResponse, error) {
	sender, found, err := s.lookupSenderState(ctx, s.db, saslLogin, now)
	if err != nil {
		return MTAHookResponse{}, err
	}
	if !found || sender.Suspended || !sender.Ready {
		return rejectHook(550, "5.7.1", "Sender account is not eligible to submit mail"), nil
	}
	if from == nil || strings.TrimSpace(from.Address) == "" {
		return rejectHook(550, "5.7.1", "Sender address is required for authenticated submission"), nil
	}
	fromAddr := normalizeEmailAddress(from.Address)
	if fromAddr == "" {
		return rejectHook(550, "5.7.1", "Sender address is invalid"), nil
	}
	if resp, refused, err := s.checkSenderAddressOwned(ctx, sender.MailboxID, fromAddr, "Sender address"); err != nil || refused {
		return resp, err
	}
	if stage == "DATA" {
		headerSenders, problem := headerSenderAddresses(message)
		if problem != "" {
			return rejectHook(550, "5.7.1", problem), nil
		}
		for _, address := range headerSenders {
			if resp, refused, err := s.checkSenderAddressOwned(ctx, sender.MailboxID, address, "Message sender header"); err != nil || refused {
				return resp, err
			}
		}
	}
	if !sender.OutboundEnabled {
		return rejectHook(550, "5.7.1", "Outbound mail is temporarily paused for this mailbox"), nil
	}
	if stage == "MAIL" {
		return acceptHook(), nil
	}
	if len(recipients) == 0 {
		return rejectHook(550, "5.1.1", "Recipient required"), nil
	}

	externalCount := 0
	for _, rcpt := range recipients {
		addr := normalizeEmailAddress(rcpt.Address)
		if addr == "" {
			return rejectHook(550, "5.1.1", "Invalid recipient address"), nil
		}
		localRec, isLocal, err := s.lookupRecipientState(ctx, s.db, addr, now)
		if err != nil {
			return MTAHookResponse{}, err
		}
		if isLocal {
			if resp, blocked := checkRecipientAvailable(localRec, true); blocked {
				return resp, nil
			}
			if resp, blocked := s.checkRecipientEncryptionAndQuota(localRec, stage, msgSize, now); blocked {
				return resp, nil
			}
			continue
		}
		_, rcptDomain, hasAt := strings.Cut(addr, "@")
		if hasAt {
			hosted, err := s.IsHostedWKDPolicyDomain(ctx, rcptDomain)
			if err != nil {
				return MTAHookResponse{}, err
			}
			if hosted {
				return rejectHook(550, "5.1.1", "Recipient mailbox unavailable"), nil
			}
		}
		externalCount++
	}

	if externalCount == 0 {
		return acceptHook(), nil
	}
	if stage != "DATA" {
		return acceptHook(), nil
	}
	if externalCount > math.MaxInt32 {
		return rejectHook(550, "5.7.1", "Recipient count exceeds limit"), nil
	}

	return s.recordAndEnforceOutboundBurst(ctx, sender, externalCount)
}

func (s *Service) checkSenderAddressOwned(ctx context.Context, mailboxID, address, label string) (MTAHookResponse, bool, error) {
	var domain string
	err := s.db.QueryRowContext(ctx, `
		SELECT domain FROM sesame_mail_aliases
		WHERE mailbox_id = $1 AND active = TRUE AND lower(address) = $2
	`, mailboxID, address).Scan(&domain)
	if errors.Is(err, sql.ErrNoRows) {
		return rejectHook(550, "5.7.1", label+" is not owned by the authenticated mailbox"), true, nil
	}
	if err != nil {
		return MTAHookResponse{}, true, fmt.Errorf("verify %s: %w", strings.ToLower(label), err)
	}
	usable, err := s.aliasDomainUsable(ctx, s.db, mailboxID, domain)
	if err != nil {
		return MTAHookResponse{}, true, err
	}
	if !usable {
		return rejectHook(550, "5.7.1", "Sender domain is not verified or active"), true, nil
	}
	return MTAHookResponse{}, false, nil
}

const maxHeaderSenderAddresses = 16

func headerSenderAddresses(message *MTAHookMessage) ([]string, string) {
	if message == nil {
		return nil, "Message sender headers are missing"
	}
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{CharsetReader: keepEncodedName}}
	var addresses []string
	fromHeaders := 0
	for _, header := range message.Headers {
		name := strings.ToLower(strings.TrimSpace(header[0]))
		if name != "from" && name != "sender" {
			continue
		}
		if name == "from" {
			fromHeaders++
		}
		value := strings.NewReplacer("\r\n", "", "\n", "", "\r", "").Replace(header[1])
		list, err := parser.ParseList(strings.TrimSpace(value))
		if err != nil || len(list) == 0 {
			return nil, "Message sender header is invalid"
		}
		for _, entry := range list {
			address := normalizeEmailAddress(entry.Address)
			if address == "" {
				return nil, "Message sender header is invalid"
			}
			addresses = append(addresses, address)
		}
	}
	if fromHeaders == 0 {
		return nil, "Message From header is missing"
	}
	if fromHeaders > 1 || len(addresses) > maxHeaderSenderAddresses {
		return nil, "Message sender header is invalid"
	}
	return addresses, ""
}

func recentlySuspended(suspendedAt sql.NullTime, now time.Time) bool {
	return suspendedAt.Valid && now.Sub(suspendedAt.Time) < suspensionRetryWindow
}

func checkRecipientAvailable(rec recipientMailState, found bool) (MTAHookResponse, bool) {
	if found && rec.Ready && rec.SuspendedLately {
		return tempFailHook(451, "4.2.1", "Recipient mailbox unavailable, try again later"), true
	}
	if !found || rec.Suspended || !rec.Ready {
		return rejectHook(550, "5.1.1", "Recipient mailbox unavailable"), true
	}
	return MTAHookResponse{}, false
}

func (s *Service) checkRecipientEncryptionAndQuota(rec recipientMailState, stage string, msgSize int64, now time.Time) (MTAHookResponse, bool) {
	keyValid := rec.HasPGPKey && (rec.PGPExpiresAt == nil || rec.PGPExpiresAt.After(now))
	if !keyValid {
		if s.cfg.InboundMissingKeyAction == InboundActionReject {
			return rejectHook(550, "5.7.1", "Recipient has no active OpenPGP encryption key"), true
		}
		return tempFailHook(451, "4.7.1", "Recipient has no active OpenPGP encryption key"), true
	}
	if stage == "DATA" {
		if isOverQuota(rec.UsedBytes, rec.QuotaBytes, msgSize) {
			return rejectHook(552, "5.2.2", "Recipient mailbox quota exceeded"), true
		}
	}
	return MTAHookResponse{}, false
}

func isOverQuota(usedBytes, quotaBytes, deltaBytes int64) bool {
	if quotaBytes <= 0 || usedBytes < 0 || deltaBytes < 0 {
		return true
	}
	if usedBytes >= quotaBytes {
		return true
	}
	return deltaBytes > quotaBytes-usedBytes
}

func (s *Service) recordAndEnforceOutboundBurst(ctx context.Context, sender recipientMailState, externalCount int) (MTAHookResponse, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MTAHookResponse{}, fmt.Errorf("begin outbound burst check: %w", err)
	}
	defer tx.Rollback()

	if err := lockMailboxOwnerTx(ctx, tx, sender.MailboxID); err != nil {
		return MTAHookResponse{}, err
	}
	var row sendingRow
	err = tx.QueryRowContext(ctx, `SELECT `+sendingColumns+` FROM sesame_mail_mailboxes WHERE id = $1 FOR UPDATE`, sender.MailboxID).Scan(row.targets()...)
	if err != nil {
		return MTAHookResponse{}, fmt.Errorf("lock mailbox for outbound check: %w", err)
	}
	if !row.enabled {
		return rejectHook(550, "5.7.1", "Outbound mail is temporarily paused for this mailbox"), nil
	}

	now := s.now()
	account, err := s.loadAccountState(ctx, tx, sender.AccountID, now)
	if err != nil {
		return MTAHookResponse{}, err
	}
	if account.Suspended || !account.Ready {
		return rejectHook(550, "5.7.1", "Sender account is not eligible to submit mail"), nil
	}
	if !account.EmailVerified {
		return rejectHook(550, "5.7.1", "Verify your email address in Account before sending outside Sesame."), nil
	}
	pause, err := outgoingPause(ctx, tx, now)
	if err != nil {
		return MTAHookResponse{}, err
	}
	if pause != nil {
		return rejectHook(451, "4.7.1", "Sending outside Sesame is paused for everyone. Try again later."), nil
	}
	state, err := s.sending(ctx, tx, sender.MailboxID, account, row, now)
	if err != nil {
		return MTAHookResponse{}, err
	}

	delta := int64(externalCount)
	if burst := max(state.Usual.Hour, state.Limit.Hour); delta > burst {
		reason := "burst_rate_exceeded"
		limit := fmt.Sprintf("Your address tried to send one message to %d recipients outside Sesame. A message to more than %d pauses sending.", delta, burst)
		if state.EndsAt == nil {
			limit = fmt.Sprintf("Your address tried to send to more recipients than its limit of %d an hour or %d a day for an account of its age.", state.Usual.Hour, state.Usual.Day)
		}
		if err := s.pauseMailboxAndAlertTx(ctx, tx, sender.MailboxID, "critical", reason, "Outbound mail paused after a large recipient burst", limit, now); err != nil {
			return MTAHookResponse{}, err
		}
		if err := tx.Commit(); err != nil {
			return MTAHookResponse{}, fmt.Errorf("commit outbound burst pause: %w", err)
		}
		if burst > state.Limit.Hour {
			return rejectHook(550, "5.7.1", fmt.Sprintf("Sending paused. A message to more than %d external recipients pauses sending. Contact Support for review.", burst)), nil
		}
		return rejectHook(550, "5.7.1", fmt.Sprintf("Sending paused. This message exceeds the limit of %d external recipients in 60 minutes. Contact Support for review.", burst)), nil
	}
	if delta > state.Limit.Day-state.Sent.Day {
		return recipientLimitResponse(state.Limit.Day, "24 hours"), nil
	}
	if delta > state.Limit.Hour-state.Sent.Hour {
		return recipientLimitResponse(state.Limit.Hour, "60 minutes"), nil
	}

	eventID, err := randomID("ev")
	if err != nil {
		return MTAHookResponse{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_outbound_events (id, mailbox_id, event_type, recipient_count, occurred_at)
		VALUES ($1, $2, $3, $4, $5)
	`, eventID, sender.MailboxID, EventSent, externalCount, now); err != nil {
		return MTAHookResponse{}, fmt.Errorf("record outbound sent event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return MTAHookResponse{}, fmt.Errorf("commit outbound sent event: %w", err)
	}
	return acceptHook(), nil
}

func (s *Service) RecordDeliveryFeedback(ctx context.Context, input DeliveryFeedback) (FeedbackResult, error) {
	now := s.now()
	switch input.EventType {
	case EventBounceHard, EventBounceSoft, EventComplaint:
	default:
		return FeedbackResult{}, ErrInvalidInput
	}
	if input.RecipientCount <= 0 || input.RecipientCount > math.MaxInt32 {
		return FeedbackResult{}, ErrInvalidInput
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FeedbackResult{}, fmt.Errorf("begin delivery feedback: %w", err)
	}
	defer tx.Rollback()

	mailboxID, err := s.resolveMailboxIDTx(ctx, tx, input.MailboxID, input.Subject, input.Address)
	if err != nil {
		return FeedbackResult{}, err
	}

	if err := lockMailboxOwnerTx(ctx, tx, mailboxID); err != nil {
		return FeedbackResult{}, err
	}
	var currentlyEnabled bool
	var existingReason sql.NullString
	var resumedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT outbound_enabled, outbound_paused_reason, outbound_resumed_at
		FROM sesame_mail_mailboxes
		WHERE id = $1
		FOR UPDATE
	`, mailboxID).Scan(&currentlyEnabled, &existingReason, &resumedAt); err != nil {
		return FeedbackResult{}, fmt.Errorf("lock mailbox for feedback: %w", err)
	}

	eventID, err := randomID("ev")
	if err != nil {
		return FeedbackResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_outbound_events (id, mailbox_id, event_type, recipient_count, occurred_at)
		VALUES ($1, $2, $3, $4, $5)
	`, eventID, mailboxID, input.EventType, input.RecipientCount, now); err != nil {
		return FeedbackResult{}, fmt.Errorf("insert delivery feedback event: %w", err)
	}

	var sent24h, hardBounces24h, complaints24h int64
	if err := tx.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(recipient_count) FILTER (WHERE event_type = 'sent'), 0)::BIGINT,
			COALESCE(SUM(recipient_count) FILTER (WHERE event_type = 'bounce_hard'), 0)::BIGINT,
			COALESCE(SUM(recipient_count) FILTER (WHERE event_type = 'complaint'), 0)::BIGINT
		FROM sesame_mail_outbound_events
		WHERE mailbox_id = $1 AND occurred_at > $2
	`, mailboxID, windowStart(now, outboundFeedbackWindow, resumedAt)).Scan(&sent24h, &hardBounces24h, &complaints24h); err != nil {
		return FeedbackResult{}, fmt.Errorf("sum feedback window: %w", err)
	}

	pauseReason := ""
	alertMessage := ""
	limit := ""
	switch {
	case complaints24h >= complaintPauseThreshold:
		pauseReason = "complaint_threshold_exceeded"
		alertMessage = "Outbound mail paused after crossing 24h spam complaint threshold"
		limit = fmt.Sprintf("Recipients reported %d or more messages from your address as spam within 24 hours.", complaintPauseThreshold)
	case hardBounces24h >= hardBounceAbsoluteCeiling:
		pauseReason = "hard_bounce_threshold_exceeded"
		alertMessage = "Outbound mail paused after crossing 24h absolute hard-bounce ceiling"
		limit = fmt.Sprintf("%d or more messages from your address went to addresses that do not exist within 24 hours.", hardBounceAbsoluteCeiling)
	case hardBounceRatioExceeded(sent24h, hardBounces24h):
		pauseReason = "hard_bounce_threshold_exceeded"
		alertMessage = "Outbound mail paused after crossing 24h hard-bounce ratio threshold"
		limit = fmt.Sprintf("At least %d%% of the messages from your address within 24 hours went to addresses that do not exist.", hardBounceRatioPercent)
	}

	result := FeedbackResult{
		Recorded:       true,
		OutboundPaused: !currentlyEnabled,
	}
	if existingReason.Valid {
		result.PauseReason = existingReason.String
	}
	if pauseReason != "" && currentlyEnabled {
		if err := s.pauseMailboxAndAlertTx(ctx, tx, mailboxID, "critical", pauseReason, alertMessage, limit, now); err != nil {
			return FeedbackResult{}, err
		}
		result.OutboundPaused = true
		result.PauseReason = pauseReason
	}
	if err := tx.Commit(); err != nil {
		return FeedbackResult{}, fmt.Errorf("commit delivery feedback: %w", err)
	}
	return result, nil
}

func windowStart(now time.Time, window time.Duration, resumedAt sql.NullTime) time.Time {
	start := now.Add(-window)
	if resumedAt.Valid && resumedAt.Time.After(start) {
		return resumedAt.Time
	}
	return start
}

func hardBounceRatioExceeded(sent24h, hardBounces24h int64) bool {
	if sent24h < hardBounceRatioMinSent || hardBounces24h <= 0 {
		return false
	}
	if hardBounces24h > math.MaxInt64/100 {
		return true
	}
	if sent24h > math.MaxInt64/hardBounceRatioPercent {
		return false
	}
	return hardBounces24h*100 >= sent24h*hardBounceRatioPercent
}

func (s *Service) resolveMailboxIDTx(ctx context.Context, tx *sql.Tx, mailboxID, subject, address string) (string, error) {
	if id := strings.TrimSpace(mailboxID); id != "" {
		var found string
		err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_mail_mailboxes WHERE id = $1`, id).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return found, err
	}
	if sub := strings.TrimSpace(subject); sub != "" {
		var found string
		err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_mail_mailboxes WHERE oidc_sub = $1`, sub).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return found, err
	}
	if addr := normalizeEmailAddress(address); addr != "" {
		var found string
		err := tx.QueryRowContext(ctx, `
			SELECT mb.id
			FROM sesame_mail_aliases al
			JOIN sesame_mail_mailboxes mb ON mb.id = al.mailbox_id
			WHERE lower(al.address) = $1
			LIMIT 1
		`, addr).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return found, err
	}
	return "", ErrInvalidInput
}

func lockMailboxOwnerTx(ctx context.Context, tx *sql.Tx, mailboxID string) error {
	if _, err := tx.ExecContext(ctx, `
		SELECT id FROM sesame_accounts
		WHERE id = (SELECT account_id FROM sesame_mail_mailboxes WHERE id = $1)
		FOR KEY SHARE
	`, mailboxID); err != nil {
		return fmt.Errorf("lock account of mailbox: %w", err)
	}
	return nil
}

func (s *Service) pauseMailboxAndAlertTx(ctx context.Context, tx *sql.Tx, mailboxID, severity, code, message, limit string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_mail_mailboxes
		SET outbound_enabled = FALSE,
			outbound_paused_reason = $2,
			outbound_paused_at = $3,
			updated_at = $3
		WHERE id = $1
	`, mailboxID, code, now); err != nil {
		return fmt.Errorf("pause mailbox outbound: %w", err)
	}
	alertID, err := randomID("alrt")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_operator_alerts (id, mailbox_id, severity, code, message, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, alertID, mailboxID, severity, code, message, now); err != nil {
		return fmt.Errorf("insert operator alert: %w", err)
	}
	if s.pauseNotifier == nil {
		return nil
	}
	pause := AutomatedPause{Reason: code, Limit: limit}
	if err := tx.QueryRowContext(ctx, `
		SELECT a.id, COALESCE(a.email, '')
		FROM sesame_mail_mailboxes m
		JOIN sesame_accounts a ON a.id = m.account_id
		WHERE m.id = $1
	`, mailboxID).Scan(&pause.AccountID, s.text.ReadAddress(&pause.Email)); err != nil {
		return fmt.Errorf("load account for pause statement: %w", err)
	}
	if err := s.pauseNotifier(ctx, tx, pause); err != nil {
		return fmt.Errorf("queue pause statement of reasons: %w", err)
	}
	return nil
}

func (s *Service) ListOperatorAlerts(ctx context.Context, mailboxID string) ([]OperatorAlert, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, mailbox_id, severity, code, message, created_at, acknowledged_at
		FROM sesame_mail_operator_alerts
		WHERE mailbox_id = $1
		ORDER BY created_at DESC, id DESC
	`, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("list operator alerts: %w", err)
	}
	defer rows.Close()
	out := []OperatorAlert{}
	for rows.Next() {
		var a OperatorAlert
		var ack sql.NullTime
		if err := rows.Scan(&a.ID, &a.MailboxID, &a.Severity, &a.Code, &a.Message, &a.CreatedAt, &ack); err != nil {
			return nil, fmt.Errorf("scan operator alert: %w", err)
		}
		if ack.Valid {
			t := ack.Time.UTC()
			a.AcknowledgedAt = &t
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate operator alerts: %w", err)
	}
	return out, nil
}

func normalizeEmailAddress(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "<")
	trimmed = strings.TrimSuffix(trimmed, ">")
	trimmed = strings.ToLower(strings.TrimSpace(trimmed))
	at := strings.IndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 || strings.IndexByte(trimmed[at+1:], '@') >= 0 {
		return ""
	}
	return trimmed
}

func acceptHook() MTAHookResponse {
	return MTAHookResponse{Action: "accept"}
}

func rejectHook(status int, enhanced, message string) MTAHookResponse {
	return MTAHookResponse{
		Action: "reject",
		Response: &MTAHookSMTPResponse{
			Status:   status,
			Enhanced: enhanced,
			Message:  message,
		},
	}
}

func tempFailHook(status int, enhanced, message string) MTAHookResponse {
	return MTAHookResponse{
		Action: "reject",
		Response: &MTAHookSMTPResponse{
			Status:   status,
			Enhanced: enhanced,
			Message:  message,
		},
	}
}

func keepEncodedName(_ string, input io.Reader) (io.Reader, error) {
	return input, nil
}
