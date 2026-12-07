package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncv3http"
)

const syncRateWindow = time.Minute

func (a *api) registerSyncRoutes(mux *http.ServeMux) {
	sync := routePolicy{audience: audienceDesktopClient}
	transfer := routePolicy{audience: audienceDesktopClient, streamsBody: true}
	a.route(mux, sync, "GET /v1/sync/state", a.syncState)
	a.route(mux, sync, "POST /v1/sync/vault", a.syncCreateVault)
	a.route(mux, sync, "GET /v1/sync/device-list", a.syncDeviceList)
	a.route(mux, sync, "GET /v1/sync/devices", a.syncDevices)
	a.route(mux, sync, "POST /v1/sync/pairings", a.syncBeginPairing)
	a.route(mux, sync, "GET /v1/sync/pairings/mine", a.syncPairingStatus)
	a.route(mux, sync, "POST /v1/sync/pairings/{deviceId}/answer", a.syncAnswerPairing)
	a.route(mux, sync, "POST /v1/sync/pairings/mine/confirm", a.syncConfirmPairing)
	a.route(mux, sync, "DELETE /v1/sync/pairings/{deviceId}", a.syncCancelPairing)
	a.route(mux, sync, "POST /v1/sync/devices", a.syncApprove)
	a.route(mux, sync, "POST /v1/sync/devices/remove", a.syncRemove)
	a.route(mux, sync, "POST /v1/sync/devices/key", a.syncUpgradeKey)
	a.route(mux, sync, "POST /v1/sync/devices/rotate", a.syncRotate)
	a.route(mux, sync, "GET /v1/sync/key-package", a.syncKeyPackage)
	a.route(mux, sync, "POST /v1/sync/activate", a.syncActivate)
	a.route(mux, transfer, "POST /v1/sync/snapshots", a.syncUpload)
	a.route(mux, sync, "GET /v1/sync/headers", a.syncHeaders)
	a.route(mux, transfer, "GET /v1/sync/snapshot", a.syncDownload)
	a.route(mux, sync, "POST /v1/sync/checkpoints", a.syncPutCheckpoint)
	a.route(mux, sync, "GET /v1/sync/checkpoints", a.syncCheckpoints)
	a.route(mux, sync, "POST /v1/sync/reset", a.syncReset)
}

func (a *api) syncHandler() *syncv3http.Handler {
	if a.config.Sync == nil || !syncOwnerPepperUsable(a.config.SyncOwnerPepper) {
		return nil
	}
	a.syncOnce.Do(func() {
		a.sync = syncv3http.New(a.config.Sync, hostedSyncHost{api: a})
	})
	return a.sync
}

func (a *api) withSync(response http.ResponseWriter, request *http.Request, serve func(*syncv3http.Handler) http.HandlerFunc) {
	handler := a.syncHandler()
	if handler == nil {
		writeError(response, http.StatusForbidden, "sync_unavailable", "Sesame Sync is not available.")
		return
	}
	enabled, unreadable := a.syncFlagState(request.Context())
	if unreadable {
		writeTemporarilyUnavailable(response, "sync_unavailable", "Sesame Sync is temporarily unavailable.")
		return
	}
	if !enabled {
		writeError(response, http.StatusForbidden, "sync_unavailable", "Sesame Sync is not available.")
		return
	}
	serve(handler)(response, request)
}

func (a *api) syncFlagState(ctx context.Context) (enabled, unreadable bool) {
	if a.config.Admin == nil {
		return false, false
	}
	return a.syncFlag.read(time.Now(), func() (bool, bool) {
		value, err := a.config.Admin.FeatureFlag(ctx, "cloud_sync_available")
		if err != nil {
			return false, !errors.Is(err, adminstore.ErrNotFound)
		}
		return value == "true", false
	})
}

func (a *api) syncState(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.State })
}

func (a *api) syncCreateVault(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc {
		return func(response http.ResponseWriter, request *http.Request) {
			caller := &syncCaller{}
			a.emailingSyncChange(h.CreateVault, syncVaultCreatedEmail)(response, request.WithContext(context.WithValue(request.Context(), syncCallerKey{}, caller)))
			a.dropVaultOfDeletedAccount(context.WithoutCancel(request.Context()), caller.accountID)
		}
	})
}

type syncCallerKey struct{}

type syncCaller struct {
	accountID string
}

type syncChangeEmail struct {
	kind, subject, body string
	success             int
}

var (
	syncVaultCreatedEmail = syncChangeEmail{
		kind: "security-sync-device-added", subject: "A device was added to Sesame Sync", success: http.StatusCreated,
		body: "A device turned on Sesame Sync for your account and created your synced vault. If it wasn't one of yours, delete the synced vault in your Sesame account.",
	}
	syncDeviceAddedEmail = syncChangeEmail{
		kind: "security-sync-device-added", subject: "A device was added to Sesame Sync", success: http.StatusCreated,
		body: "One of your devices added a new device to your synced vault. The new device can read the passwords in it.",
	}
	syncDeviceRemovedEmail = syncChangeEmail{
		kind: "security-sync-device-removed", subject: "A device was removed from Sesame Sync", success: http.StatusNoContent,
		body: "A device was removed from your synced vault and can no longer sync with it.",
	}
	syncVaultResetEmail = syncChangeEmail{
		kind: "security-sync-vault-reset", subject: "Your synced vault was reset", success: http.StatusNoContent,
		body: "One of your devices deleted the encrypted copy of your vault kept by Sesame Sync. The vault on each of your devices was not changed.",
	}
)

func (a *api) emailingSyncChange(serve http.HandlerFunc, email syncChangeEmail) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		caller, shared := request.Context().Value(syncCallerKey{}).(*syncCaller)
		if !shared {
			caller = &syncCaller{}
			request = request.WithContext(context.WithValue(request.Context(), syncCallerKey{}, caller))
		}
		outcome := &syncOutcome{ResponseWriter: response}
		serve(outcome, request)
		if outcome.status != email.success || caller.accountID == "" {
			return
		}
		ctx := context.WithoutCancel(request.Context())
		user, _, err := a.config.Accounts.FindByID(ctx, caller.accountID)
		if err != nil {
			requestLog(ctx).Warn("Sesame Sync change email could not find the account", "kind", email.kind)
			return
		}
		a.sendSecurityNotification(ctx, user, email.kind, email.subject, email.body)
	}
}

func (a *api) dropVaultOfDeletedAccount(ctx context.Context, accountID string) {
	if accountID == "" {
		return
	}
	if _, _, err := a.config.Accounts.FindByID(ctx, accountID); errors.Is(err, accounts.ErrNotFound) {
		a.sweepDeletedAccountSyncVault(ctx, accountID)
	}
}

func (a *api) syncDeviceList(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.DeviceList })
}

func (a *api) syncDevices(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Devices })
}

func (a *api) syncBeginPairing(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.BeginPairing })
}

func (a *api) syncPairingStatus(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.PairingStatus })
}

func (a *api) syncAnswerPairing(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.AnswerPairing })
}

func (a *api) syncConfirmPairing(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.ConfirmPairing })
}

func (a *api) syncCancelPairing(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.CancelPairing })
}

func (a *api) syncApprove(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc {
		return a.emailingSyncChange(h.Approve, syncDeviceAddedEmail)
	})
}

func (a *api) syncRemove(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc {
		return a.emailingSyncChange(h.Remove, syncDeviceRemovedEmail)
	})
}

func (a *api) syncUpgradeKey(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.UpgradeKey })
}

func (a *api) syncRotate(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Rotate })
}

func (a *api) syncKeyPackage(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.KeyPackage })
}

func (a *api) syncActivate(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Activate })
}

func (a *api) syncUpload(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Upload })
}

func (a *api) syncHeaders(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Headers })
}

func (a *api) syncDownload(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Download })
}

func (a *api) syncPutCheckpoint(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.PutCheckpoint })
}

func (a *api) syncCheckpoints(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc { return h.Checkpoints })
}

func (a *api) syncReset(response http.ResponseWriter, request *http.Request) {
	a.withSync(response, request, func(h *syncv3http.Handler) http.HandlerFunc {
		return a.emailingSyncChange(h.Reset, syncVaultResetEmail)
	})
}

type syncLimit struct {
	perIP, perAccount, perDevice int
	needsEntitlement             bool
}

var syncLimits = map[string]syncLimit{
	"state":           {200, 120, 60, false},
	"vault":           {30, 10, 5, true},
	"device-list":     {200, 60, 30, false},
	"devices":         {200, 60, 30, false},
	"pairing-begin":   {30, 10, 5, true},
	"pairing-mine":    {200, 120, 60, false},
	"pairing-answer":  {60, 20, 10, false},
	"pairing-confirm": {60, 20, 10, false},
	"pairing-cancel":  {60, 20, 10, false},
	"approve":         {60, 20, 10, true},
	"remove":          {60, 20, 10, false},
	"rotate":          {60, 20, 10, false},
	"device-key":      {60, 20, 10, false},
	"key-package":     {90, 30, 15, false},
	"activate":        {60, 20, 10, false},
	"upload":          {180, 60, 30, true},
	"headers":         {300, 120, 60, false},
	"download":        {300, 120, 60, false},
	"checkpoint-put":  {60, 60, 30, false},
	"checkpoints":     {200, 60, 30, false},
	"reset":           {10, 5, 3, false},
}

type hostedSyncHost struct {
	api *api
}

func (host hostedSyncHost) Authenticate(response http.ResponseWriter, request *http.Request, operation string) (syncsvc.Caller, bool) {
	a := host.api
	limit, known := syncLimits[operation]
	if !known {
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Sesame Sync is temporarily unavailable.")
		return syncsvc.Caller{}, false
	}
	if !a.requireAccounts(response) {
		return syncsvc.Caller{}, false
	}
	if !a.allowRequest(response, request, "sync-"+operation, limit.perIP, syncRateWindow) {
		return syncsvc.Caller{}, false
	}
	connection, ok := a.desktopConnectionForRequest(response, request)
	if !ok {
		return syncsvc.Caller{}, false
	}
	if !a.allowKeyed(response, request, "sync-"+operation+":device:"+connection.DeviceID, limit.perDevice, syncRateWindow) {
		return syncsvc.Caller{}, false
	}
	if !a.allowKeyed(response, request, "sync-"+operation+":account:"+connection.AccountID, limit.perAccount, syncRateWindow) {
		return syncsvc.Caller{}, false
	}
	if limit.needsEntitlement && !a.syncEntitled(response, request, connection.AccountID) {
		return syncsvc.Caller{}, false
	}
	if caller, ok := request.Context().Value(syncCallerKey{}).(*syncCaller); ok {
		caller.accountID = connection.AccountID
	}
	token := strings.TrimPrefix(request.Header.Get("Authorization"), "Sesame ")
	return syncsvc.Caller{OwnerKey: syncOwnerKey(a.config.SyncOwnerPepper, connection.AccountID), TokenDeviceID: connection.DeviceID, Token: token}, true
}

type syncEntitlementStore interface {
	SyncAccess(context.Context, string) (accounts.SyncAccess, error)
	AccountAccess(context.Context, string) (accounts.Access, error)
}

const (
	syncNoPlanMessage          = "This account has no Sesame Sync plan. Your synced vault can still be downloaded, and devices can still be removed."
	syncPaymentDueMessage      = "The last payment for Sesame Sync did not go through. Update your payment method in your account to keep syncing. Your synced vault can still be downloaded."
	syncEmailUnverifiedMessage = "Verify the email address of this Sesame account to use Sesame Sync. Your synced vault can still be downloaded."
)

func (a *api) syncEntitled(response http.ResponseWriter, request *http.Request, accountID string) bool {
	store, ok := a.config.Accounts.(syncEntitlementStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Sesame Sync is temporarily unavailable.")
		return false
	}
	if !a.projectProfile() {
		access, err := store.AccountAccess(request.Context(), accountID)
		if err != nil {
			writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Sesame Sync is temporarily unavailable.")
			return false
		}
		if !access.DownloadsAllowed {
			writeError(response, http.StatusPaymentRequired, "sync_not_entitled",
				"This account's Sesame subscription is not active. Your synced vault stays available to download and to remove devices from.")
			return false
		}
		return true
	}
	access, err := store.SyncAccess(request.Context(), accountID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Sesame Sync is temporarily unavailable.")
		return false
	}
	switch {
	case access.Allowed:
		return true
	case access.Denial == accounts.SyncDeniedPaymentDue:
		writeError(response, http.StatusPaymentRequired, "sync_payment_due", syncPaymentDueMessage)
	case access.Denial == accounts.SyncDeniedEmailUnverified:
		writeError(response, http.StatusPaymentRequired, "sync_not_entitled", syncEmailUnverifiedMessage)
	default:
		writeError(response, http.StatusPaymentRequired, "sync_not_entitled", syncNoPlanMessage)
	}
	return false
}

var errSyncVaultUnreachable = errors.New("synced vaults exist, but Sync has no usable owner key secret to find this account's vault")

func (a *api) deleteAccountSyncVault(ctx context.Context, accountID string) error {
	if a.config.Sync == nil {
		return nil
	}
	if !syncOwnerPepperUsable(a.config.SyncOwnerPepper) {
		exists, err := a.config.Sync.HasVaults(ctx)
		if err != nil {
			return err
		}
		if exists {
			requestLog(ctx).Error("Sesame could not delete a synced vault because synced vaults exist and SESAME_SYNC_OWNER_PEPPER is missing, too short or not the one they were saved with")
			return errSyncVaultUnreachable
		}
		return nil
	}
	err := a.config.Sync.AdminReset(ctx, syncOwnerKey(a.config.SyncOwnerPepper, accountID))
	if errors.Is(err, syncsvc.ErrNotFound) {
		return nil
	}
	return err
}

func (a *api) pauseVaultCreationForDeletion(ctx context.Context) (func(), error) {
	if a.config.Sync == nil || syncOwnerPepperUsable(a.config.SyncOwnerPepper) {
		return func() {}, nil
	}
	return a.config.Sync.PauseVaultCreation(ctx)
}

func (a *api) sweepDeletedAccountSyncVault(ctx context.Context, accountID string) {
	if err := a.deleteAccountSyncVault(ctx, accountID); err != nil {
		requestLog(ctx).Warn("Sesame Sync vault of a deleted account could not be removed", "error", err)
	}
}

type syncOutcome struct {
	http.ResponseWriter
	status int
}

func (outcome *syncOutcome) WriteHeader(status int) {
	if outcome.status == 0 {
		outcome.status = status
	}
	outcome.ResponseWriter.WriteHeader(status)
}

func (outcome *syncOutcome) Write(body []byte) (int, error) {
	if outcome.status == 0 {
		outcome.status = http.StatusOK
	}
	return outcome.ResponseWriter.Write(body)
}

func (outcome *syncOutcome) Unwrap() http.ResponseWriter {
	return outcome.ResponseWriter
}
