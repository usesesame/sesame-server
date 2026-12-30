package httpapi

import (
	"container/list"
	"context"
	"crypto/ed25519"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/activity"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/mailhealth"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncv3http"
)

const (
	sessionCookieName = "sesame_session"
	csrfCookieName    = "sesame_csrf"
	maxAuthBodyBytes  = 16 * 1024
	desktopSessionTTL = accounts.DesktopConnectionLifetime
	desktopLinkTTL    = 10 * time.Minute
)

type RequestObserver interface {
	ObserveRequest(route string, status int, elapsed time.Duration)
	ObserveBusyRefusal(route string, elapsed time.Duration)
}

type Config struct {
	Metrics           RequestObserver
	Version           string
	Commit            string
	DeploymentProfile DeploymentProfile
	AllowedOrigin     string
	// The marketing site: it may read published metadata only, never act on a session.
	PublicSiteOrigin       string
	SessionSecure          bool
	SessionDomain          string
	SessionDuration        time.Duration
	Accounts               accounts.Store
	LiftsEndedRestrictions bool
	Admin                  *adminstore.Store
	// Nil disables every /v1/sync route; the cloud_sync_available flag must also be on.
	Sync            *syncsvc.Service
	SyncOwnerPepper string
	// The Chrome Web Store id of the published extension. Empty keeps the listing address out of the public status.
	ChromeExtensionID         string
	ReleaseRegistry           ReleaseRegistry
	AdminOrigin               string
	AdminSecure               bool
	AdminSessionDomain        string
	AdminSessionTTL           time.Duration
	AdminStepUpTTL            time.Duration
	AdminIPPepper             string
	CapabilitySigningKey      ed25519.PrivateKey
	CapabilityKeyID           string
	MinimumDesktopVersion     string
	LatestDesktopVersion      string
	CapabilityTTL             time.Duration
	ReleaseCandidatePublicKey ed25519.PublicKey
	ReleaseCandidateKeyID     string
	// Hash only; the plaintext token is never retained.
	ReleaseCandidateTokenHash []byte
	DesktopUpdateBaseURL      string
	ArtifactDelivery          ArtifactDelivery
	OperationalOutbox         OperationalOutbox
	Maintenance               *MaintenanceState
	OperationalSnapshot       OperationalSnapshotProvider
	RegistrationMode          string
	WebBaseURL                string
	EmailSender               EmailSender
	SupportNotifyEmail        string
	RecentAuthDuration        time.Duration
	// Nil disables the passkey endpoints. It never touches the local vault.
	Passkeys   *webauthn.WebAuthn
	TwoStep    *accounts.TwoStepSealer
	StoredText *authkit.TextSealer
	// Only these peers may supply X-Forwarded-For, so a caller cannot choose its limiter key.
	TrustedProxies []netip.Prefix
	// Nil leaves GET /v1/project/activity unavailable.
	ProjectActivity      ProjectActivitySource
	Billing              *billing.Store
	Stripe               *stripe.Client
	BillingWebhookBudget time.Duration
	BillingProvider      billing.Provider
	OIDC                 *oidcprovider.Provider
	MailDir              *maildir.Service
	MailUnsubscribe      MailUnsubscriber
	MailInternalSecret   string
	MailOrigin           string
	MailTestHealthFile   string
	MailHealth           *mailhealth.Store
	MailHealthSecret     string
	MailRetrySocket      string
	Names                *names.Claims
	RegisterWorkBits     int
	AbuseReportWorkBits  int
}

type ProjectActivitySource interface {
	Snapshot() (activity.Snapshot, bool)
}

type ReleaseRegistry interface {
	AcceptReleaseCandidate(context.Context, adminstore.Account, adminstore.ReleaseCandidate, string) (adminstore.Release, error)
	IsOwnerReleaseRingMember(context.Context, string) (bool, error)
	LatestPublishedReleaseForChannel(context.Context, string, string, string) (adminstore.Release, error)
	PublishedReleasesForUpdate(context.Context, string, string, bool) ([]adminstore.Release, error)
}

type OperationalStatus string

const (
	OperationalReady         OperationalStatus = "ready"
	OperationalDegraded      OperationalStatus = "degraded"
	OperationalUnavailable   OperationalStatus = "unavailable"
	OperationalNotConfigured OperationalStatus = "not_configured"
	OperationalNotRun        OperationalStatus = "not_run"
)

type OperationalSnapshot struct {
	Mail             *OperationalMail       `json:"mail,omitempty"`
	API              OperationalComponent   `json:"api"`
	Version          OperationalVersion     `json:"version"`
	Schema           OperationalSchema      `json:"schema"`
	Database         OperationalDatabase    `json:"database"`
	ReleasePipeline  OperationalComponent   `json:"releasePipeline"`
	ArtifactDelivery OperationalComponent   `json:"artifactDelivery"`
	EmailOutbox      OperationalEmailOutbox `json:"emailOutbox"`
	Maintenance      OperationalMaintenance `json:"maintenance"`
}

type OperationalComponent struct {
	Status OperationalStatus `json:"status"`
}

type OperationalVersion struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

type OperationalSchema struct {
	Status  OperationalStatus `json:"status"`
	Version string            `json:"version"`
}

type OperationalDatabase struct {
	Status   OperationalStatus `json:"status"`
	TimedOut bool              `json:"timedOut"`
}

type OperationalEmailOutbox struct {
	Status  OperationalStatus `json:"status"`
	Pending int               `json:"pending"`
	Failed  int               `json:"failed"`
}

type OperationalMaintenance struct {
	Status    OperationalStatus `json:"status"`
	LastRunAt *time.Time        `json:"lastRunAt"`
}

type OperationalOutbox interface {
	OperationalSummary(context.Context) (OperationalEmailOutbox, error)
}

type OperationalSnapshotProvider interface {
	Snapshot(context.Context) OperationalSnapshot
}

type MaintenanceState struct {
	mu        sync.RWMutex
	status    OperationalStatus
	lastRunAt *time.Time
}

func NewMaintenanceState() *MaintenanceState {
	return &MaintenanceState{status: OperationalNotRun}
}

func (s *MaintenanceState) Record(status OperationalStatus, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
	s.lastRunAt = &at
}

func (s *MaintenanceState) Snapshot() OperationalMaintenance {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := OperationalMaintenance{Status: s.status}
	if s.lastRunAt != nil {
		at := *s.lastRunAt
		result.LastRunAt = &at
	}
	return result
}

type api struct {
	mailRetry        mailRetryState
	config           Config
	limits           *authLimiter
	routes           *routeRegistry
	syncOnce         sync.Once
	sync             *syncv3http.Handler
	refused          *refusals
	syncFlag         syncFlagCache
	webhooks         chan struct{}
	checkouts        chan struct{}
	billingDeletions chan struct{}
}

func New(config Config) http.Handler {
	if config.DeploymentProfile != DeploymentProfileProject {
		config.DeploymentProfile = DeploymentProfileOperator
	}
	if config.ReleaseRegistry == nil && config.Admin != nil {
		config.ReleaseRegistry = config.Admin
	}
	if config.SessionDuration <= 0 {
		config.SessionDuration = 30 * 24 * time.Hour
	}
	if config.RecentAuthDuration <= 0 {
		config.RecentAuthDuration = 10 * time.Minute
	}
	if config.AdminSessionTTL <= 0 {
		config.AdminSessionTTL = 8 * time.Hour
	}
	if config.AdminStepUpTTL <= 0 {
		config.AdminStepUpTTL = 5 * time.Minute
	}
	if config.CapabilityTTL <= 0 {
		config.CapabilityTTL = 5 * time.Minute
	}
	if config.MinimumDesktopVersion == "" {
		config.MinimumDesktopVersion = "0.0.0"
	}
	if config.LatestDesktopVersion == "" {
		config.LatestDesktopVersion = config.MinimumDesktopVersion
	}
	if config.RegistrationMode != "invite" && config.RegistrationMode != "public" {
		config.RegistrationMode = "closed"
	}
	if strings.TrimSpace(config.WebBaseURL) == "" {
		config.WebBaseURL = strings.TrimSuffix(config.AllowedOrigin, "/")
	}
	if config.DeploymentProfile != DeploymentProfileProject || config.Billing == nil {
		config.Stripe = nil
	}
	if config.Stripe != nil && config.BillingProvider == nil {
		config.BillingProvider = config.Stripe
	}
	if config.BillingWebhookBudget <= 0 {
		config.BillingWebhookBudget = webhookStripeBudget
	}
	if config.OperationalSnapshot == nil {
		config.OperationalSnapshot = newOperationalSnapshotProvider(config)
	}
	service := &api{
		config:           config,
		limits:           &authLimiter{attempts: make(map[string]*limitEntry), recency: list.New()},
		routes:           newRouteRegistry(),
		refused:          newRefusals(),
		webhooks:         make(chan struct{}, maxWebhooksInFlight),
		checkouts:        make(chan struct{}, maxCheckoutsInFlight),
		billingDeletions: make(chan struct{}, maxBillingDeletionsInFlight),
	}

	if sender, ok := service.restrictionSender(); ok && config.MailDir != nil {
		config.MailDir.SetPauseNotifier(service.queueAutomatedPauseStatement(sender))
	}

	mux := http.NewServeMux()
	web := routePolicy{audience: audienceWebsiteSession}
	privateWebRead := routePolicy{audience: audienceWebsiteSession, requireWebOrigin: true}
	webOrDesktop := routePolicy{audience: audienceWebsiteSession, acceptsDesktopClient: true}
	metadata := routePolicy{audience: audiencePublicMetadata}

	service.route(mux, metadata, "GET /livez", service.livez)
	service.route(mux, metadata, "GET /readyz", service.readyz)
	service.route(mux, metadata, "GET /healthz", service.readyz)
	service.route(mux, metadata, "GET /v1/plans", service.plans)
	service.route(mux, metadata, "GET /v1/product/status", service.productStatus)
	service.route(mux, metadata, "GET /v1/releases/latest", service.latestRelease)
	service.projectRoute(mux, metadata, "GET /v1/project/activity", service.projectActivity)
	service.projectRoute(mux, metadata, "GET /v1/extensions", service.extensionListings)
	service.route(mux, metadata, "GET /v1/security/boundaries", service.boundaries)
	service.route(mux, metadata, "GET /v1/capabilities", service.capabilities)
	service.route(mux, metadata, "GET /v1/support", service.support)
	service.route(mux, metadata, "GET /v1/auth/registration", service.registrationStatus)

	service.route(mux, web, "POST /v1/support/requests", service.createSupportRequest)
	service.route(mux, web, "POST /v1/abuse/reports", service.createAbuseReport)
	service.route(mux, webOrDesktop, "POST /v1/support/diagnostics", service.createDiagnosticsReport)
	service.route(mux, web, "POST /v1/support/access", service.redeemSupportAccess)
	service.route(mux, web, "POST /v1/support/access/reply", service.replyToSupportAccess)
	service.route(mux, web, "POST /v1/auth/register", service.register)
	service.route(mux, web, "POST /v1/auth/username/check", service.checkUsername)
	service.route(mux, web, "POST /v1/auth/work-challenge", service.issueWorkChallenge)
	service.route(mux, privateWebRead, "GET /v1/auth/csrf", service.csrf)
	service.route(mux, web, "POST /v1/auth/login", service.login)
	service.route(mux, web, "POST /v1/auth/second-step", service.finishSecondStep)
	service.route(mux, web, "POST /v1/auth/logout", service.logout)
	service.route(mux, privateWebRead, "GET /v1/auth/me", service.me)
	service.route(mux, web, "POST /v1/auth/email/verification/request", service.requestEmailVerification)
	service.route(mux, web, "POST /v1/auth/email/verification/confirm", service.confirmEmailVerification)
	service.route(mux, web, "POST /v1/auth/password/recovery/request", service.requestPasswordRecovery)
	service.route(mux, web, "POST /v1/auth/password/recovery/confirm", service.confirmPasswordRecovery)
	service.route(mux, web, "POST /v1/auth/recovery-code/confirm", service.confirmRecoveryCode)
	service.route(mux, web, "POST /v1/account/reauthenticate", service.reauthenticate)
	service.route(mux, web, "POST /v1/account/reauthenticate/passkey/begin", service.passkeyConfirmBegin)
	service.route(mux, web, "POST /v1/account/reauthenticate/passkey/finish", service.passkeyConfirmFinish)
	service.route(mux, web, "POST /v1/account/email/change/request", service.requestEmailChange)
	service.route(mux, web, "POST /v1/account/email/change/confirm", service.confirmEmailChange)
	service.route(mux, web, "POST /v1/account/username", service.chooseUsername)
	service.route(mux, web, "POST /v1/account/recovery-code", service.replaceRecoveryCode)
	service.route(mux, web, "POST /v1/account/recovery-email", service.startRecoveryEmail)
	service.route(mux, web, "POST /v1/account/recovery-email/confirm", service.confirmRecoveryEmail)
	service.route(mux, web, "DELETE /v1/account/recovery-email", service.removeRecoveryEmail)
	service.route(mux, privateWebRead, "GET /v1/account/notices", service.listAccountNotices)
	service.route(mux, privateWebRead, "GET /v1/account/sessions", service.listAccountSessions)
	service.route(mux, web, "DELETE /v1/account/sessions", service.revokeAllAccountSessions)
	service.route(mux, web, "DELETE /v1/account/sessions/{sessionID}", service.accountSession)
	service.route(mux, privateWebRead, "GET /v1/account/access", service.accountAccess)
	service.route(mux, privateWebRead, "GET /v1/account/bootstrap", service.accountBootstrap)
	service.route(mux, privateWebRead, "GET /v1/account/activity", service.accountActivity)
	service.route(mux, privateWebRead, "GET /v1/account/notifications", service.accountNotificationPreferences)
	service.route(mux, web, "PATCH /v1/account/notifications", service.updateAccountNotificationPreferences)
	service.route(mux, privateWebRead, "GET /v1/account/downloads", service.accountDownloads)
	service.route(mux, web, "POST /v1/account/download-tickets", service.accountDownloadTickets)
	service.route(mux, web, "GET /v1/downloads/{ticket}", service.redeemDownloadTicket)
	service.route(mux, web, "GET /v1/account/support", service.accountSupportTickets)
	service.route(mux, web, "GET /v1/account/support/{ticketID}", service.accountSupportTicket)
	service.route(mux, web, "POST /v1/account/support/{ticketID}/read", service.accountSupportTicketAction("read"))
	service.route(mux, web, "POST /v1/account/support/{ticketID}/reply", service.accountSupportTicketAction("reply"))
	service.route(mux, web, "POST /v1/account/support/{ticketID}/close", service.accountSupportTicketAction("close"))
	service.route(mux, web, "POST /v1/account/support/{ticketID}/reopen", service.accountSupportTicketAction("reopen"))
	service.route(mux, web, "POST /v1/account/support/{ticketID}/attach", service.accountSupportTicketAction("attach"))
	service.route(mux, privateWebRead, "GET /v1/account/desktop-link", service.desktopLinkStatus)
	service.route(mux, web, "POST /v1/account/desktop-link", service.regenerateDesktopLink)
	service.route(mux, web, "DELETE /v1/account/desktop-link", service.cancelDesktopLink)
	service.route(mux, privateWebRead, "GET /v1/account/devices", service.accountDevices)
	service.route(mux, web, "DELETE /v1/account/devices/{deviceID}", service.revokeAccountDevice)
	service.route(mux, web, "PATCH /v1/account/devices/{deviceID}", service.renameAccountDevice)
	service.route(mux, privateWebRead, "GET /v1/account/sync-vault", service.accountSyncVault)
	service.route(mux, web, "DELETE /v1/account/sync-vault", service.removeAccountSyncVault)
	service.route(mux, web, "POST /v1/account/password", service.changePassword)
	service.route(mux, web, "POST /v1/account/password/setup", service.setupPassword)
	service.route(mux, web, "POST /v1/account/password/remove", service.removePassword)
	service.route(mux, web, "POST /v1/account/two-step/begin", service.beginTwoStep)
	service.route(mux, web, "POST /v1/account/two-step/confirm", service.confirmTwoStep)
	service.route(mux, web, "DELETE /v1/account/two-step", service.turnOffTwoStep)
	service.route(mux, web, "POST /v1/account/delete", service.deleteAccount)
	service.route(mux, web, "POST /v1/account/passkey/register/begin", service.passkeyRegisterBegin)
	service.route(mux, web, "POST /v1/account/passkey/register/finish", service.passkeyRegisterFinish)
	service.route(mux, privateWebRead, "GET /v1/account/passkeys", service.listPasskeys)
	service.route(mux, web, "DELETE /v1/account/passkeys", service.deletePasskey)
	service.route(mux, web, "POST /v1/auth/passkey/login/begin", service.passkeyLoginBegin)
	service.route(mux, web, "POST /v1/auth/passkey/login/finish", service.passkeyLoginFinish)

	desktop := routePolicy{audience: audienceDesktopClient}
	service.route(mux, desktop, "POST /v1/desktop/link", service.linkDesktop)
	service.route(mux, desktop, "GET /v1/desktop/status", service.desktopStatus)
	service.route(mux, desktop, "POST /v1/desktop/heartbeat", service.desktopHeartbeat)
	service.route(mux, desktop, "GET /v1/desktop/config", service.desktopConfig)
	service.projectRoute(mux, desktop, "GET /v1/desktop/account", service.desktopAccount)
	service.route(mux, desktop, "GET /v1/desktop/updates", service.desktopUpdate)
	service.route(mux, desktop, "GET /v1/desktop/update-tickets/{ticket}", service.redeemDesktopUpdateTicket)
	service.route(mux, desktop, "DELETE /v1/desktop/connection", service.revokeDesktopConnection)

	pipeline := routePolicy{audience: audienceReleasePipeline}
	service.projectRoute(mux, pipeline, "POST /v1/release-candidates", service.releaseCandidateIngest)

	service.registerBillingRoutes(mux)
	service.registerOIDCRoutes(mux)
	service.registerMailRoutes(mux)
	service.registerSyncRoutes(mux)
	service.registerAdminRoutes(mux)

	service.finishRoutes(mux)
	mux.HandleFunc("/", service.notFound)
	return service.secureMux(mux)
}
