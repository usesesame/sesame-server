package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/activity"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
	"usesesame.app/backend/internal/buildinfo"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/metrics"
	"usesesame.app/backend/internal/notifications"
	"usesesame.app/backend/internal/releases"
	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncsvc/pgstore"
)

const shutdownTimeout = 8 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		slog.Error("Sesame API configuration is invalid", "error", "DATABASE_URL is required")
		os.Exit(1)
	}
	webOrigin, configErr := configuredOrigin("SESAME_WEB_ORIGIN")
	if configErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", configErr)
		os.Exit(1)
	}
	deploymentProfile, deploymentProfileErr := deploymentProfileFromEnvironment()
	if deploymentProfileErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", deploymentProfileErr)
		os.Exit(1)
	}
	backgroundJobsOn, backgroundJobsErr := backgroundJobsEnabled(os.Getenv("SESAME_BACKGROUND_JOBS"))
	if backgroundJobsErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", backgroundJobsErr)
		os.Exit(1)
	}
	stripeClient, billingErr := stripeClientFromEnvironment(os.Getenv, webOrigin, deploymentProfile)
	if billingErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", billingErr)
		os.Exit(1)
	}
	capabilityKeyValue, capabilityKeyErr := capabilitySigningKeyValue(os.Getenv, os.ReadFile)
	var capabilityKey ed25519.PrivateKey
	if capabilityKeyErr == nil {
		capabilityKey, capabilityKeyErr = capabilitySigningKey(capabilityKeyValue)
	}
	if capabilityKeyErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", capabilityKeyErr)
		os.Exit(1)
	}
	releaseCandidateKey, releaseCandidateKeyErr := releaseCandidatePublicKey(os.Getenv("SESAME_RELEASE_CANDIDATE_PUBLIC_KEY"))
	if releaseCandidateKeyErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", releaseCandidateKeyErr)
		os.Exit(1)
	}
	releaseCandidateToken, releaseCandidateTokenErr := releaseCandidateTokenHash(os.Getenv("SESAME_RELEASE_CANDIDATE_TOKEN"))
	if releaseCandidateTokenErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", releaseCandidateTokenErr)
		os.Exit(1)
	}
	artifactDelivery, artifactDeliveryErr := artifactDeliveryFromEnvironment()
	if artifactDeliveryErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", artifactDeliveryErr)
		os.Exit(1)
	}
	supportNotifyEmail, supportNotifyErr := supportNotifyAddress(os.Getenv("SESAME_SUPPORT_NOTIFY_EMAIL"))
	if supportNotifyErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", supportNotifyErr)
		os.Exit(1)
	}
	sessionSecure := envBool("SESAME_SESSION_SECURE", true)
	if strings.HasPrefix(webOrigin, "https://") && !sessionSecure {
		slog.Error("Sesame API configuration is invalid", "error", "Secure session cookies are required for an HTTPS website origin")
		os.Exit(1)
	}
	trustedProxies, trustedProxyWarnings, err := parseTrustedProxies(os.Getenv("SESAME_TRUSTED_PROXIES"))
	if err != nil {
		slog.Error("Sesame API configuration is invalid", "error", err)
		os.Exit(1)
	}
	for _, warning := range trustedProxyWarnings {
		slog.Warn("Sesame API configuration warning", "warning", warning)
	}
	store, err := accounts.OpenService(ctx, databaseURL)
	if err != nil {
		slog.Error("Sesame API could not open the account database", "error", err)
		os.Exit(1)
	}
	defer store.Close()
	pendingMigrations, err := store.PendingMigrations(ctx)
	if err != nil {
		slog.Error("Sesame API could not verify the database schema", "error", err)
		os.Exit(1)
	}
	if len(pendingMigrations) > 0 {
		slog.Error("Sesame API database schema is not current",
			"pending", strings.Join(pendingMigrations, ", "),
			"fix", "run the migrate job for this release before starting the API")
		os.Exit(1)
	}
	var adminService *adminstore.Store
	var adminKey []byte
	adminKeyValue := strings.TrimSpace(os.Getenv("SESAME_ADMIN_ENCRYPTION_KEY"))
	adminOrigin := ""
	adminSecure := envBool("SESAME_ADMIN_SESSION_SECURE", sessionSecure)
	adminIPPepper := strings.TrimSpace(os.Getenv("SESAME_ADMIN_IP_PEPPER"))
	if err := checkAdminIPPepper(adminIPPepper); err != nil {
		slog.Error("Sesame API configuration is invalid", "error", err)
		os.Exit(1)
	}
	registerWorkBits, workErr := workBitsSetting("SESAME_SIGNUP_WORK_BITS", os.Getenv("SESAME_SIGNUP_WORK_BITS"))
	if workErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", workErr)
		os.Exit(1)
	}
	abuseReportWorkBits, workErr := workBitsSetting("SESAME_ABUSE_REPORT_WORK_BITS", os.Getenv("SESAME_ABUSE_REPORT_WORK_BITS"))
	if workErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", workErr)
		os.Exit(1)
	}
	minimumDesktopVersion, latestDesktopVersion, versionErr := desktopVersionBounds(os.Getenv("SESAME_MINIMUM_DESKTOP_VERSION"), os.Getenv("SESAME_LATEST_DESKTOP_VERSION"))
	if versionErr != nil {
		slog.Error("Sesame API configuration is invalid", "error", versionErr)
		os.Exit(1)
	}
	if adminKeyValue != "" {
		var originErr error
		adminOrigin, originErr = configuredOrigin("SESAME_ADMIN_ORIGIN")
		if originErr != nil {
			slog.Error("Sesame admin configuration is invalid", "error", originErr)
			os.Exit(1)
		}
		if err := validateAdminOrigin(adminOrigin, webOrigin); err != nil {
			slog.Error("Sesame admin configuration is invalid", "error", err)
			os.Exit(1)
		}
		parsedKey, keyErr := adminstore.ParseEncryptionKey(adminKeyValue)
		if keyErr != nil {
			slog.Error("Sesame admin configuration is invalid", "error", keyErr)
			os.Exit(1)
		}
		adminKey = parsedKey
		if strings.HasPrefix(adminOrigin, "https://") && !adminSecure {
			slog.Error("Sesame admin configuration is invalid", "error", "Secure admin cookies are required for an HTTPS admin origin")
			os.Exit(1)
		}
		adminService, err = adminstore.Open(ctx, databaseURL, adminKey)
		if err != nil {
			slog.Error("Sesame API could not open the admin database", "error", err)
			os.Exit(1)
		}
		defer adminService.Close()

		if unreadable, checkErr := adminService.UnreadableSecrets(ctx); checkErr != nil {
			slog.Warn("Sesame API could not verify the admin encryption key", "error", checkErr)
		} else if len(unreadable) > 0 {
			slog.Warn("Sesame admin accounts cannot be read with the configured key",
				"accounts", len(unreadable),
				"reason", "SESAME_ADMIN_ENCRYPTION_KEY differs from the key that wrote these MFA secrets",
				"effect", "sign-in for these accounts will fail as though the password were wrong",
				"fix", "restore the original key, or run `adminctl reset <email>` to issue a new setup link")
		}
	} else {
		slog.Warn("Sesame admin API is disabled", "reason", "SESAME_ADMIN_ENCRYPTION_KEY is not configured")
	}
	var keyConfirmed func(context.Context) (bool, error)
	if adminService != nil {
		keyConfirmed = adminService.EncryptionKeyConfirmed
	}
	storedText, err := openStoredText(ctx, store, adminKey, env("SESAME_ENV", ""), os.Getenv("SESAME_ENCRYPT_ADDRESSES"), backgroundJobsOn, keyConfirmed)
	if err != nil {
		slog.Error("Sesame API stored text configuration is invalid", "error", err)
		os.Exit(1)
	}
	if adminService != nil {
		adminService.UseTextSealer(storedText)
	}
	emailSender, outbox, worker, err := buildEmailSender(ctx, store.DB(), adminKey, storedText)
	if err != nil {
		slog.Error("Sesame API email configuration is invalid", "error", err)
		os.Exit(1)
	}
	var twoStep *accounts.TwoStepSealer
	if adminKey != nil {
		twoStep, err = accounts.NewTwoStepSealer(adminKey)
		if err != nil {
			slog.Error("Sesame API two-step sign-in configuration is invalid", "error", err)
			os.Exit(1)
		}
	}
	var jobs []backgroundJob
	if worker != nil {
		jobs = append(jobs, backgroundJob{name: "email", run: worker.Run})
	}
	operationalOutbox, _ := outbox.(httpapi.OperationalOutbox)
	maintenance := httpapi.NewMaintenanceState()
	config := httpapi.Config{
		Version:                   buildinfo.Version,
		Commit:                    buildinfo.Commit,
		DeploymentProfile:         deploymentProfile,
		AllowedOrigin:             webOrigin,
		PublicSiteOrigin:          strings.TrimSuffix(strings.TrimSpace(os.Getenv("SESAME_PUBLIC_SITE_ORIGIN")), "/"),
		SessionSecure:             sessionSecure,
		SessionDomain:             env("SESAME_SESSION_DOMAIN", ""),
		SessionDuration:           30 * 24 * time.Hour,
		Accounts:                  store,
		RegistrationMode:          env("SESAME_REGISTRATION_MODE", "invite"),
		WebBaseURL:                webOrigin,
		EmailSender:               emailSender,
		LiftsEndedRestrictions:    backgroundJobsOn,
		SupportNotifyEmail:        supportNotifyEmail,
		RecentAuthDuration:        10 * time.Minute,
		TrustedProxies:            trustedProxies,
		Passkeys:                  buildPasskeys(webOrigin, env("SESAME_RP_ID", ""), env("SESAME_RP_NAME", "Sesame")),
		TwoStep:                   twoStep,
		StoredText:                storedText,
		Admin:                     adminService,
		AdminOrigin:               adminOrigin,
		AdminSecure:               adminSecure,
		AdminSessionDomain:        strings.TrimSpace(os.Getenv("SESAME_ADMIN_SESSION_DOMAIN")),
		AdminSessionTTL:           8 * time.Hour,
		AdminIPPepper:             adminIPPepper,
		RegisterWorkBits:          registerWorkBits,
		AbuseReportWorkBits:       abuseReportWorkBits,
		SyncOwnerPepper:           strings.TrimSpace(os.Getenv("SESAME_SYNC_OWNER_PEPPER")),
		ChromeExtensionID:         strings.TrimSpace(os.Getenv("SESAME_CHROME_EXTENSION_ID")),
		CapabilitySigningKey:      capabilityKey,
		CapabilityKeyID:           env("SESAME_CAPABILITY_KEY_ID", "capability-v1"),
		MinimumDesktopVersion:     minimumDesktopVersion,
		LatestDesktopVersion:      latestDesktopVersion,
		CapabilityTTL:             5 * time.Minute,
		ReleaseCandidatePublicKey: releaseCandidateKey,
		ReleaseCandidateKeyID:     strings.TrimSpace(os.Getenv("SESAME_RELEASE_CANDIDATE_KEY_ID")),
		ReleaseCandidateTokenHash: releaseCandidateToken,
		DesktopUpdateBaseURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("SESAME_DESKTOP_UPDATE_BASE_URL")), "/"),
		ArtifactDelivery:          artifactDelivery,
		OperationalOutbox:         operationalOutbox,
		Maintenance:               maintenance,
	}
	syncService, err := syncsvc.New(pgstore.New(store.DB()), syncsvc.Config{ReceiptKey: capabilityKey})
	if err != nil {
		slog.Error("Sesame API could not prepare Sync", "error", err)
		os.Exit(1)
	}
	config.Sync = syncService
	config.SyncOwnerPepper, err = openSyncOwnerPepper(ctx, syncService, config.SyncOwnerPepper)
	if err != nil {
		slog.Error("Sesame API could not check SESAME_SYNC_OWNER_PEPPER against the stored vaults", "error", err)
		os.Exit(1)
	}
	jobs = append(jobs, backgroundJob{name: "sync maintenance", run: func(ctx context.Context) {
		syncsvc.RunMaintenance(ctx, syncService, syncsvc.DefaultMaintenanceInterval, func(flagContext context.Context) bool {
			if adminService == nil {
				return false
			}
			value, flagErr := adminService.FeatureFlag(flagContext, "cloud_sync_available")
			return flagErr == nil && value == "true"
		})
	}})
	var entitlingPrices, retiredPrices []string
	if stripeClient != nil {
		entitlingPrices = stripeClient.Prices()
		retiredPrices = stripeClient.RetiredPrices()
	}
	billingStore := billing.NewStore(store.DB(), entitlingPrices...).WithRetiredPrices(retiredPrices...).WithLiveMode(stripeClient != nil && stripeClient.Live()).WithTextSealer(storedText)
	config.Billing = billingStore
	oidcProvider, oidcErr := oidcProviderFromEnvironment(os.Getenv, store.DB(), webOrigin, storedText)
	if oidcErr != nil {
		slog.Error("Sesame API OIDC configuration is invalid", "error", oidcErr)
		os.Exit(1)
	}
	if oidcProvider != nil {
		config.OIDC = oidcProvider
		slog.Info("Sesame OIDC provider is on", "issuer", oidcProvider.Issuer())
	}
	if err := startMail(ctx, os.Getenv, store.DB(), time.Now().UTC(), &config); err != nil {
		slog.Error("Sesame API could not start Mail", "error", err)
		os.Exit(1)
	}
	var billingProvider billing.Provider
	if stripeClient != nil {
		config.Stripe = stripeClient
		billingProvider = stripeClient
		slog.Info("Sesame billing is on", "provider", stripeClient.Summary())
	}
	jobs = append(jobs, backgroundJob{name: "billing maintenance", run: func(ctx context.Context) {
		billingStore.RunMaintenance(ctx, billingProvider, billing.DefaultMaintenanceInterval)
	}})
	if deploymentProfile == httpapi.DeploymentProfileProject {
		tracker := activity.NewTracker("https://api.github.com", "usesesame", []string{"sesame-desktop", "sesame-server", "sesame-website", "sesame-browser-extension"}, nil)
		config.ProjectActivity = tracker
		jobs = append(jobs, backgroundJob{name: "project activity", run: func(ctx context.Context) {
			tracker.Run(ctx, activity.RefreshInterval)
		}})
	}
	jobs = append(jobs, backgroundJob{name: "maintenance", run: func(ctx context.Context) {
		runMaintenance(ctx, store, outbox, maintenance, config.CapabilitySigningKey, config.CapabilityKeyID)
	}})
	if adminService != nil {
		jobs = append(jobs, backgroundJob{name: "stored text encryption", run: func(ctx context.Context) {
			runStoredTextEncryption(ctx, store, adminService.EncryptionKeyConfirmed, time.Hour)
		}})
	}
	jobs = append(jobs, backgroundJob{name: "ended restrictions", run: func(ctx context.Context) {
		runEndedRestrictions(ctx, store.DB(), endedRestrictionsInterval)
	}})
	jobs = append(jobs, backgroundJob{name: "restriction notices", run: func(ctx context.Context) {
		runRestrictionNotices(ctx, store.DB(), endedRestrictionsInterval, restrictionNoticesBudget, httpapi.WithheldRestrictionNews(emailSender, storedText, webOrigin))
	}})
	if backgroundJobsOn {
		maintenancePass(ctx, store, outbox, maintenance, config.CapabilitySigningKey, config.CapabilityKeyID)
	}
	var backgroundJobs sync.WaitGroup
	startBackgroundJobs(ctx, &backgroundJobs, backgroundJobsOn, jobs)
	var adminStats func() sql.DBStats
	if adminService != nil {
		adminStats = adminService.PoolStats
	}
	metricsServer, err := startMetricsServer(strings.TrimSpace(os.Getenv("SESAME_METRICS_ADDR")), &config, store.DB().Stats, adminStats, store.UrgentReportsWaiting)
	if err != nil {
		slog.Error("Sesame API metrics could not start", "error", err)
		os.Exit(1)
	}
	server := newAPIServer(env("SESAME_API_ADDR", "127.0.0.1:8787"), httpapi.New(config))

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			slog.Error("API shutdown failed", "error", err)
		}
		if metricsServer != nil {
			_ = metricsServer.Shutdown(shutdown)
		}
		if !waitForBackgroundJobs(shutdown, &backgroundJobs) {
			slog.Error("Sesame API background jobs did not stop before the shutdown deadline")
		}
	}()

	slog.Info("Sesame API listening", "address", server.Addr, "version", config.Version)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("Sesame API stopped", "error", err)
		os.Exit(1)
	}
	stop()
	<-shutdownDone
}

const urgentReportsTimeout = 2 * time.Second

func startMetricsServer(address string, config *httpapi.Config, accountStats, adminStats func() sql.DBStats, urgentReports func(context.Context) (count, newest int64, err error)) (*http.Server, error) {
	if address == "" {
		return nil, nil
	}
	registry := metrics.New()
	registry.AddPool("accounts", accountStats)
	if adminStats != nil {
		registry.AddPool("admin", adminStats)
	}
	registry.AddCounter("sesame_sync_conflict_retries_total", "Sync updates retried after a serialization conflict or deadlock.", pgstore.ConflictRetries)
	readUrgentReports := func() (count, newest int64, known bool) {
		ctx, cancel := context.WithTimeout(context.Background(), urgentReportsTimeout)
		defer cancel()
		count, newest, err := urgentReports(ctx)
		if err != nil {
			slog.Warn("Sesame API could not count urgent abuse reports", "error", err)
		}
		return count, newest, err == nil
	}
	registry.AddGauge("sesame_urgent_reports_waiting", "Open urgent abuse reports without a recorded decision.", func() (int64, bool) {
		count, _, known := readUrgentReports()
		return count, known
	})
	registry.AddGauge("sesame_urgent_report_newest_timestamp_seconds", "Unix time the newest waiting urgent abuse report arrived, or 0 when none waits.", func() (int64, bool) {
		_, newest, known := readUrgentReports()
		return newest, known
	})
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	config.Metrics = registry
	server := &http.Server{
		Handler:           registry.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Sesame API metrics stopped", "error", err)
		}
	}()
	slog.Info("Sesame API metrics listening", "address", listener.Addr().String())
	server.Addr = listener.Addr().String()
	return server, nil
}

func newAPIServer(address string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      httpapi.RequestDeadline + 5*time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func waitForBackgroundJobs(ctx context.Context, jobs *sync.WaitGroup) bool {
	done := make(chan struct{})
	go func() {
		jobs.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func stripeClientFromEnvironment(getenv func(string) string, webOrigin string, profile httpapi.DeploymentProfile) (*stripe.Client, error) {
	config, enabled, err := stripe.ConfigFromEnvironment(getenv, webOrigin)
	if err != nil || !enabled {
		return nil, err
	}
	if profile != httpapi.DeploymentProfileProject {
		return nil, errors.New("SESAME_STRIPE_SECRET_KEY is set, but billing exists only under SESAME_DEPLOYMENT_PROFILE=project")
	}
	return stripe.New(config, nil)
}

func deploymentProfileFromEnvironment() (httpapi.DeploymentProfile, error) {
	return httpapi.ParseDeploymentProfile(strings.TrimSpace(os.Getenv("SESAME_DEPLOYMENT_PROFILE")))
}

func artifactDeliveryFromEnvironment() (httpapi.ArtifactDelivery, error) {
	baseURL := strings.TrimSpace(os.Getenv("SESAME_ARTIFACT_GATEWAY_URL"))
	rawKey := strings.TrimSpace(os.Getenv("SESAME_ARTIFACT_GATEWAY_SIGNING_KEY"))
	if baseURL == "" && rawKey == "" {
		return nil, nil
	}
	if baseURL == "" || rawKey == "" {
		return nil, errors.New("SESAME_ARTIFACT_GATEWAY_URL and SESAME_ARTIFACT_GATEWAY_SIGNING_KEY must be configured together")
	}
	key, err := base64.RawURLEncoding.DecodeString(rawKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("SESAME_ARTIFACT_GATEWAY_SIGNING_KEY must contain a base64url 32-byte key")
	}
	return httpapi.NewHMACArtifactDelivery(baseURL, key)
}

func releaseCandidatePublicKey(value string) (ed25519.PublicKey, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("SESAME_RELEASE_CANDIDATE_PUBLIC_KEY must contain a base64url 32-byte Ed25519 public key")
	}
	return ed25519.PublicKey(decoded), nil
}

func releaseCandidateTokenHash(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return nil, errors.New("SESAME_RELEASE_CANDIDATE_TOKEN must contain a base64url 32-byte CI secret")
	}
	digest := sha256.Sum256(decoded)
	return digest[:], nil
}

func capabilitySigningKeyValue(getenv func(string) string, readFile func(string) ([]byte, error)) (string, error) {
	inline := getenv("SESAME_CAPABILITY_SIGNING_KEY")
	path := strings.TrimSpace(getenv("SESAME_CAPABILITY_SIGNING_KEY_FILE"))
	if path == "" {
		return inline, nil
	}
	if strings.TrimSpace(inline) != "" {
		return "", errors.New("set SESAME_CAPABILITY_SIGNING_KEY or SESAME_CAPABILITY_SIGNING_KEY_FILE, not both")
	}
	content, err := readFile(path)
	if err != nil {
		return "", errors.New("SESAME_CAPABILITY_SIGNING_KEY_FILE could not be read")
	}
	if len(content) > 1024 {
		return "", errors.New("SESAME_CAPABILITY_SIGNING_KEY_FILE is larger than a signing key")
	}
	return string(content), nil
}

func capabilitySigningKey(value string) (ed25519.PrivateKey, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, errors.New("SESAME_CAPABILITY_SIGNING_KEY must be base64url encoded")
	}
	if len(decoded) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(decoded), nil
	}
	if len(decoded) == ed25519.PrivateKeySize {
		return ed25519.PrivateKey(decoded), nil
	}
	return nil, errors.New("SESAME_CAPABILITY_SIGNING_KEY must contain a 32-byte seed or 64-byte private key")
}

func supportNotifyAddress(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address == "" || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("SESAME_SUPPORT_NOTIFY_EMAIL must be one valid email address")
	}
	return value, nil
}

func storedTextSealer(key []byte, environment string) (*authkit.TextSealer, error) {
	if len(key) == 0 {
		if environment == "development" {
			return nil, nil
		}
		return nil, errors.New("SESAME_ADMIN_ENCRYPTION_KEY is required to encrypt support messages and notices unless SESAME_ENV=development")
	}
	return authkit.NewTextSealer(key)
}

func buildEmailSender(ctx context.Context, db *sql.DB, encryptionKey []byte, storedText *authkit.TextSealer) (httpapi.EmailSender, notifications.Outbox, *notifications.Worker, error) {
	address := strings.TrimSpace(os.Getenv("SESAME_SMTP_ADDR"))
	if address == "" {
		return nil, nil, nil, nil
	}
	if len(encryptionKey) == 0 {
		return nil, nil, nil, errors.New("SESAME_ADMIN_ENCRYPTION_KEY is required to seal email outbox action links")
	}
	sealer, err := notifications.NewActionURLSealer(encryptionKey)
	if err != nil {
		return nil, nil, nil, err
	}
	from := strings.TrimSpace(os.Getenv("SESAME_SMTP_FROM"))
	localCapture := envBool("SESAME_SMTP_ALLOW_INSECURE_LOCAL", false)
	if localCapture && env("SESAME_ENV", "") != "development" {
		return nil, nil, nil, errors.New("SESAME_SMTP_ALLOW_INSECURE_LOCAL is allowed only when SESAME_ENV=development")
	}
	if localCapture && (strings.TrimSpace(os.Getenv("SESAME_SMTP_USERNAME")) != "" || os.Getenv("SESAME_SMTP_PASSWORD") != "") {
		return nil, nil, nil, errors.New("local SMTP capture must not use SMTP credentials")
	}
	var sender *notifications.SMTP
	if localCapture {
		sender, err = notifications.NewSMTPForLocalDevelopment(address, from)
	} else {
		sender, err = notifications.NewSMTP(address, strings.TrimSpace(os.Getenv("SESAME_SMTP_USERNAME")), os.Getenv("SESAME_SMTP_PASSWORD"), from)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	outbox := notifications.NewPostgresOutbox(db, sealer, storedText)
	worker := notifications.NewWorker(outbox, sender, sealer)
	if err := outbox.Ping(ctx); err != nil {
		return nil, nil, nil, err
	}
	return notifications.NewOutboxEmailSender(outbox), outbox, worker, nil
}

func parseTrustedProxies(value string) ([]netip.Prefix, []string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil, nil
	}
	prefixes := make([]netip.Prefix, 0)
	warnings := make([]string, 0)
	for _, raw := range strings.Split(value, ",") {
		raw = strings.TrimSpace(raw)
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return nil, nil, errors.New("SESAME_TRUSTED_PROXIES must contain CIDR ranges")
		}
		prefix = prefix.Masked()
		if prefix.Addr().Is4In6() {
			return nil, nil, errors.New("SESAME_TRUSTED_PROXIES must not contain IPv4-mapped IPv6 ranges")
		}
		if !trustedProxyAddr(prefix.Addr()) || !trustedProxyAddr(lastAddrInPrefix(prefix)) {
			return nil, nil, errors.New("SESAME_TRUSTED_PROXIES must stay inside loopback, private, or link-local addresses")
		}
		if warning := trustedProxyWidthWarning(prefix); warning != "" {
			warnings = append(warnings, warning)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, warnings, nil
}

func trustedProxyWidthWarning(prefix netip.Prefix) string {
	if prefix.Addr().IsLoopback() {
		return ""
	}
	limit := 64
	if prefix.Addr().Is4() {
		limit = 24
	}
	if prefix.Bits() >= limit {
		return ""
	}
	return fmt.Sprintf("trusted proxy range %s is wider than /%d; pin the proxy network if possible", prefix, limit)
}

func trustedProxyAddr(addr netip.Addr) bool {
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
}

func lastAddrInPrefix(prefix netip.Prefix) netip.Addr {
	addr := prefix.Addr()
	raw := addr.As16()
	start := prefix.Bits()
	if addr.Is4() {
		start += 96
	}
	for bit := start; bit < 128; bit++ {
		raw[bit/8] |= 1 << (7 - bit%8)
	}
	if addr.Is4() {
		var raw4 [4]byte
		copy(raw4[:], raw[12:])
		return netip.AddrFrom4(raw4)
	}
	return netip.AddrFrom16(raw)
}

const dailyTotalsBudget = 30 * time.Second

type maintenanceStore interface {
	accounts.MaintenanceStore
	DB() *sql.DB
	RecordDailyTotalsNow(context.Context) error
}

func runMaintenance(ctx context.Context, store maintenanceStore, outbox notifications.Outbox, maintenance *httpapi.MaintenanceState, capabilityKey ed25519.PrivateKey, capabilityKeyID string) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			maintenancePass(ctx, store, outbox, maintenance, capabilityKey, capabilityKeyID)
		}
	}
}

func runStoredTextEncryption(ctx context.Context, store *accounts.PostgresStore, keyConfirmed func(context.Context) (bool, error), interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if confirmed, err := keyConfirmed(ctx); err != nil || !confirmed {
				slog.Warn("Sesame API did not encrypt older support messages and notices",
					"reason", "no admin account confirms that SESAME_ADMIN_ENCRYPTION_KEY is the right key", "error", err)
			} else if count, err := store.SealStoredText(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("Sesame API could not encrypt older support messages and notices", "error", err)
			} else if count > 0 {
				slog.Info("Sesame encrypted older support messages and notices", "count", count)
			}
		}
	}
}

const (
	endedRestrictionsInterval = time.Minute
	restrictionNoticesBudget  = 30 * time.Second
)

func runEndedRestrictions(ctx context.Context, db *sql.DB, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		lifted, failed, err := adminstore.LiftEndedRestrictions(ctx, db, time.Now().UTC())
		if err != nil && ctx.Err() == nil {
			slog.Warn("Sesame API could not lift every ended restriction and will try again", "failed", failed, "error", err)
		}
		if lifted > 0 {
			slog.Info("lifted ended restrictions", "count", lifted)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runRestrictionNotices(ctx context.Context, db *sql.DB, interval, budget time.Duration, tell adminstore.RestrictionTeller) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		passContext, cancel := context.WithTimeout(ctx, budget)
		_, unsent, err := adminstore.SendOwedNotices(passContext, db, tell)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("Sesame API could not send every owed restriction notice and will try again", "failed", unsent, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var maintenanceBudget = 30 * time.Second

type backgroundJob struct {
	name string
	run  func(context.Context)
}

func backgroundJobsEnabled(value string) (bool, error) {
	switch strings.TrimSpace(value) {
	case "", "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("SESAME_BACKGROUND_JOBS must be on or off, not %q", value)
}

func startBackgroundJobs(ctx context.Context, group *sync.WaitGroup, enabled bool, jobs []backgroundJob) {
	if !enabled {
		names := make([]string, 0, len(jobs))
		for _, job := range jobs {
			names = append(names, job.name)
		}
		slog.Warn("Sesame API background jobs are off", "reason", "SESAME_BACKGROUND_JOBS is off", "skipped", strings.Join(names, ", "))
		return
	}
	for _, job := range jobs {
		group.Add(1)
		go func() {
			defer group.Done()
			job.run(ctx)
		}()
	}
}

func maintenancePass(ctx context.Context, store maintenanceStore, outbox notifications.Outbox, maintenance *httpapi.MaintenanceState, capabilityKey ed25519.PrivateKey, capabilityKeyID string) {
	purgeContext, cancel := context.WithTimeout(ctx, maintenanceBudget)
	runMaintenanceOnce(purgeContext, store, outbox, maintenance, capabilityKey, capabilityKeyID)
	cancel()
	totalsContext, cancelTotals := context.WithTimeout(ctx, dailyTotalsBudget)
	defer cancelTotals()
	if err := store.RecordDailyTotalsNow(totalsContext); err != nil {
		slog.Warn("Sesame API could not record the daily totals", "error", err)
	}
}

func runMaintenanceOnce(ctx context.Context, store maintenanceStore, outbox notifications.Outbox, maintenance *httpapi.MaintenanceState, capabilityKey ed25519.PrivateKey, capabilityKeyID string) {
	status := httpapi.OperationalReady
	if err := store.PurgeExpired(ctx); err != nil {
		slog.Warn("Sesame API could not purge expired security records", "error", err)
		status = httpapi.OperationalDegraded
	}
	if outbox != nil {
		if n, err := outbox.PurgeDeliveredOlderThan(ctx, 7*24*time.Hour); err != nil {
			slog.Warn("Sesame API could not purge delivered email outbox records", "error", err)
			status = httpapi.OperationalDegraded
		} else if n > 0 {
			slog.Info("purged delivered email outbox records", "count", n)
		}
		if n, err := outbox.PurgeFailedOlderThan(ctx, 7*24*time.Hour); err != nil {
			slog.Warn("Sesame API could not purge failed email outbox records", "error", err)
			status = httpapi.OperationalDegraded
		} else if n > 0 {
			slog.Info("purged failed email outbox records", "count", n)
		}
	}
	status = verifyAuditChain(ctx, store.DB(), capabilityKey, capabilityKeyID, status)
	maintenance.Record(status, time.Now().UTC())
}

func verifyAuditChain(ctx context.Context, db *sql.DB, capabilityKey ed25519.PrivateKey, capabilityKeyID string, status httpapi.OperationalStatus) httpapi.OperationalStatus {
	report, err := adminstore.VerifyAuditChain(ctx, db)
	if err != nil {
		slog.Warn("Sesame API could not verify the admin audit chain", "error", err)
		return httpapi.OperationalDegraded
	}
	if !report.Verified {
		slog.Warn("Sesame API detected a broken admin audit chain", "seq", report.FirstBreak.Seq, "row", report.FirstBreak.ID, "reason", report.FirstBreak.Reason)
		return httpapi.OperationalDegraded
	}
	publicKey, ok := capabilityKey.Public().(ed25519.PublicKey)
	if !ok {
		slog.Warn("Sesame API cannot verify admin audit checkpoints", "reason", "capability signing key is missing")
		return httpapi.OperationalDegraded
	}
	checkpoints, err := adminstore.VerifyAuditCheckpoints(ctx, db, publicKey, capabilityKeyID)
	if err != nil {
		slog.Warn("Sesame API could not verify admin audit checkpoints", "error", err)
		return httpapi.OperationalDegraded
	}
	if !checkpoints.Verified {
		slog.Warn("Sesame API detected an invalid admin audit checkpoint", "reason", checkpoints.FirstBreak)
		return httpapi.OperationalDegraded
	}
	checkpoint, err := adminstore.CheckpointAuditChain(ctx, db, capabilityKey, capabilityKeyID)
	if err != nil {
		slog.Warn("Sesame API could not write an admin audit checkpoint", "error", err)
		return httpapi.OperationalDegraded
	}
	if checkpoint != nil {
		slog.Info("wrote admin audit checkpoint",
			"coverSeq", checkpoint.CoverSeq,
			"chainHash", hex.EncodeToString(checkpoint.ChainHash),
			"keyId", checkpoint.KeyID,
			"signature", hex.EncodeToString(checkpoint.Signature))
	}
	return status
}

func buildPasskeys(origin, rpID, rpName string) *webauthn.WebAuthn {
	if origin == "" {
		return nil
	}
	if rpID == "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Hostname() == "" {
			slog.Warn("passkey sign-in disabled: could not derive relying-party id", "origin", origin)
			return nil
		}
		rpID = parsed.Hostname()
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: rpName,
		RPOrigins:     []string{origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
	if err != nil {
		slog.Warn("passkey sign-in disabled", "error", err)
		return nil
	}
	return wa
}

func envBool(name string, fallback bool) bool {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	return value == "1" || value == "true" || value == "TRUE"
}

const minimumAdminIPPepperLength = 32

func workBitsSetting(name, raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	bits, err := strconv.Atoi(raw)
	if err != nil || bits < 0 || bits > 28 {
		return 0, fmt.Errorf("%s must be a whole number from 0 to 28", name)
	}
	if bits == 0 {
		return httpapi.WorkProofOff, nil
	}
	return bits, nil
}

func checkAdminIPPepper(pepper string) error {
	if pepper == "" {
		return errors.New("SESAME_ADMIN_IP_PEPPER is required because addresses and identities in rate-limit keys and audit entries are hashed with it")
	}
	if len(pepper) < minimumAdminIPPepperLength {
		return fmt.Errorf("SESAME_ADMIN_IP_PEPPER must be at least %d characters, because a short pepper lets someone reverse the hashed addresses", minimumAdminIPPepperLength)
	}
	return nil
}

func desktopVersionBounds(minimum, latest string) (string, string, error) {
	if minimum == "" {
		minimum = "0.1.0"
	}
	if latest == "" {
		latest = minimum
	}
	parsedMinimum, err := releases.ParseVersion(minimum)
	if err != nil || len(parsedMinimum.Prerelease) > 0 {
		return "", "", fmt.Errorf("SESAME_MINIMUM_DESKTOP_VERSION %q must be a release version such as 0.6.0", minimum)
	}
	parsedLatest, err := releases.ParseVersion(latest)
	if err != nil || len(parsedLatest.Prerelease) > 0 {
		return "", "", fmt.Errorf("SESAME_LATEST_DESKTOP_VERSION %q must be a release version such as 0.6.0", latest)
	}
	if parsedLatest.Compare(parsedMinimum) < 0 {
		return "", "", fmt.Errorf("SESAME_LATEST_DESKTOP_VERSION %s is older than SESAME_MINIMUM_DESKTOP_VERSION %s", latest, minimum)
	}
	return minimum, latest, nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// The account and admin portals are separate origins on purpose. If they
// collapse into one, any account-portal script can reach the admin API with a
// valid Origin and CSRF token, which is the boundary the portals are built on.
func validateAdminOrigin(adminOrigin, webOrigin string) error {
	if adminOrigin == "" || webOrigin == "" || adminOrigin != webOrigin {
		return nil
	}
	return errors.New("SESAME_ADMIN_ORIGIN must differ from SESAME_WEB_ORIGIN")
}

func configuredOrigin(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", errors.New(name + " is required")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New(name + " must be an absolute origin without credentials, a path, query, or fragment")
	}
	loopbackHTTP := parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1")
	if parsed.Scheme != "https" && !loopbackHTTP {
		return "", errors.New(name + " must use HTTPS (HTTP is allowed only for loopback development)")
	}
	return strings.TrimSuffix(parsed.String(), "/"), nil
}

type syncOwnerKeyBinder interface {
	BindOwnerKeyCheck(ctx context.Context, check string) error
	HasVaults(ctx context.Context) (bool, error)
}

func openSyncOwnerPepper(ctx context.Context, binder syncOwnerKeyBinder, pepper string) (string, error) {
	if pepper == "" {
		return "", nil
	}
	if len(pepper) < httpapi.SyncOwnerPepperMinimumLength {
		slog.Warn("Sesame Sync stays closed because SESAME_SYNC_OWNER_PEPPER is too short", "minimumLength", httpapi.SyncOwnerPepperMinimumLength)
		return pepper, nil
	}
	err := binder.BindOwnerKeyCheck(ctx, httpapi.SyncOwnerKeyCheck(pepper))
	if errors.Is(err, syncsvc.ErrOwnerKeyMismatch) {
		exists, existsErr := binder.HasVaults(ctx)
		if existsErr != nil {
			return "", existsErr
		}
		fix := "restore the SESAME_SYNC_OWNER_PEPPER the stored vaults were saved with"
		if !exists {
			fix = "restore the earlier SESAME_SYNC_OWNER_PEPPER, or stop every API process, confirm no synced vault exists, delete the row in sesame_sync3_owner_key_check and start every API process with the new value"
		}
		slog.Error("Sesame Sync stays closed because SESAME_SYNC_OWNER_PEPPER differs from the value this database first used", "vaultsExist", exists, "fix", fix)
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return pepper, nil
}
