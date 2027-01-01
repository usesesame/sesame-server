package maildir

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"usesesame.app/backend/internal/names"
)

const (
	DefaultPrimaryDomain         = "sesamemail.app"
	DefaultOIDCClientID          = "sesame-mail"
	DefaultFreeQuotaBytes  int64 = 1 * 1024 * 1024 * 1024
	DefaultPaidQuotaBytes  int64 = 25 * 1024 * 1024 * 1024
	DefaultMaxAliasesFree        = 3
	DefaultMaxAliasesPaid        = 50
	DefaultMaxCustomDomain       = 10
	DefaultMaxAppPasswords       = 20
	DefaultPendingDomain         = 7 * 24 * time.Hour
	DefaultMailShard             = "default"
	DefaultDKIMSelector          = "sesame1"

	PlanTierFree = "free"
	PlanTierPaid = "paid"

	InboundActionTempFail = "tempfail"
	InboundActionReject   = "reject"

	DomainStatusPendingDNS = "pending_dns"
	DomainStatusVerified   = "verified"
	DomainStatusSuspended  = "suspended"

	EventSent       = "sent"
	EventBounceHard = "bounce_hard"
	EventBounceSoft = "bounce_soft"
	EventComplaint  = "complaint"
)

var (
	ErrNotFound              = errors.New("mail resource not found")
	ErrAccountSuspended      = errors.New("sesame account is suspended")
	ErrRecentlySuspended     = fmt.Errorf("%w since less than two days ago", ErrAccountSuspended)
	ErrEmailUnverified       = errors.New("account email address is not verified")
	ErrPaidPlanRequired      = errors.New("paid mail plan is required")
	ErrInvalidLocalPart      = errors.New("email local part is invalid")
	ErrInvalidDomain         = errors.New("domain name is invalid")
	ErrInvalidLabel          = errors.New("label is invalid")
	ErrInvalidInput          = errors.New("invalid mail input")
	ErrConflict              = errors.New("mail resource conflict")
	ErrLimitReached          = errors.New("mail resource limit reached")
	ErrNamesUnavailable      = errors.New("mail names cannot be claimed right now")
	ErrDNSVerificationFailed = errors.New("dns txt verification record not found")
	ErrAccountChanged        = errors.New("account security changed since the caller signed in")
	ErrAppPasswordInvalid    = errors.New("app password is invalid")
	ErrUsernameRequired      = errors.New("account needs a username before it opens a mailbox")
	ErrInvitationRequired    = errors.New("account was not invited to open a mailbox")
	ErrMailboxNameMismatch   = errors.New("a mailbox opens on the account username")
)

type DNSResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type netDNSResolver struct{}

func (netDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

type Config struct {
	SendingLimits           SendingLimits
	PrimaryDomain           string
	AllowedDomains          []string
	OIDCClientID            string
	SubjectPepper           []byte
	Names                   *names.Claims
	FreeQuotaBytes          int64
	PaidQuotaBytes          int64
	MaxAliasesFree          int
	MaxAliasesPaid          int
	MaxCustomDomains        int
	MaxAppPasswords         int
	PendingDomainTTL        time.Duration
	InboundMissingKeyAction string
	DNSResolver             DNSResolver
	Now                     func() time.Time
}

type Mailbox struct {
	ID                   string         `json:"id"`
	AccountID            string         `json:"-"`
	OIDCSub              string         `json:"oidcSub"`
	PrimaryAddress       string         `json:"primaryAddress"`
	MailShard            string         `json:"mailShard"`
	PlanTier             string         `json:"planTier"`
	Ready                bool           `json:"ready"`
	PGPFingerprint       string         `json:"pgpFingerprint,omitempty"`
	PGPKeyUploadedAt     *time.Time     `json:"pgpKeyUploadedAt,omitempty"`
	PGPExpiresAt         *time.Time     `json:"pgpExpiresAt,omitempty"`
	QuotaBytes           int64          `json:"quotaBytes"`
	UsedBytes            int64          `json:"usedBytes"`
	OutboundEnabled      bool           `json:"outboundEnabled"`
	OutboundPausedReason string         `json:"-"`
	OutboundPausedAt     *time.Time     `json:"outboundPausedAt,omitempty"`
	Aliases              []Alias        `json:"aliases"`
	CustomDomains        []CustomDomain `json:"customDomains"`
	CreatedAt            time.Time      `json:"createdAt"`
	UpdatedAt            time.Time      `json:"updatedAt"`
}

type Alias struct {
	ID        string    `json:"id"`
	Address   string    `json:"address"`
	LocalPart string    `json:"localPart"`
	Domain    string    `json:"domain"`
	WKDHash   string    `json:"wkdHash"`
	Active    bool      `json:"active"`
	Primary   bool      `json:"primary"`
	CreatedAt time.Time `json:"createdAt"`
}

type CustomDomain struct {
	ID                string     `json:"id"`
	Domain            string     `json:"domain"`
	VerificationToken string     `json:"verificationToken"`
	TXTHost           string     `json:"txtHost"`
	TXTValue          string     `json:"txtValue"`
	DKIMSelector      string     `json:"dkimSelector"`
	DKIMPublicKey     string     `json:"dkimPublicKey,omitempty"`
	Status            string     `json:"status"`
	VerifiedAt        *time.Time `json:"verifiedAt,omitempty"`
	ExpiresAt         time.Time  `json:"expiresAt"`
	CreatedAt         time.Time  `json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`
}

type AppPassword struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

type CreatedAppPassword struct {
	AppPassword
	Secret string `json:"secret"`
}

type DirectoryRecord struct {
	MailboxID         string     `json:"mailboxId"`
	Subject           string     `json:"subject"`
	PrimaryAddress    string     `json:"primaryAddress"`
	MailShard         string     `json:"mailShard"`
	PlanTier          string     `json:"planTier"`
	Active            bool       `json:"active"`
	Emails            []string   `json:"emails"`
	QuotaBytes        int64      `json:"quotaBytes"`
	UsedBytes         int64      `json:"usedBytes"`
	PGPFingerprint    string     `json:"pgpFingerprint,omitempty"`
	PGPPublicKeyArmor string     `json:"pgpPublicKeyArmor,omitempty"`
	PGPExpiresAt      *time.Time `json:"pgpExpiresAt,omitempty"`
	OutboundEnabled   bool       `json:"outboundEnabled"`
}

type MTAHookRequest struct {
	Context  MTAHookContext  `json:"context"`
	Envelope MTAHookEnvelope `json:"envelope"`
	Message  *MTAHookMessage `json:"message,omitempty"`
}

type MTAHookContext struct {
	Stage    string           `json:"stage"`
	Protocol *MTAHookProtocol `json:"protocol,omitempty"`
	SASL     *MTAHookSASL     `json:"sasl,omitempty"`
	Client   *MTAHookClient   `json:"client,omitempty"`
}

type MTAHookProtocol struct {
	Version int `json:"version"`
}

type MTAHookSASL struct {
	Login  string `json:"login,omitempty"`
	Method string `json:"method,omitempty"`
}

type MTAHookClient struct {
	IP string `json:"ip,omitempty"`
}

type MTAHookEnvelope struct {
	From *MTAHookAddress  `json:"from,omitempty"`
	To   []MTAHookAddress `json:"to,omitempty"`
}

type MTAHookAddress struct {
	Address    string         `json:"address"`
	Parameters map[string]any `json:"parameters,omitempty"`
}

type MTAHookMessage struct {
	Size    int64       `json:"size"`
	Headers [][2]string `json:"headers,omitempty"`
}

type MTAHookResponse struct {
	Action   string               `json:"action"`
	Response *MTAHookSMTPResponse `json:"response,omitempty"`
}

type MTAHookSMTPResponse struct {
	Status   int    `json:"status,omitempty"`
	Enhanced string `json:"enhanced_status,omitempty"`
	Message  string `json:"message,omitempty"`
}

type DeliveryFeedback struct {
	MailboxID      string `json:"mailboxId,omitempty"`
	Subject        string `json:"subject,omitempty"`
	Address        string `json:"address,omitempty"`
	EventType      string `json:"eventType"`
	RecipientCount int    `json:"recipientCount"`
}

type FeedbackResult struct {
	Recorded       bool   `json:"recorded"`
	OutboundPaused bool   `json:"outboundPaused"`
	PauseReason    string `json:"pauseReason,omitempty"`
}

type OperatorAlert struct {
	ID             string     `json:"id"`
	MailboxID      string     `json:"mailboxId"`
	Severity       string     `json:"severity"`
	Code           string     `json:"code"`
	Message        string     `json:"message"`
	CreatedAt      time.Time  `json:"createdAt"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
}
