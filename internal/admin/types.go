package admin

import (
	"time"

	"usesesame.app/backend/internal/maildir"
)

type Role string

const (
	RoleSuper    Role = "super"
	RoleSupport  Role = "support"
	RoleOps      Role = "ops"
	RoleBilling  Role = "billing"
	RoleReadonly Role = "readonly"
)

func ValidRole(role Role) bool {
	switch role {
	case RoleSuper, RoleSupport, RoleOps, RoleBilling, RoleReadonly:
		return true
	default:
		return false
	}
}

type Permission string

const (
	PermissionUsersRead       Permission = "users:read"
	PermissionUsersManage     Permission = "users:manage"
	PermissionUsersDelete     Permission = "users:delete"
	PermissionFlagsManage     Permission = "flags:manage"
	PermissionReleaseWrite    Permission = "releases:write"
	PermissionPlansWrite      Permission = "plans:write"
	PermissionLicencesWrite   Permission = "licences:write"
	PermissionAdminsManage    Permission = "admins:manage"
	PermissionAuditAll        Permission = "audit:all"
	PermissionMailRetry       Permission = "mail:retry"
	PermissionMailControl     Permission = "mail:control"
	PermissionSystemRead      Permission = "system:read"
	PermissionSupportManage   Permission = "support:manage"
	PermissionSupportRead     Permission = "support:read"
	PermissionDiagnosticsRead Permission = "diagnostics:read"
)

func Allowed(role Role, permission Permission) bool {
	if role == RoleSuper {
		return true
	}
	switch permission {
	case PermissionUsersRead:
		return role == RoleSupport || role == RoleBilling || role == RoleReadonly
	case PermissionUsersManage:
		return role == RoleSupport
	case PermissionFlagsManage, PermissionReleaseWrite:
		return role == RoleOps
	case PermissionPlansWrite, PermissionLicencesWrite:
		return role == RoleBilling
	case PermissionAuditAll:
		return role == RoleReadonly
	case PermissionSystemRead:
		return role == RoleOps || role == RoleReadonly
	case PermissionSupportManage:
		return role == RoleSupport
	case PermissionSupportRead:
		return role == RoleSupport || role == RoleReadonly
	case PermissionDiagnosticsRead:
		return role == RoleSupport
	case PermissionUsersDelete, PermissionAdminsManage, PermissionMailControl:
		return role == RoleSuper
	default:
		return false
	}
}

func EffectivePermissions(role Role) []Permission {
	permissions := make([]Permission, 0, len([]Permission{PermissionUsersRead, PermissionUsersManage, PermissionUsersDelete, PermissionFlagsManage, PermissionReleaseWrite, PermissionPlansWrite, PermissionLicencesWrite, PermissionAdminsManage, PermissionAuditAll, PermissionMailRetry, PermissionMailControl, PermissionSystemRead, PermissionSupportManage, PermissionSupportRead, PermissionDiagnosticsRead}))
	for _, permission := range []Permission{PermissionUsersRead, PermissionUsersManage, PermissionUsersDelete, PermissionFlagsManage, PermissionReleaseWrite, PermissionPlansWrite, PermissionLicencesWrite, PermissionAdminsManage, PermissionAuditAll, PermissionMailRetry, PermissionMailControl, PermissionSystemRead, PermissionSupportManage, PermissionSupportRead, PermissionDiagnosticsRead} {
		if Allowed(role, permission) {
			permissions = append(permissions, permission)
		}
	}
	return permissions
}

type Account struct {
	ID          string       `json:"id"`
	Email       string       `json:"email"`
	Role        Role         `json:"role"`
	MFAVerified bool         `json:"mfaVerified"`
	Suspended   bool         `json:"suspended"`
	CreatedAt   time.Time    `json:"createdAt"`
	LastLoginAt time.Time    `json:"lastLoginAt,omitempty"`
	Permissions []Permission `json:"permissions"`
}

type UserSummary struct {
	ID            string     `json:"id"`
	Username      string     `json:"username,omitempty"`
	Email         string     `json:"email"`
	EmailVerified bool       `json:"emailVerified"`
	Ready         bool       `json:"ready"`
	BetaAccess    bool       `json:"betaAccess"`
	SuspendedAt   *time.Time `json:"suspendedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	SessionCount  int        `json:"sessionCount"`
	DeviceCount   int        `json:"deviceCount"`
}

type Session struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

type Device struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ConnectedAt time.Time `json:"connectedAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

type UserLicence struct {
	ID          string     `json:"id"`
	Product     string     `json:"product"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	IssuedAt    time.Time  `json:"issuedAt"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	GraceEndsAt *time.Time `json:"graceEndsAt,omitempty"`
}

type UserDetail struct {
	UserSummary
	SuspendedReason      string        `json:"suspendedReason,omitempty"`
	SuspendedUntil       *time.Time    `json:"suspendedUntil,omitempty"`
	SuspensionExtensions int           `json:"suspensionExtensions,omitempty"`
	Sessions             []Session     `json:"sessions"`
	Devices              []Device      `json:"devices"`
	Licences             []UserLicence `json:"licences"`
	Mailbox              *UserMailbox  `json:"mailbox,omitempty"`
}

type UserMailbox struct {
	Address                 string     `json:"address"`
	OutboundEnabled         bool       `json:"outboundEnabled"`
	OutboundPausedReason    string     `json:"outboundPausedReason,omitempty"`
	OutboundPausedAt        *time.Time `json:"outboundPausedAt,omitempty"`
	OutboundPausedUntil     *time.Time `json:"outboundPausedUntil,omitempty"`
	OutboundPauseExtensions int        `json:"outboundPauseExtensions,omitempty"`

	Sending *maildir.Sending `json:"sending,omitempty"`
}

type FeatureFlag struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type Plan struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Price       string    `json:"price"`
	AnnualPrice string    `json:"annualPrice,omitempty"`
	Currency    string    `json:"currency,omitempty"`
	Billing     string    `json:"billing"`
	Description string    `json:"description"`
	Available   bool      `json:"available"`
	Includes    []string  `json:"includes"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

type Release struct {
	ID                   string            `json:"id"`
	Channel              string            `json:"channel"`
	Platform             string            `json:"platform"`
	Architecture         string            `json:"architecture"`
	Version              string            `json:"version"`
	URL                  string            `json:"url"`
	ArtifactObjectKey    string            `json:"-"`
	SHA256               string            `json:"sha256"`
	Signature            string            `json:"signature"`
	SigningKeyID         string            `json:"signingKeyId"`
	SupportedWindows     string            `json:"supportedWindows"`
	ReleaseNotesURL      string            `json:"releaseNotesUrl"`
	RollbackNotice       string            `json:"rollbackNotice"`
	Status               string            `json:"status"`
	RolloutPercent       int               `json:"rolloutPercent"`
	UpdateEnabled        bool              `json:"updateEnabled"`
	KillSwitch           bool              `json:"killSwitch"`
	ManifestRevision     int64             `json:"manifestRevision"`
	PublishedAt          *time.Time        `json:"publishedAt,omitempty"`
	Artifact             *ReleaseArtifact  `json:"artifact,omitempty"`
	Artifacts            []ReleaseArtifact `json:"artifacts"`
	ReleaseSetDigest     string            `json:"releaseSetDigest"`
	ReleaseSetVerifiedAt *time.Time        `json:"releaseSetVerifiedAt,omitempty"`
	PublicationBlockers  []string          `json:"publicationBlockers"`
	Audit                []AuditEntry      `json:"audit"`
}

type PublishReleaseInput struct {
	ExpectedManifestRevision int64 `json:"expectedManifestRevision"`
}

type RolloutReleaseInput struct {
	ExpectedManifestRevision int64 `json:"expectedManifestRevision"`
	RolloutPercent           int   `json:"rolloutPercent"`
}

type EmergencyStopReleaseInput struct {
	ExpectedManifestRevision int64 `json:"expectedManifestRevision"`
}

type WithdrawReleaseInput struct {
	ExpectedManifestRevision int64 `json:"expectedManifestRevision"`
}

// Verification output from the signed release pipeline; read-only, not editable through release controls.
type ReleaseArtifact struct {
	ID                     string         `json:"id"`
	Format                 string         `json:"format"`
	Architecture           string         `json:"architecture"`
	URL                    string         `json:"url"`
	ObjectKey              string         `json:"objectKey"`
	SHA256                 string         `json:"sha256"`
	Bytes                  int64          `json:"bytes"`
	UpdaterCapable         bool           `json:"updaterCapable"`
	UpdaterSignature       string         `json:"updaterSignature"`
	UpdaterSigningKeyID    string         `json:"updaterSigningKeyId"`
	DistributionClass      string         `json:"distributionClass"`
	SigstoreEvidence       map[string]any `json:"sigstoreEvidence,omitempty"`
	SigstoreVerified       bool           `json:"sigstoreVerified"`
	SigstoreIssuer         string         `json:"sigstoreIssuer,omitempty"`
	SigstoreIdentity       string         `json:"sigstoreIdentity,omitempty"`
	SigstoreBundleSHA256   string         `json:"sigstoreBundleSha256,omitempty"`
	AuthenticodeEvidence   map[string]any `json:"authenticodeEvidence,omitempty"`
	AuthenticodeVerified   bool           `json:"authenticodeVerified"`
	AuthenticodeSubject    string         `json:"authenticodeSubject,omitempty"`
	AuthenticodeThumbprint string         `json:"authenticodeThumbprint,omitempty"`
	VerifiedAt             time.Time      `json:"verifiedAt"`
	CandidatePayload       string         `json:"-"`
	CandidateSigningKeyID  string         `json:"-"`
	CandidateSignature     string         `json:"-"`
}

type ReleaseCandidate struct {
	SchemaVersion         int               `json:"schemaVersion"`
	Version               string            `json:"version"`
	Channel               string            `json:"channel"`
	Platform              string            `json:"platform"`
	Architecture          string            `json:"architecture"`
	SupportedWindows      string            `json:"supportedWindows"`
	ReleaseNotesURL       string            `json:"releaseNotesUrl"`
	SetDigest             string            `json:"setDigest"`
	Artifacts             []ReleaseArtifact `json:"artifacts"`
	CandidateSigningKeyID string            `json:"candidateSigningKeyId"`
	CandidateSignature    string            `json:"candidateSignature"`
	SigningPayload        string            `json:"-"`
}

type ExtensionPublication struct {
	ID            string         `json:"id"`
	Store         string         `json:"store"`
	Version       string         `json:"version"`
	PackageSHA256 string         `json:"packageSha256"`
	PackageBytes  int64          `json:"packageBytes"`
	Filename      string         `json:"filename"`
	Status        string         `json:"status"`
	Evidence      map[string]any `json:"evidence"`
	StateRevision int64          `json:"stateRevision"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
	Audit         []AuditEntry   `json:"audit"`
}

// The newest store record that reached approval, publication or withdrawal.
type ExtensionListing struct {
	Store     string
	Version   string
	Status    string
	CreatedAt time.Time
}

type ExtensionPublicationCandidate struct {
	Store         string         `json:"store"`
	Version       string         `json:"version"`
	PackageSHA256 string         `json:"packageSha256"`
	PackageBytes  int64          `json:"packageBytes"`
	Filename      string         `json:"filename"`
	Evidence      map[string]any `json:"evidence,omitempty"`
}

type ExtensionTransitionInput struct {
	ExpectedStateRevision int64          `json:"expectedStateRevision"`
	To                    string         `json:"to"`
	Evidence              map[string]any `json:"evidence,omitempty"`
}

type AuditEntry struct {
	ID         int64          `json:"id"`
	AdminID    *string        `json:"adminId,omitempty"`
	AdminEmail string         `json:"adminEmail"`
	Action     string         `json:"action"`
	TargetType string         `json:"targetType"`
	TargetID   *string        `json:"targetId,omitempty"`
	Detail     map[string]any `json:"detail"`
	CreatedAt  time.Time      `json:"createdAt"`
}

type AuditFilter struct {
	AdminID string
	Action  string
	From    time.Time
	To      time.Time
}

type Overview struct {
	*AccountCounts
	*TicketCounts
	ActiveAdminSessions *int `json:"activeAdminSessions,omitempty"`
}

type AccountCounts struct {
	Users            int `json:"users"`
	NewUsersThisWeek int `json:"newUsersThisWeek"`
	BetaUsers        int `json:"betaUsers"`
	UnverifiedUsers  int `json:"unverifiedUsers"`
	SuspendedUsers   int `json:"suspendedUsers"`
}

type TicketCounts struct {
	OverdueTickets    int `json:"overdueTickets"`
	OpenTickets       int `json:"openTickets"`
	UnassignedTickets int `json:"unassignedTickets"`
	UrgentTickets     int `json:"urgentTickets"`
}

type TicketStatus string

const (
	TicketOpen       TicketStatus = "open"
	TicketInProgress TicketStatus = "in_progress"
	TicketWaiting    TicketStatus = "waiting"
	TicketClosed     TicketStatus = "closed"
)

func ValidTicketStatus(s string) bool {
	switch TicketStatus(s) {
	case TicketOpen, TicketInProgress, TicketWaiting, TicketClosed:
		return true
	default:
		return false
	}
}

const TicketStatusFilterNotClosed = "not_closed"
const TicketStatusFilterOverdue = "overdue"

func ValidTicketStatusFilter(s string) bool {
	return s == TicketStatusFilterOverdue || s == TicketStatusFilterNotClosed || ValidTicketStatus(s)
}

type TicketPriority string

const (
	PriorityLow    TicketPriority = "low"
	PriorityNormal TicketPriority = "normal"
	PriorityHigh   TicketPriority = "high"
	PriorityUrgent TicketPriority = "urgent"
)

func ValidTicketPriority(p string) bool {
	switch TicketPriority(p) {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
		return true
	default:
		return false
	}
}

type TicketCategory string

const (
	CategoryGeneral       TicketCategory = "general"
	CategoryAccount       TicketCategory = "account"
	CategoryImport        TicketCategory = "import"
	CategorySync          TicketCategory = "sync"
	CategoryBrowserHelper TicketCategory = "browser_helper"
	CategoryBilling       TicketCategory = "billing"
	CategoryBug           TicketCategory = "bug"
	CategoryAbuse         TicketCategory = "abuse"
)

var TicketCategories = []TicketCategory{
	CategoryGeneral, CategoryAccount, CategoryImport, CategorySync, CategoryBrowserHelper, CategoryBilling, CategoryBug, CategoryAbuse,
}

func ValidTicketCategory(c string) bool {
	return ValidSupportIntakeCategory(c) || TicketCategory(c) == CategoryAbuse
}

func ValidSupportIntakeCategory(c string) bool {
	switch TicketCategory(c) {
	case CategoryGeneral, CategoryAccount, CategoryImport, CategorySync, CategoryBrowserHelper, CategoryBilling, CategoryBug:
		return true
	default:
		return false
	}
}

type TicketSummary struct {
	ID                 string         `json:"id"`
	Email              string         `json:"email"`
	AccountUsername    string         `json:"accountUsername,omitempty"`
	Subject            string         `json:"subject"`
	Status             TicketStatus   `json:"status"`
	Priority           TicketPriority `json:"priority"`
	Category           TicketCategory `json:"category"`
	AppVersion         string         `json:"appVersion"`
	DiagnosticCode     string         `json:"diagnosticCode"`
	BrowserIntegration string         `json:"browserIntegration"`
	RequestID          string         `json:"requestId"`
	AssignedAdminID    *string        `json:"assignedAdminId,omitempty"`
	MessageCount       int            `json:"messageCount"`
	CreatedAt          time.Time      `json:"createdAt"`
	UpdatedAt          time.Time      `json:"updatedAt"`
	FirstResponseAt    *time.Time     `json:"firstResponseAt,omitempty"`
	ClosedAt           *time.Time     `json:"closedAt,omitempty"`
	SLADueAt           time.Time      `json:"slaDueAt"`
	FirstResponseLate  bool           `json:"firstResponseLate"`
	SLABreached        bool           `json:"slaBreached"`
	QueuePosition      int            `json:"queuePosition,omitempty"`
}

type TicketMessage struct {
	ID                  string     `json:"id"`
	AuthorRole          string     `json:"authorRole"`
	AdminEmail          string     `json:"adminEmail,omitempty"`
	Body                string     `json:"body"`
	SentViaEmail        bool       `json:"sentViaEmail"`
	EmailDeliveryStatus string     `json:"emailDeliveryStatus,omitempty"`
	EmailDeliveryReason string     `json:"emailDeliveryReason,omitempty"`
	EmailAttempts       int        `json:"emailAttempts,omitempty"`
	EmailNextAttemptAt  *time.Time `json:"emailNextAttemptAt,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
}

type TicketNote struct {
	ID         string    `json:"id"`
	AdminEmail string    `json:"adminEmail"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"createdAt"`
}

type SavedReply struct {
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Body             string    `json:"body"`
	CreatedByAdminID *string   `json:"createdByAdminId,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type TicketDetail struct {
	TicketSummary
	AccountID            string          `json:"accountId,omitempty"`
	DiagnosticReportCode string          `json:"diagnosticReportCode,omitempty"`
	AbuseDecisionOutcome string          `json:"abuseDecisionOutcome,omitempty"`
	AbuseDecidedAt       *time.Time      `json:"abuseDecidedAt,omitempty"`
	AbuseReleasedAt      *time.Time      `json:"abuseReleasedAt,omitempty"`
	LinkedDevices        []Device        `json:"linkedDevices,omitempty"`
	Messages             []TicketMessage `json:"messages"`
	Notes                []TicketNote    `json:"notes"`
}

type TicketListFilter struct {
	Status   string
	Priority string
	Category string
	Assigned string
	Query    string
}

var VaultShapedFields = map[string]struct{}{
	"vault": {}, "vaultData": {}, "vaultId": {}, "vaultPassword": {}, "masterPassword": {},
	"passwords": {}, "totpSecret": {}, "totpSeed": {}, "backupCodes": {}, "recoveryKit": {},
	"recoveryNotes": {}, "credentialImport": {}, "vaultKey": {}, "ciphertext": {},
}

type ProjectNumbers struct {
	Accounts         int           `json:"accounts"`
	VerifiedAccounts int           `json:"verifiedAccounts"`
	NewAccounts30d   int           `json:"newAccounts30d"`
	WebActive30d     int           `json:"webActive30d"`
	DesktopsLinked   int           `json:"desktopsLinked"`
	DesktopsActive7d int           `json:"desktopsActive7d"`
	SyncVaults       int           `json:"syncVaults"`
	SyncLicences     int           `json:"syncLicences"`
	Platforms        []NamedCount  `json:"platforms"`
	Versions         []NamedCount  `json:"versions"`
	Days             []DailyTotals `json:"days"`
}

type NamedCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type DailyTotals struct {
	Day              string `json:"day"`
	Accounts         int    `json:"accounts"`
	VerifiedAccounts int    `json:"verifiedAccounts"`
	NewAccounts      int    `json:"newAccounts"`
	WebActive30d     int    `json:"webActive30d"`
	DesktopsLinked   int    `json:"desktopsLinked"`
	DesktopsActive7d int    `json:"desktopsActive7d"`
	SyncVaults       int    `json:"syncVaults"`
	SyncLicences     int    `json:"syncLicences"`
	NewTickets       *int   `json:"newTickets,omitempty"`
}
