package maildir

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/pgpcheck"
)

const (
	appPasswordPrefix = "sm1_"
	txtVerifyPrefix   = "sesame-verify="
)

type Service struct {
	db             *sql.DB
	cfg            Config
	allowedDomains map[string]struct{}
	pauseNotifier  PauseNotifier
	text           *authkit.TextSealer
}

type AutomatedPause struct {
	AccountID string
	Email     string
	Reason    string
	Limit     string
}

type PauseNotifier func(ctx context.Context, tx *sql.Tx, pause AutomatedPause) error

func (s *Service) SetPauseNotifier(notifier PauseNotifier) {
	s.pauseNotifier = notifier
}

func (s *Service) UseTextSealer(sealer *authkit.TextSealer) {
	s.text = sealer
}

type accountState struct {
	EmailVerified      bool
	ID                 string
	Username           string
	Ready              bool
	Suspended          bool
	RecentlySuspended  bool
	SecurityGeneration int64
	PaidMail           bool
	MailInvited        bool
	CreatedAt          time.Time
}

func New(db *sql.DB, cfg Config) (*Service, error) {
	if db == nil {
		return nil, errors.New("database is required for mail directory")
	}
	if len(cfg.SubjectPepper) < 16 {
		return nil, errors.New("mail subject pepper must be at least 16 bytes")
	}
	if cfg.Names == nil {
		return nil, errors.New("mail directory needs name claims")
	}
	cfg.PrimaryDomain = normalizeDomain(cfg.PrimaryDomain)
	if cfg.PrimaryDomain == "" {
		cfg.PrimaryDomain = DefaultPrimaryDomain
	}
	if !isValidDomain(cfg.PrimaryDomain) {
		return nil, ErrInvalidDomain
	}
	if strings.TrimSpace(cfg.OIDCClientID) == "" {
		cfg.OIDCClientID = DefaultOIDCClientID
	}
	if cfg.SendingLimits == (SendingLimits{}) {
		cfg.SendingLimits = DefaultSendingLimits()
	}
	if err := cfg.SendingLimits.validate(); err != nil {
		return nil, err
	}
	if cfg.FreeQuotaBytes <= 0 {
		cfg.FreeQuotaBytes = DefaultFreeQuotaBytes
	}
	if cfg.PaidQuotaBytes <= 0 {
		cfg.PaidQuotaBytes = DefaultPaidQuotaBytes
	}
	if cfg.MaxAliasesFree <= 0 {
		cfg.MaxAliasesFree = DefaultMaxAliasesFree
	}
	if cfg.MaxAliasesPaid <= 0 {
		cfg.MaxAliasesPaid = DefaultMaxAliasesPaid
	}
	if cfg.MaxCustomDomains <= 0 {
		cfg.MaxCustomDomains = DefaultMaxCustomDomain
	}
	if cfg.MaxAppPasswords <= 0 {
		cfg.MaxAppPasswords = DefaultMaxAppPasswords
	}
	if cfg.PendingDomainTTL <= 0 {
		cfg.PendingDomainTTL = DefaultPendingDomain
	}
	switch strings.ToLower(strings.TrimSpace(cfg.InboundMissingKeyAction)) {
	case "", InboundActionTempFail:
		cfg.InboundMissingKeyAction = InboundActionTempFail
	case InboundActionReject:
		cfg.InboundMissingKeyAction = InboundActionReject
	default:
		return nil, errors.New("inbound missing key action must be tempfail or reject")
	}
	if cfg.DNSResolver == nil {
		cfg.DNSResolver = netDNSResolver{}
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	allowed := map[string]struct{}{
		cfg.PrimaryDomain: {},
	}
	for _, raw := range cfg.AllowedDomains {
		d := normalizeDomain(raw)
		if d == "" {
			continue
		}
		if !isValidDomain(d) {
			return nil, ErrInvalidDomain
		}
		allowed[d] = struct{}{}
	}
	pepperCopy := append([]byte(nil), cfg.SubjectPepper...)
	cfg.SubjectPepper = pepperCopy
	return &Service{
		db:             db,
		cfg:            cfg,
		allowedDomains: allowed,
	}, nil
}

func (s *Service) PrimaryDomain() string {
	return s.cfg.PrimaryDomain
}

func (s *Service) OIDCClientID() string {
	return s.cfg.OIDCClientID
}

func (s *Service) now() time.Time {
	return s.cfg.Now().UTC()
}

func (s *Service) SystemDomains() []string {
	domains := make([]string, 0, len(s.allowedDomains))
	for domain := range s.allowedDomains {
		domains = append(domains, domain)
	}
	return domains
}

func (s *Service) isSystemDomain(domain string) bool {
	_, ok := s.allowedDomains[normalizeDomain(domain)]
	return ok
}

func (s *Service) isSystemDomainOrSubdomain(domain string) bool {
	d := normalizeDomain(domain)
	if _, ok := s.allowedDomains[d]; ok {
		return true
	}
	for allowed := range s.allowedDomains {
		if strings.HasSuffix(d, "."+allowed) {
			return true
		}
	}
	return false
}

func (s *Service) IsHostedWKDPolicyDomain(ctx context.Context, rawDomain string) (bool, error) {
	domain := normalizeDomain(rawDomain)
	if !isValidDomain(domain) {
		return false, nil
	}
	if s.isSystemDomain(domain) {
		return true, nil
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_mail_custom_domains
			WHERE domain = $1 AND status = 'verified'
		)
	`, domain).Scan(&exists); err != nil {
		return false, fmt.Errorf("check hosted wkd domain: %w", err)
	}
	return exists, nil
}

func (s *Service) aliasDomainUsable(ctx context.Context, q queryRower, mailboxID, domain string) (bool, error) {
	if s.isSystemDomain(domain) {
		return true, nil
	}
	var verified bool
	if err := q.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_mail_custom_domains
			WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
		)
	`, mailboxID, domain).Scan(&verified); err != nil {
		return false, fmt.Errorf("verify alias custom domain: %w", err)
	}
	return verified, nil
}

func (s *Service) quotaForPlan(paid bool) int64 {
	if paid {
		return s.cfg.PaidQuotaBytes
	}
	return s.cfg.FreeQuotaBytes
}

func (s *Service) maxAliasesForPlan(paid bool) int {
	if paid {
		return s.cfg.MaxAliasesPaid
	}
	return s.cfg.MaxAliasesFree
}

func planTierString(paid bool) string {
	if paid {
		return PlanTierPaid
	}
	return PlanTierFree
}

func (s *Service) loadAccountState(ctx context.Context, q queryRower, accountID string, now time.Time) (accountState, error) {
	var state accountState
	var suspendedAt sql.NullTime
	err := q.QueryRowContext(ctx, `
		SELECT
			a.id,
			COALESCE(a.username, ''),
			a.ready,
			a.mail_invited,
			a.email_verified_at IS NOT NULL,
			a.suspended_at,
			a.security_generation,
			a.created_at,
			EXISTS (
				SELECT 1 FROM sesame_licences l
				WHERE l.account_id = a.id
					AND l.product = $2
					AND (
						(l.status = 'active' AND (l.expires_at IS NULL OR l.expires_at > $3))
						OR (l.status = 'grace_period' AND l.grace_ends_at IS NOT NULL AND l.grace_ends_at > $3)
					)
			)
		FROM sesame_accounts a
		WHERE a.id = $1
	`, accountID, accounts.MailProduct, now).Scan(
		&state.ID,
		&state.Username,
		&state.Ready,
		&state.MailInvited,
		&state.EmailVerified,
		&suspendedAt,
		&state.SecurityGeneration,
		&state.CreatedAt,
		&state.PaidMail,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return accountState{}, ErrNotFound
	}
	if err != nil {
		return accountState{}, fmt.Errorf("load account mail state: %w", err)
	}
	state.Suspended = suspendedAt.Valid
	state.RecentlySuspended = recentlySuspended(suspendedAt, now)
	return state, nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type querier interface {
	queryRower
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *Service) ActivateMailbox(ctx context.Context, accountID, desiredLocalPart string) (Mailbox, bool, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return Mailbox{}, false, err
	}
	if state.Suspended {
		return Mailbox{}, false, ErrAccountSuspended
	}
	if !state.Ready {
		return Mailbox{}, false, ErrEmailUnverified
	}
	existing, err := s.GetMailbox(ctx, accountID)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Mailbox{}, false, err
	}

	if state.Username == "" {
		return Mailbox{}, false, ErrUsernameRequired
	}
	localPart, err := normalizeAndValidateLocalPart(state.Username)
	if err != nil {
		return Mailbox{}, false, err
	}
	if requested := strings.TrimSpace(desiredLocalPart); requested != "" {
		if normalized, err := normalizeAndValidateLocalPart(requested); err != nil || normalized != localPart {
			return Mailbox{}, false, ErrMailboxNameMismatch
		}
	}
	domain := s.cfg.PrimaryDomain
	address := localPart + "@" + domain
	wkdHash := pgpcheck.WKDHash(localPart)
	oidcSub := oidcprovider.PairwiseSubject(s.cfg.SubjectPepper, s.cfg.OIDCClientID, accountID)
	quota := s.quotaForPlan(state.PaidMail)

	mailboxID, err := randomID("mb")
	if err != nil {
		return Mailbox{}, false, err
	}
	aliasID, err := randomID("al")
	if err != nil {
		return Mailbox{}, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Mailbox{}, false, fmt.Errorf("begin activate mailbox: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (
			id, account_id, oidc_sub, primary_address, mail_shard, quota_bytes, used_bytes, outbound_enabled, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, 0, TRUE, $7, $7)
	`, mailboxID, accountID, oidcSub, address, DefaultMailShard, quota, now)
	if err != nil {
		if isUniqueViolation(err) {
			_ = tx.Rollback()
			if raced, getErr := s.GetMailbox(ctx, accountID); getErr == nil {
				return raced, false, nil
			}
			return Mailbox{}, false, ErrConflict
		}
		return Mailbox{}, false, fmt.Errorf("insert mailbox: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_aliases (
			id, mailbox_id, address, local_part, domain, wkd_hash, active, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, TRUE, $7)
	`, aliasID, mailboxID, address, localPart, domain, wkdHash, now)
	if err != nil {
		if isUniqueViolation(err) {
			return Mailbox{}, false, ErrConflict
		}
		return Mailbox{}, false, fmt.Errorf("insert primary alias: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Mailbox{}, false, fmt.Errorf("commit activate mailbox: %w", err)
	}
	mb, err := s.GetMailbox(ctx, accountID)
	if err != nil {
		return Mailbox{}, false, err
	}
	return mb, true, nil
}

func (s *Service) GetMailbox(ctx context.Context, accountID string) (Mailbox, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return Mailbox{}, err
	}
	if state.Suspended {
		return Mailbox{}, ErrAccountSuspended
	}
	mb, err := s.loadMailboxByAccountID(ctx, s.db, accountID, state)
	if errors.Is(err, ErrNotFound) && !state.MailInvited {
		return Mailbox{}, ErrInvitationRequired
	}
	if err != nil {
		return Mailbox{}, err
	}
	return mb, nil
}

func (s *Service) loadMailboxByAccountID(ctx context.Context, q querier, accountID string, state accountState) (Mailbox, error) {
	var mb Mailbox
	var fp, pausedReason sql.NullString
	var keyUploaded, keyExpires, pausedAt sql.NullTime
	err := q.QueryRowContext(ctx, `
		SELECT
			id, account_id, oidc_sub, primary_address, mail_shard,
			pgp_fingerprint, pgp_key_uploaded_at, pgp_expires_at,
			quota_bytes, used_bytes, outbound_enabled, outbound_paused_reason, outbound_paused_at,
			created_at, updated_at
		FROM sesame_mail_mailboxes
		WHERE account_id = $1
	`, accountID).Scan(
		&mb.ID, &mb.AccountID, &mb.OIDCSub, &mb.PrimaryAddress, &mb.MailShard,
		&fp, &keyUploaded, &keyExpires,
		&mb.QuotaBytes, &mb.UsedBytes, &mb.OutboundEnabled, &pausedReason, &pausedAt,
		&mb.CreatedAt, &mb.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	if err != nil {
		return Mailbox{}, fmt.Errorf("load mailbox: %w", err)
	}
	mb.PlanTier = planTierString(state.PaidMail)
	mb.Ready = state.Ready
	mb.QuotaBytes = s.quotaForPlan(state.PaidMail)
	if fp.Valid {
		mb.PGPFingerprint = fp.String
	}
	if keyUploaded.Valid {
		t := keyUploaded.Time.UTC()
		mb.PGPKeyUploadedAt = &t
	}
	if keyExpires.Valid {
		t := keyExpires.Time.UTC()
		mb.PGPExpiresAt = &t
	}
	if pausedReason.Valid {
		mb.OutboundPausedReason = pausedReason.String
	}
	if pausedAt.Valid {
		t := pausedAt.Time.UTC()
		mb.OutboundPausedAt = &t
	}
	aliases, err := s.listAliasesForMailbox(ctx, q, mb.ID, mb.PrimaryAddress)
	if err != nil {
		return Mailbox{}, err
	}
	mb.Aliases = aliases
	domains, err := s.listDomainsForMailbox(ctx, q, mb.ID)
	if err != nil {
		return Mailbox{}, err
	}
	mb.CustomDomains = domains
	return mb, nil
}

func (s *Service) listAliasesForMailbox(ctx context.Context, q querier, mailboxID, primaryAddress string) ([]Alias, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, address, local_part, domain, wkd_hash, active, created_at
		FROM sesame_mail_aliases
		WHERE mailbox_id = $1
		ORDER BY created_at ASC, id ASC
	`, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}
	defer rows.Close()
	aliases := []Alias{}
	for rows.Next() {
		var a Alias
		if err := rows.Scan(&a.ID, &a.Address, &a.LocalPart, &a.Domain, &a.WKDHash, &a.Active, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan alias: %w", err)
		}
		a.Primary = a.Address == primaryAddress
		aliases = append(aliases, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate aliases: %w", err)
	}
	return aliases, nil
}

func (s *Service) listDomainsForMailbox(ctx context.Context, q querier, mailboxID string) ([]CustomDomain, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, domain, verification_token, dkim_selector, dkim_public_key, status, verified_at, expires_at, created_at, updated_at
		FROM sesame_mail_custom_domains
		WHERE mailbox_id = $1
		ORDER BY created_at ASC, id ASC
	`, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("list custom domains: %w", err)
	}
	defer rows.Close()
	domains := []CustomDomain{}
	for rows.Next() {
		var d CustomDomain
		var dkimPub sql.NullString
		var verifiedAt sql.NullTime
		if err := rows.Scan(&d.ID, &d.Domain, &d.VerificationToken, &d.DKIMSelector, &dkimPub, &d.Status, &verifiedAt, &d.ExpiresAt, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan custom domain: %w", err)
		}
		if dkimPub.Valid {
			d.DKIMPublicKey = dkimPub.String
		}
		if verifiedAt.Valid {
			t := verifiedAt.Time.UTC()
			d.VerifiedAt = &t
		}
		d.TXTHost = "_sesame-verify." + d.Domain
		d.TXTValue = txtVerifyPrefix + d.VerificationToken
		domains = append(domains, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate custom domains: %w", err)
	}
	return domains, nil
}

func (s *Service) RegisterPublicKey(ctx context.Context, accountID, armored string) (Mailbox, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return Mailbox{}, err
	}
	if state.Suspended {
		return Mailbox{}, ErrAccountSuspended
	}
	if !state.Ready {
		return Mailbox{}, ErrEmailUnverified
	}
	validated, err := pgpcheck.ValidatePublicKey(armored, now)
	if err != nil {
		return Mailbox{}, err
	}
	var expires sql.NullTime
	if validated.ExpiresAt != nil {
		expires = sql.NullTime{Time: validated.ExpiresAt.UTC(), Valid: true}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Mailbox{}, fmt.Errorf("begin public key: %w", err)
	}
	defer tx.Rollback()
	var mailboxID string
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_mail_mailboxes
		SET pgp_fingerprint = $2,
			pgp_public_key_armor = $3,
			pgp_public_key_binary = $4,
			pgp_key_uploaded_at = $5,
			pgp_expires_at = $6,
			updated_at = $5
		WHERE account_id = $1
		RETURNING id
	`, accountID, validated.Fingerprint, validated.Armor, validated.Binary, now, expires).Scan(&mailboxID)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	if err != nil {
		return Mailbox{}, fmt.Errorf("store public key: %w", err)
	}
	if err := dropOtherKeyBackup(ctx, tx, mailboxID, validated.Fingerprint, now); err != nil {
		return Mailbox{}, err
	}
	if err := tx.Commit(); err != nil {
		return Mailbox{}, fmt.Errorf("commit public key: %w", err)
	}
	return s.GetMailbox(ctx, accountID)
}

func (s *Service) ClaimAlias(ctx context.Context, accountID, rawLocalPart, rawDomain string) (Alias, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return Alias{}, err
	}
	if state.Suspended {
		return Alias{}, ErrAccountSuspended
	}
	if !state.Ready {
		return Alias{}, ErrEmailUnverified
	}
	localPart, err := normalizeAndValidateLocalPart(rawLocalPart)
	if err != nil {
		return Alias{}, err
	}
	domain := normalizeDomain(rawDomain)
	if domain == "" {
		domain = s.cfg.PrimaryDomain
	}
	if !isValidDomain(domain) {
		return Alias{}, ErrInvalidDomain
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Alias{}, fmt.Errorf("begin claim alias: %w", err)
	}
	defer tx.Rollback()

	var mailboxID, primaryAddress string
	err = tx.QueryRowContext(ctx, `
		SELECT id, primary_address
		FROM sesame_mail_mailboxes
		WHERE account_id = $1
		FOR UPDATE
	`, accountID).Scan(&mailboxID, &primaryAddress)
	if errors.Is(err, sql.ErrNoRows) {
		return Alias{}, ErrNotFound
	}
	if err != nil {
		return Alias{}, fmt.Errorf("lock mailbox for alias claim: %w", err)
	}

	if !s.isSystemDomain(domain) {
		if !state.PaidMail {
			return Alias{}, ErrPaidPlanRequired
		}
		var verified bool
		err = tx.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM sesame_mail_custom_domains
				WHERE mailbox_id = $1 AND domain = $2 AND status = 'verified'
			)
		`, mailboxID, domain).Scan(&verified)
		if err != nil {
			return Alias{}, fmt.Errorf("check verified custom domain: %w", err)
		}
		if !verified {
			return Alias{}, ErrInvalidDomain
		}
	}

	var activeCount, totalCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE active = TRUE),
			COUNT(*)
		FROM sesame_mail_aliases
		WHERE mailbox_id = $1
	`, mailboxID).Scan(&activeCount, &totalCount); err != nil {
		return Alias{}, fmt.Errorf("count aliases: %w", err)
	}
	maxAliases := s.maxAliasesForPlan(state.PaidMail)
	if activeCount >= maxAliases || totalCount >= maxAliases*3 {
		return Alias{}, ErrLimitReached
	}

	aliasID, err := randomID("al")
	if err != nil {
		return Alias{}, err
	}
	address := localPart + "@" + domain
	wkdHash := pgpcheck.WKDHash(localPart)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_aliases (
			id, mailbox_id, address, local_part, domain, wkd_hash, active, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, TRUE, $7)
	`, aliasID, mailboxID, address, localPart, domain, wkdHash, now)
	if err != nil {
		if isUniqueViolation(err) {
			return Alias{}, ErrConflict
		}
		return Alias{}, fmt.Errorf("insert alias: %w", err)
	}
	if s.isSystemDomain(domain) {
		if err := s.claimName(ctx, tx, localPart, now); err != nil {
			return Alias{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Alias{}, fmt.Errorf("commit claim alias: %w", err)
	}
	return Alias{
		ID:        aliasID,
		Address:   address,
		LocalPart: localPart,
		Domain:    domain,
		WKDHash:   wkdHash,
		Active:    true,
		Primary:   address == primaryAddress,
		CreatedAt: now,
	}, nil
}

func (s *Service) DisableAlias(ctx context.Context, accountID, aliasID string) error {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return err
	}
	if state.Suspended {
		return ErrAccountSuspended
	}
	if strings.TrimSpace(aliasID) == "" {
		return ErrNotFound
	}
	var active bool
	var address, primaryAddress string
	err = s.db.QueryRowContext(ctx, `
		SELECT al.active, al.address, mb.primary_address
		FROM sesame_mail_aliases al
		JOIN sesame_mail_mailboxes mb ON mb.id = al.mailbox_id
		WHERE al.id = $1 AND mb.account_id = $2
	`, aliasID, accountID).Scan(&active, &address, &primaryAddress)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup alias to disable: %w", err)
	}
	if address == primaryAddress {
		return ErrInvalidInput
	}
	if !active {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE sesame_mail_aliases al
		SET active = FALSE
		FROM sesame_mail_mailboxes mb
		WHERE al.mailbox_id = mb.id AND al.id = $1 AND mb.account_id = $2
	`, aliasID, accountID)
	if err != nil {
		return fmt.Errorf("disable alias: %w", err)
	}
	return nil
}

func (s *Service) ClaimCustomDomain(ctx context.Context, accountID, rawDomain string) (CustomDomain, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return CustomDomain{}, err
	}
	if state.Suspended {
		return CustomDomain{}, ErrAccountSuspended
	}
	if !state.Ready {
		return CustomDomain{}, ErrEmailUnverified
	}
	if !state.PaidMail {
		return CustomDomain{}, ErrPaidPlanRequired
	}
	domain := normalizeDomain(rawDomain)
	if !isValidCustomDomain(domain) || s.isSystemDomainOrSubdomain(domain) {
		return CustomDomain{}, ErrInvalidDomain
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CustomDomain{}, fmt.Errorf("begin claim custom domain: %w", err)
	}
	defer tx.Rollback()

	var suspended bool
	err = tx.QueryRowContext(ctx, `SELECT suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1 FOR SHARE`, accountID).Scan(&suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return CustomDomain{}, ErrNotFound
	}
	if err != nil {
		return CustomDomain{}, fmt.Errorf("lock account for custom domain: %w", err)
	}
	if suspended {
		return CustomDomain{}, ErrAccountSuspended
	}

	var mailboxID string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE
	`, accountID).Scan(&mailboxID)
	if errors.Is(err, sql.ErrNoRows) {
		return CustomDomain{}, ErrNotFound
	}
	if err != nil {
		return CustomDomain{}, fmt.Errorf("lock mailbox for custom domain: %w", err)
	}

	var blockedByOther bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_mail_custom_domains
			WHERE domain = $1 AND status IN ('verified', 'suspended') AND mailbox_id <> $2
		)
	`, domain, mailboxID).Scan(&blockedByOther); err != nil {
		return CustomDomain{}, fmt.Errorf("check custom domain ownership: %w", err)
	}
	if blockedByOther {
		return CustomDomain{}, ErrConflict
	}

	var existingID, existingToken, existingSelector, existingStatus string
	var existingDKIM sql.NullString
	var existingVerified sql.NullTime
	var existingExpires, existingCreated, existingUpdated time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT id, verification_token, dkim_selector, dkim_public_key, status, verified_at, expires_at, created_at, updated_at
		FROM sesame_mail_custom_domains
		WHERE mailbox_id = $1 AND domain = $2
		FOR UPDATE
	`, mailboxID, domain).Scan(&existingID, &existingToken, &existingSelector, &existingDKIM, &existingStatus, &existingVerified, &existingExpires, &existingCreated, &existingUpdated)
	if err == nil {
		if existingStatus == DomainStatusSuspended {
			return CustomDomain{}, ErrConflict
		}
		outExpires := existingExpires
		outUpdated := existingUpdated
		if existingStatus == DomainStatusPendingDNS {
			if !existingExpires.After(now) {
				var count int
				if err := tx.QueryRowContext(ctx, `
					SELECT COUNT(*) FROM sesame_mail_custom_domains
					WHERE mailbox_id = $1 AND (status <> 'pending_dns' OR expires_at > $2)
				`, mailboxID, now).Scan(&count); err != nil {
					return CustomDomain{}, fmt.Errorf("count custom domains: %w", err)
				}
				if count >= s.cfg.MaxCustomDomains {
					return CustomDomain{}, ErrLimitReached
				}
			}
			outExpires = now.Add(s.cfg.PendingDomainTTL)
			outUpdated = now
			res, err := tx.ExecContext(ctx, `
				UPDATE sesame_mail_custom_domains
				SET expires_at = $2, updated_at = $3
				WHERE id = $1 AND status = 'pending_dns'
			`, existingID, outExpires, outUpdated)
			if err != nil {
				return CustomDomain{}, fmt.Errorf("refresh pending custom domain: %w", err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return CustomDomain{}, fmt.Errorf("refresh pending custom domain rows affected: %w", err)
			}
			if affected != 1 {
				return CustomDomain{}, ErrConflict
			}
		}
		if err := tx.Commit(); err != nil {
			return CustomDomain{}, fmt.Errorf("commit existing custom domain: %w", err)
		}
		out := CustomDomain{
			ID:                existingID,
			Domain:            domain,
			VerificationToken: existingToken,
			TXTHost:           "_sesame-verify." + domain,
			TXTValue:          txtVerifyPrefix + existingToken,
			DKIMSelector:      existingSelector,
			Status:            existingStatus,
			ExpiresAt:         outExpires,
			CreatedAt:         existingCreated,
			UpdatedAt:         outUpdated,
		}
		if existingDKIM.Valid {
			out.DKIMPublicKey = existingDKIM.String
		}
		if existingVerified.Valid {
			t := existingVerified.Time.UTC()
			out.VerifiedAt = &t
		}
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CustomDomain{}, fmt.Errorf("lookup existing custom domain: %w", err)
	}

	var count int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sesame_mail_custom_domains
		WHERE mailbox_id = $1 AND (status <> 'pending_dns' OR expires_at > $2)
	`, mailboxID, now).Scan(&count); err != nil {
		return CustomDomain{}, fmt.Errorf("count custom domains: %w", err)
	}
	if count >= s.cfg.MaxCustomDomains {
		return CustomDomain{}, ErrLimitReached
	}

	domainID, err := randomID("cd")
	if err != nil {
		return CustomDomain{}, err
	}
	token, err := randomHex(24)
	if err != nil {
		return CustomDomain{}, err
	}
	expiresAt := now.Add(s.cfg.PendingDomainTTL)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_custom_domains (
			id, mailbox_id, domain, verification_token, dkim_selector, status, expires_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
	`, domainID, mailboxID, domain, token, DefaultDKIMSelector, DomainStatusPendingDNS, expiresAt, now)
	if err != nil {
		if isUniqueViolation(err) {
			return CustomDomain{}, ErrConflict
		}
		return CustomDomain{}, fmt.Errorf("insert custom domain: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CustomDomain{}, fmt.Errorf("commit claim custom domain: %w", err)
	}
	return CustomDomain{
		ID:                domainID,
		Domain:            domain,
		VerificationToken: token,
		TXTHost:           "_sesame-verify." + domain,
		TXTValue:          txtVerifyPrefix + token,
		DKIMSelector:      DefaultDKIMSelector,
		Status:            DomainStatusPendingDNS,
		ExpiresAt:         expiresAt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}, nil
}

func (s *Service) VerifyCustomDomain(ctx context.Context, accountID, domainID string) (CustomDomain, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return CustomDomain{}, err
	}
	if state.Suspended {
		return CustomDomain{}, ErrAccountSuspended
	}
	if !state.Ready {
		return CustomDomain{}, ErrEmailUnverified
	}
	if !state.PaidMail {
		return CustomDomain{}, ErrPaidPlanRequired
	}
	var rec CustomDomain
	var mailboxID string
	var dkimPub sql.NullString
	var verifiedAt sql.NullTime
	err = s.db.QueryRowContext(ctx, `
		SELECT cd.id, cd.mailbox_id, cd.domain, cd.verification_token, cd.dkim_selector, cd.dkim_public_key, cd.status, cd.verified_at, cd.expires_at, cd.created_at, cd.updated_at
		FROM sesame_mail_custom_domains cd
		JOIN sesame_mail_mailboxes mb ON mb.id = cd.mailbox_id
		WHERE cd.id = $1 AND mb.account_id = $2
	`, domainID, accountID).Scan(
		&rec.ID, &mailboxID, &rec.Domain, &rec.VerificationToken, &rec.DKIMSelector,
		&dkimPub, &rec.Status, &verifiedAt, &rec.ExpiresAt, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CustomDomain{}, ErrNotFound
	}
	if err != nil {
		return CustomDomain{}, fmt.Errorf("load custom domain: %w", err)
	}
	if dkimPub.Valid {
		rec.DKIMPublicKey = dkimPub.String
	}
	rec.TXTHost = "_sesame-verify." + rec.Domain
	rec.TXTValue = txtVerifyPrefix + rec.VerificationToken
	if rec.Status == DomainStatusVerified {
		if verifiedAt.Valid {
			t := verifiedAt.Time.UTC()
			rec.VerifiedAt = &t
		}
		return rec, nil
	}
	if rec.Status != DomainStatusPendingDNS || !rec.ExpiresAt.After(now) {
		return CustomDomain{}, ErrInvalidInput
	}

	matched, err := s.checkDNSTXT(ctx, rec.TXTHost, rec.Domain, rec.TXTValue)
	if err != nil {
		return CustomDomain{}, err
	}
	if !matched {
		return CustomDomain{}, ErrDNSVerificationFailed
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CustomDomain{}, fmt.Errorf("begin verify custom domain: %w", err)
	}
	defer tx.Rollback()

	var suspended, ready bool
	err = tx.QueryRowContext(ctx, `
		SELECT suspended_at IS NOT NULL, ready
		FROM sesame_accounts
		WHERE id = $1
		FOR SHARE
	`, accountID).Scan(&suspended, &ready)
	if errors.Is(err, sql.ErrNoRows) {
		return CustomDomain{}, ErrNotFound
	}
	if err != nil {
		return CustomDomain{}, fmt.Errorf("recheck account for verify custom domain: %w", err)
	}
	if suspended {
		return CustomDomain{}, ErrAccountSuspended
	}
	if !ready {
		return CustomDomain{}, ErrEmailUnverified
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE sesame_mail_custom_domains
		SET status = 'verified', verified_at = $2, updated_at = $2
		WHERE id = $1 AND mailbox_id = $3 AND status = 'pending_dns' AND expires_at > $2
	`, rec.ID, now, mailboxID)
	if err != nil {
		if isUniqueViolation(err) {
			return CustomDomain{}, ErrConflict
		}
		return CustomDomain{}, fmt.Errorf("mark custom domain verified: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return CustomDomain{}, fmt.Errorf("verify custom domain rows affected: %w", err)
	}
	if affected != 1 {
		return CustomDomain{}, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM sesame_mail_custom_domains
		WHERE domain = $1 AND mailbox_id <> $2 AND status = 'pending_dns'
	`, rec.Domain, mailboxID); err != nil {
		return CustomDomain{}, fmt.Errorf("clean competing pending custom domains: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CustomDomain{}, fmt.Errorf("commit verify custom domain: %w", err)
	}
	rec.Status = DomainStatusVerified
	rec.VerifiedAt = &now
	rec.UpdatedAt = now
	return rec, nil
}

func (s *Service) checkDNSTXT(ctx context.Context, primaryHost, fallbackHost, expectedValue string) (bool, error) {
	records, err := s.cfg.DNSResolver.LookupTXT(ctx, primaryHost)
	if err == nil {
		for _, entry := range records {
			if strings.TrimSpace(entry) == expectedValue {
				return true, nil
			}
		}
	}
	fallbackRecords, fallbackErr := s.cfg.DNSResolver.LookupTXT(ctx, fallbackHost)
	if fallbackErr == nil {
		for _, entry := range fallbackRecords {
			if strings.TrimSpace(entry) == expectedValue {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Service) DeleteCustomDomain(ctx context.Context, accountID, domainID string) error {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return err
	}
	if state.Suspended {
		return ErrAccountSuspended
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete custom domain: %w", err)
	}
	defer tx.Rollback()

	var mailboxID, domain, status string
	err = tx.QueryRowContext(ctx, `
		SELECT cd.mailbox_id, cd.domain, cd.status
		FROM sesame_mail_custom_domains cd
		JOIN sesame_mail_mailboxes mb ON mb.id = cd.mailbox_id
		WHERE cd.id = $1 AND mb.account_id = $2
		FOR UPDATE
	`, domainID, accountID).Scan(&mailboxID, &domain, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup custom domain for delete: %w", err)
	}
	if status == DomainStatusSuspended {
		return ErrConflict
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_mail_aliases
		SET active = FALSE
		WHERE mailbox_id = $1 AND domain = $2
	`, mailboxID, domain); err != nil {
		return fmt.Errorf("deactivate custom domain aliases: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM sesame_mail_custom_domains
		WHERE id = $1 AND mailbox_id = $2
	`, domainID, mailboxID); err != nil {
		return fmt.Errorf("delete custom domain: %w", err)
	}
	return tx.Commit()
}

func (s *Service) CreateAppPassword(ctx context.Context, accountID string, expectedGeneration int64, rawLabel string) (CreatedAppPassword, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return CreatedAppPassword{}, err
	}
	if state.Suspended {
		return CreatedAppPassword{}, ErrAccountSuspended
	}
	if !state.Ready {
		return CreatedAppPassword{}, ErrEmailUnverified
	}
	label := strings.TrimSpace(rawLabel)
	if len(label) < 1 || len(label) > 80 || !utf8.ValidString(label) || strings.ContainsAny(label, "\r\n\x00") {
		return CreatedAppPassword{}, ErrInvalidLabel
	}

	passwordID, err := randomID("ap")
	if err != nil {
		return CreatedAppPassword{}, err
	}
	secretPart, err := randomBase64URL(24)
	if err != nil {
		return CreatedAppPassword{}, err
	}
	fullSecret := appPasswordPrefix + passwordID + "_" + secretPart
	secretHash, err := accounts.HashPasswordContext(ctx, fullSecret)
	if err != nil {
		return CreatedAppPassword{}, fmt.Errorf("hash app password: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CreatedAppPassword{}, fmt.Errorf("begin create app password: %w", err)
	}
	defer tx.Rollback()

	var suspended, ready bool
	var currentGen int64
	err = tx.QueryRowContext(ctx, `
		SELECT suspended_at IS NOT NULL, ready, security_generation
		FROM sesame_accounts
		WHERE id = $1
		FOR SHARE
	`, accountID).Scan(&suspended, &ready, &currentGen)
	if errors.Is(err, sql.ErrNoRows) {
		return CreatedAppPassword{}, ErrNotFound
	}
	if err != nil {
		return CreatedAppPassword{}, fmt.Errorf("lock account for app password: %w", err)
	}
	if suspended {
		return CreatedAppPassword{}, ErrAccountSuspended
	}
	if !ready {
		return CreatedAppPassword{}, ErrEmailUnverified
	}
	if currentGen != expectedGeneration {
		return CreatedAppPassword{}, ErrAccountChanged
	}

	var mailboxID string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE
	`, accountID).Scan(&mailboxID)
	if errors.Is(err, sql.ErrNoRows) {
		return CreatedAppPassword{}, ErrNotFound
	}
	if err != nil {
		return CreatedAppPassword{}, fmt.Errorf("lock mailbox for app password: %w", err)
	}

	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sesame_mail_app_passwords
		WHERE account_id = $1 AND revoked_at IS NULL AND security_generation = $2
	`, accountID, currentGen).Scan(&activeCount); err != nil {
		return CreatedAppPassword{}, fmt.Errorf("count app passwords: %w", err)
	}
	if activeCount >= s.cfg.MaxAppPasswords {
		return CreatedAppPassword{}, ErrLimitReached
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_app_passwords (
			id, account_id, label, secret_hash, security_generation, created_at
		) VALUES ($1, $2, $3, $4, $5, $6)
	`, passwordID, accountID, label, secretHash, currentGen, now)
	if err != nil {
		return CreatedAppPassword{}, fmt.Errorf("insert app password: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CreatedAppPassword{}, fmt.Errorf("commit app password: %w", err)
	}
	return CreatedAppPassword{
		AppPassword: AppPassword{
			ID:        passwordID,
			Label:     label,
			CreatedAt: now,
		},
		Secret: fullSecret,
	}, nil
}

func (s *Service) ListAppPasswords(ctx context.Context, accountID string) ([]AppPassword, error) {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return nil, err
	}
	if state.Suspended {
		return nil, ErrAccountSuspended
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, label, created_at, last_used_at, revoked_at
		FROM sesame_mail_app_passwords
		WHERE account_id = $1 AND security_generation = $2
		ORDER BY created_at DESC, id DESC
	`, accountID, state.SecurityGeneration)
	if err != nil {
		return nil, fmt.Errorf("list app passwords: %w", err)
	}
	defer rows.Close()
	out := []AppPassword{}
	for rows.Next() {
		var ap AppPassword
		var lastUsed, revoked sql.NullTime
		if err := rows.Scan(&ap.ID, &ap.Label, &ap.CreatedAt, &lastUsed, &revoked); err != nil {
			return nil, fmt.Errorf("scan app password: %w", err)
		}
		if lastUsed.Valid {
			t := lastUsed.Time.UTC()
			ap.LastUsedAt = &t
		}
		if revoked.Valid {
			t := revoked.Time.UTC()
			ap.RevokedAt = &t
		}
		out = append(out, ap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate app passwords: %w", err)
	}
	return out, nil
}

func (s *Service) RevokeAppPassword(ctx context.Context, accountID, passwordID string) error {
	now := s.now()
	state, err := s.loadAccountState(ctx, s.db, accountID, now)
	if err != nil {
		return err
	}
	if state.Suspended {
		return ErrAccountSuspended
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE sesame_mail_app_passwords
		SET revoked_at = COALESCE(revoked_at, $3)
		WHERE id = $1 AND account_id = $2
	`, passwordID, accountID, now)
	if err != nil {
		return fmt.Errorf("revoke app password: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke app password rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) VerifyAppPassword(ctx context.Context, loginIdentifier, rawSecret string) (DirectoryRecord, error) {
	now := s.now()
	login := normalizeAddressOrSubject(loginIdentifier)
	passwordID, ok := parseAppPasswordID(rawSecret)
	if login == "" || !ok {
		if err := accounts.DummyVerifyPasswordContext(ctx); err != nil {
			return DirectoryRecord{}, err
		}
		return DirectoryRecord{}, ErrAppPasswordInvalid
	}

	var accountID, mailboxID, secretHash string
	var matchedAliasDomain sql.NullString
	var ready, suspended bool
	var apRevoked sql.NullTime
	var apGen, accountGen int64
	err := s.db.QueryRowContext(ctx, `
		SELECT
			a.id,
			mb.id,
			a.ready,
			a.suspended_at IS NOT NULL,
			a.security_generation,
			ap.secret_hash,
			ap.security_generation,
			ap.revoked_at,
			CASE
				WHEN lower(mb.primary_address) = $2 OR mb.oidc_sub = $3 THEN NULL
				ELSE (
					SELECT al.domain FROM sesame_mail_aliases al
					WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
					LIMIT 1
				)
			END
		FROM sesame_mail_app_passwords ap
		JOIN sesame_accounts a ON a.id = ap.account_id
		JOIN sesame_mail_mailboxes mb ON mb.account_id = a.id
		WHERE ap.id = $1
			AND (
				lower(mb.primary_address) = $2
				OR mb.oidc_sub = $3
				OR EXISTS (
					SELECT 1 FROM sesame_mail_aliases al
					WHERE al.mailbox_id = mb.id AND al.active = TRUE AND lower(al.address) = $2
				)
			)
	`, passwordID, strings.ToLower(login), strings.TrimSpace(loginIdentifier)).Scan(
		&accountID,
		&mailboxID,
		&ready,
		&suspended,
		&accountGen,
		&secretHash,
		&apGen,
		&apRevoked,
		&matchedAliasDomain,
	)
	if errors.Is(err, sql.ErrNoRows) {
		if dummyErr := accounts.DummyVerifyPasswordContext(ctx); dummyErr != nil {
			return DirectoryRecord{}, dummyErr
		}
		return DirectoryRecord{}, ErrAppPasswordInvalid
	}
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("lookup app password: %w", err)
	}
	if matchedAliasDomain.Valid {
		usable, err := s.aliasDomainUsable(ctx, s.db, mailboxID, matchedAliasDomain.String)
		if err != nil {
			return DirectoryRecord{}, err
		}
		if !usable {
			if dummyErr := accounts.DummyVerifyPasswordContext(ctx); dummyErr != nil {
				return DirectoryRecord{}, dummyErr
			}
			return DirectoryRecord{}, ErrAppPasswordInvalid
		}
	}
	if suspended || !ready || apRevoked.Valid || apGen != accountGen {
		if dummyErr := accounts.DummyVerifyPasswordContext(ctx); dummyErr != nil {
			return DirectoryRecord{}, dummyErr
		}
		return DirectoryRecord{}, ErrAppPasswordInvalid
	}
	matched, err := accounts.VerifyPasswordContext(ctx, secretHash, rawSecret)
	if err != nil {
		return DirectoryRecord{}, fmt.Errorf("verify app password: %w", err)
	}
	if !matched {
		return DirectoryRecord{}, ErrAppPasswordInvalid
	}
	_, _ = s.db.ExecContext(ctx, `
		UPDATE sesame_mail_app_passwords SET last_used_at = date_trunc('day', $2::timestamptz, 'UTC') WHERE id = $1
	`, passwordID, now)
	return s.loadDirectoryRecordByAccountID(ctx, accountID, now)
}

func parseAppPasswordID(rawSecret string) (string, bool) {
	if !strings.HasPrefix(rawSecret, appPasswordPrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(rawSecret, appPasswordPrefix)
	firstSep := strings.IndexByte(rest, '_')
	if firstSep <= 0 {
		return "", false
	}
	afterPrefix := rest[firstSep+1:]
	secondSep := strings.IndexByte(afterPrefix, '_')
	if secondSep <= 0 || secondSep+1 >= len(afterPrefix) {
		return "", false
	}
	id := rest[:firstSep+1+secondSep]
	if len(id) < 16 || len(id) > 128 {
		return "", false
	}
	return id, true
}

func normalizeAndValidateLocalPart(raw string) (string, error) {
	local, err := names.Normalize(raw)
	if err != nil {
		return "", ErrInvalidLocalPart
	}
	return local, nil
}

func isAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func normalizeDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	return strings.TrimSuffix(d, ".")
}

func normalizeAddressOrSubject(raw string) string {
	return strings.TrimSpace(raw)
}

func isValidDomain(domain string) bool {
	if len(domain) < 3 || len(domain) > 253 {
		return false
	}
	if net.ParseIP(domain) != nil {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !isAlphaNum(c) && c != '-' {
				return false
			}
		}
	}
	return true
}

func isValidCustomDomain(domain string) bool {
	if !isValidDomain(domain) {
		return false
	}
	switch {
	case domain == "localhost",
		strings.HasSuffix(domain, ".localhost"),
		strings.HasSuffix(domain, ".local"),
		strings.HasSuffix(domain, ".internal"),
		strings.HasSuffix(domain, ".home.arpa"):
		return false
	}
	return true
}

func randomID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate hex token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func randomBase64URL(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) claimName(ctx context.Context, tx *sql.Tx, localPart string, now time.Time) error {
	err := s.cfg.Names.Claim(ctx, tx, localPart, now)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, names.ErrTaken):
		return ErrConflict
	case errors.Is(err, names.ErrInvalid):
		return ErrInvalidLocalPart
	case errors.Is(err, names.ErrUnavailable):
		return ErrNamesUnavailable
	default:
		return err
	}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
