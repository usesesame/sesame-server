package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/pgpcheck"
	"usesesame.app/backend/internal/unsubscribe"
)

const (
	mailInternalAuthHeader   = "X-Sesame-Mail-Secret"
	minMailInternalSecretLen = 32
	maxMailPGPBodyBytes      = 96 * 1024
	maxMTAHookBodyBytes      = 64 * 1024
	maxMailPreferencesBytes  = 1024
	maxMailKeyPinsBodyBytes  = 2*pgpcheck.MaxSealedMessageBytes + 8*1024
	maxMailKeyBackupBytes    = 2*pgpcheck.MaxSealedKeyBytes + 1024
	maxMailUnsubscribeBytes  = 4 * 1024
	mailUnsubscribePerHour   = 30
)

type MailUnsubscriber interface {
	Send(ctx context.Context, rawURL string) error
}

type mailUnsubscribeRequest struct {
	URL string `json:"url"`
}

type mailKeyPinsRequest struct {
	Version *int64  `json:"version"`
	Sealed  *string `json:"sealed"`
}

type mailKeyBackupRequest struct {
	Version     *int64  `json:"version"`
	Fingerprint *string `json:"fingerprint"`
	Sealed      *string `json:"sealed"`
}

type mailKeyBackupRemoval struct {
	Version *int64 `json:"version"`
}

type mailPreferencesRequest struct {
	RemoteImages    *string                   `json:"remoteImages"`
	SummaryCards    *bool                     `json:"summaryCards"`
	ComposeMode     optionalJSONField[string] `json:"composeMode"`
	UndoSendSeconds optionalJSONField[int]    `json:"undoSendSeconds"`
	Version         *int64                    `json:"version"`
}

type optionalJSONField[T any] struct {
	present bool
	value   *T
}

func (field *optionalJSONField[T]) UnmarshalJSON(data []byte) error {
	field.present = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	field.value = &value
	return nil
}

func (field optionalJSONField[T]) nullWhenPresent() bool {
	return field.present && field.value == nil
}

type mailActivateRequest struct {
	LocalPart string `json:"localPart"`
}

type mailPGPKeyRequest struct {
	PublicKey string `json:"publicKey"`
}

type mailAliasCreateRequest struct {
	LocalPart string `json:"localPart"`
	Domain    string `json:"domain,omitempty"`
}

type mailDomainCreateRequest struct {
	Domain string `json:"domain"`
}

type mailAppPasswordCreateRequest struct {
	Label string `json:"label"`
}

type mailAppPasswordVerifyRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

func (a *api) mailRoute(mux *http.ServeMux, policy routePolicy, pattern string, handler http.HandlerFunc) {
	if a.config.MailDir == nil {
		return
	}
	a.route(mux, policy, pattern, handler)
}

func (a *api) registerMailRoutes(mux *http.ServeMux) {
	mailAPI := routePolicy{audience: audienceMailAPI}
	mailInternal := routePolicy{audience: audienceMailInternal}
	wkdPublic := routePolicy{audience: audiencePublicMetadata}

	a.mailRoute(mux, mailAPI, "POST /v1/mail/mailbox", a.mailActivateMailbox)
	a.mailRoute(mux, mailAPI, "GET /v1/mail/mailbox", a.mailGetMailbox)
	a.mailRoute(mux, mailAPI, "PUT /v1/mail/pgp-key", a.mailRegisterPGPKey)
	a.mailRoute(mux, mailAPI, "GET /v1/mail/preferences", a.mailGetPreferences)
	a.mailRoute(mux, mailAPI, "PUT /v1/mail/preferences", a.mailUpdatePreferences)
	a.mailRoute(mux, mailAPI, "GET /v1/mail/key-pins", a.mailGetKeyPins)
	a.mailRoute(mux, mailAPI, "PUT /v1/mail/key-pins", a.mailPutKeyPins)
	a.mailRoute(mux, mailAPI, "GET /v1/mail/key-backup", a.mailGetKeyBackup)
	a.mailRoute(mux, mailAPI, "PUT /v1/mail/key-backup", a.mailPutKeyBackup)
	a.mailRoute(mux, mailAPI, "DELETE /v1/mail/key-backup", a.mailRemoveKeyBackup)
	a.mailRoute(mux, mailAPI, "POST /v1/mail/aliases", a.mailClaimAlias)
	a.mailRoute(mux, mailAPI, "DELETE /v1/mail/aliases/{aliasID}", a.mailDisableAlias)
	a.mailRoute(mux, mailAPI, "POST /v1/mail/domains", a.mailClaimDomain)
	a.mailRoute(mux, mailAPI, "POST /v1/mail/domains/{domainID}/verify", a.mailVerifyDomain)
	a.mailRoute(mux, mailAPI, "DELETE /v1/mail/domains/{domainID}", a.mailDeleteDomain)
	a.mailRoute(mux, mailAPI, "GET /v1/mail/app-passwords", a.mailListAppPasswords)
	a.mailRoute(mux, mailAPI, "POST /v1/mail/app-passwords", a.mailCreateAppPassword)
	a.mailRoute(mux, mailAPI, "DELETE /v1/mail/app-passwords/{passwordID}", a.mailRevokeAppPassword)
	a.mailRoute(mux, mailAPI, "POST /v1/mail/unsubscribe", a.mailOneClickUnsubscribe)

	a.mailRoute(mux, mailInternal, "GET /v1/internal/mail/directory/subject/{subject}", a.mailInternalLookupSubject)
	a.mailRoute(mux, mailInternal, "GET /v1/internal/mail/directory/recipient", a.mailInternalLookupRecipient)
	a.mailRoute(mux, mailInternal, "POST /v1/internal/mail/directory/app-password/verify", a.mailInternalVerifyAppPassword)
	a.mailRoute(mux, mailInternal, "POST /v1/internal/mail/mta-hook", a.mailInternalMTAHook)
	a.mailRoute(mux, mailInternal, "POST /v1/internal/mail/feedback", a.mailInternalFeedback)
	a.mailRoute(mux, mailInternal, "GET /v1/internal/mail/deletions", a.mailInternalListDeletions)
	a.mailRoute(mux, mailInternal, "DELETE /v1/internal/mail/deletions/{deletionID}", a.mailInternalForgetDeletion)
	a.mailRoute(mux, mailInternal, "POST /v1/internal/mail/deletions/leftovers", a.mailInternalCountLeftovers)
	a.projectRoute(mux, mailInternal, "POST /v1/internal/mail/health", a.mailInternalRecordHealth)

	a.mailRoute(mux, wkdPublic, "GET /.well-known/openpgpkey/policy", a.mailWKDPolicy)
	a.mailRoute(mux, wkdPublic, "GET /.well-known/openpgpkey/{first}/{second}", a.mailWKDTwoSegment)
	a.mailRoute(mux, wkdPublic, "GET /.well-known/openpgpkey/{domain}/hu/{hash}", a.mailWKDAdvancedKey)
}

type mailCaller struct {
	accountID          string
	securityGeneration int64
	authenticatedAt    time.Time
}

func (c mailCaller) confirmedRecently() bool {
	return time.Since(c.authenticatedAt) <= sessionConfirmationTTL
}

type mailKeyBackupReply struct {
	maildir.KeyBackup
	NeedsConfirmation bool `json:"needsConfirmation"`
}

func writeMailConfirmationRequired(response http.ResponseWriter) {
	writeError(response, http.StatusForbidden, "confirmation_required", "Sign out of Mail and sign in again to confirm it's you.")
}

func (a *api) mailAccountIDForRequest(response http.ResponseWriter, request *http.Request) (string, bool) {
	caller, ok := a.mailCallerForRequest(response, request)
	return caller.accountID, ok
}

func (a *api) mailCallerForRequest(response http.ResponseWriter, request *http.Request) (mailCaller, bool) {
	authHeader := strings.TrimSpace(request.Header.Get("Authorization"))
	if authHeader != "" {
		if !strings.HasPrefix(authHeader, "Bearer ") || len(authHeader) <= len("Bearer ") {
			writeError(response, http.StatusUnauthorized, "invalid_bearer_token", "Bearer access token is invalid.")
			return mailCaller{}, false
		}
		if a.config.OIDC == nil {
			writeError(response, http.StatusUnauthorized, "oidc_not_configured", "Bearer authentication is unavailable.")
			return mailCaller{}, false
		}
		rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		verified, err := a.config.OIDC.VerifyAccessToken(request.Context(), rawToken, a.config.MailDir.OIDCClientID())
		if err != nil || verified.AccountID == "" {
			writeError(response, http.StatusUnauthorized, "invalid_bearer_token", "Bearer access token is invalid or expired.")
			return mailCaller{}, false
		}
		return mailCaller{accountID: verified.AccountID, securityGeneration: verified.SecurityGeneration, authenticatedAt: verified.AuthTime}, true
	}
	if !a.requireAccounts(response) {
		return mailCaller{}, false
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return mailCaller{}, false
	}
	if user.Suspended {
		writeError(response, http.StatusLocked, "account_suspended", "This Sesame account is suspended.")
		return mailCaller{}, false
	}
	return mailCaller{accountID: user.ID, securityGeneration: session.SecurityGeneration, authenticatedAt: session.AuthenticatedAt}, true
}

func (a *api) requireMailInternalSecret(response http.ResponseWriter, request *http.Request) bool {
	expected := strings.TrimSpace(a.config.MailInternalSecret)
	if len(expected) < minMailInternalSecretLen {
		writeError(response, http.StatusUnauthorized, "unauthorized", "Internal mail authentication is not configured.")
		return false
	}
	if !secretMatches(expected, request.Header.Get(mailInternalAuthHeader)) {
		writeError(response, http.StatusUnauthorized, "unauthorized", "Internal mail credentials are invalid.")
		return false
	}
	return true
}

func secretMatches(expected, provided string) bool {
	provided = strings.TrimSpace(provided)
	return len(expected) >= minMailInternalSecretLen && subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func writeMailDirError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrPasswordWorkBusy):
		writePasswordWorkBusy(response)
	case errors.Is(err, maildir.ErrAccountChanged):
		writeMailConfirmationRequired(response)
	case errors.Is(err, maildir.ErrAccountSuspended):
		writeError(response, http.StatusLocked, "account_suspended", "This Sesame account is suspended.")
	case errors.Is(err, maildir.ErrEmailUnverified):
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your Sesame account email address first.")
	case errors.Is(err, maildir.ErrUsernameRequired):
		writeError(response, http.StatusConflict, "username_required", "Choose a username for your Sesame account first.")
	case errors.Is(err, maildir.ErrInvitationRequired):
		writeError(response, http.StatusForbidden, "mail_invitation_required", "Sesame Mail is open by invitation for now.")
	case errors.Is(err, maildir.ErrMailboxNameMismatch):
		writeError(response, http.StatusConflict, "mailbox_name_mismatch", "Your mailbox opens on your username.")
	case errors.Is(err, maildir.ErrPaidPlanRequired):
		writeError(response, http.StatusForbidden, "paid_mail_plan_required", "A paid Sesame Mail plan is required for this feature.")
	case errors.Is(err, maildir.ErrNotFound):
		writeError(response, http.StatusNotFound, "mail_not_found", "The requested mail resource was not found.")
	case errors.Is(err, maildir.ErrPreferencesChanged):
		writeError(response, http.StatusConflict, "mail_preferences_changed", "Mail settings changed in another window. Reload them and try again.")
	case errors.Is(err, maildir.ErrKeyPinsChanged):
		writeError(response, http.StatusConflict, "mail_key_pins_changed", "Saved keys changed on another device. Reload them and try again.")
	case errors.Is(err, maildir.ErrKeyBackupChanged):
		writeError(response, http.StatusConflict, "mail_key_backup_changed", "The key backup changed on another device. Reload it and try again.")
	case errors.Is(err, maildir.ErrKeyBackupOtherKey):
		writeError(response, http.StatusConflict, "mail_key_backup_other_key", "The backup is not for your current mail key.")
	case errors.Is(err, maildir.ErrKeyBackupNotAccepted):
		writeError(response, http.StatusBadRequest, "mail_key_backup_invalid", "The key backup is not locked with a passphrase as required.")
	case errors.Is(err, maildir.ErrConflict):
		writeError(response, http.StatusConflict, "mail_conflict", "That mail address or domain is already in use.")
	case errors.Is(err, maildir.ErrNamesUnavailable):
		response.Header().Set("Retry-After", "60")
		writeError(response, http.StatusServiceUnavailable, "mail_names_unavailable", "New mail addresses can't be created right now. Try again later.")
	case errors.Is(err, maildir.ErrLimitReached):
		writeError(response, http.StatusConflict, "mail_limit_reached", "Your mailbox has reached its configured limit.")
	case errors.Is(err, maildir.ErrInvalidLocalPart):
		writeError(response, http.StatusBadRequest, "invalid_local_part", "Choose a valid mailbox address local part.")
	case errors.Is(err, maildir.ErrInvalidDomain):
		writeError(response, http.StatusBadRequest, "invalid_domain", "Provide a valid mail domain.")
	case errors.Is(err, maildir.ErrInvalidLabel):
		writeError(response, http.StatusBadRequest, "invalid_label", "Provide a valid label.")
	case errors.Is(err, maildir.ErrDNSVerificationFailed):
		writeError(response, http.StatusConflict, "dns_verification_failed", "The required DNS TXT verification record was not found.")
	case errors.Is(err, maildir.ErrInvalidInput):
		writeError(response, http.StatusBadRequest, "invalid_mail_request", "The mail request input is invalid.")
	case errors.Is(err, pgpcheck.ErrOversizedKey):
		writeError(response, http.StatusBadRequest, "pgp_key_oversized", "The OpenPGP public key exceeds the size limit.")
	case errors.Is(err, pgpcheck.ErrPrivateKeyMaterial):
		writeError(response, http.StatusBadRequest, "pgp_private_key_forbidden", "Private OpenPGP key material must never be uploaded.")
	case errors.Is(err, pgpcheck.ErrInvalidArmor):
		writeError(response, http.StatusBadRequest, "pgp_invalid_armor", "The OpenPGP public key armor is invalid.")
	case errors.Is(err, pgpcheck.ErrInvalidChecksum):
		writeError(response, http.StatusBadRequest, "pgp_invalid_checksum", "The OpenPGP public key checksum is invalid.")
	case errors.Is(err, pgpcheck.ErrMalformedPacket):
		writeError(response, http.StatusBadRequest, "pgp_malformed_key", "The OpenPGP public key packet structure is invalid.")
	case errors.Is(err, pgpcheck.ErrWeakKeyAlgorithm):
		writeError(response, http.StatusBadRequest, "pgp_weak_algorithm", "The OpenPGP public key uses a weak algorithm or hash.")
	case errors.Is(err, pgpcheck.ErrMissingEncryptionKey):
		writeError(response, http.StatusBadRequest, "pgp_missing_encryption_key", "The OpenPGP public key does not contain an active encryption subkey.")
	case errors.Is(err, pgpcheck.ErrRevokedKey):
		writeError(response, http.StatusBadRequest, "pgp_key_revoked", "The OpenPGP public key is revoked.")
	case errors.Is(err, pgpcheck.ErrExpiredKey):
		writeError(response, http.StatusBadRequest, "pgp_key_expired", "The OpenPGP public key is expired.")
	case errors.Is(err, pgpcheck.ErrMissingSelfSignature), errors.Is(err, pgpcheck.ErrInvalidSignature):
		writeError(response, http.StatusBadRequest, "pgp_invalid_signature", "The OpenPGP public key self-signature could not be verified.")
	default:
		writeError(response, http.StatusInternalServerError, "mail_error", "Sesame Mail could not complete that request.")
	}
}

type mailboxAnswer struct {
	maildir.Mailbox
	Billing bool `json:"billing"`
}

func (a *api) mailActivateMailbox(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-activate", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailActivateRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "Mailbox activation details could not be read.") {
		return
	}
	mb, created, err := a.config.MailDir.ActivateMailbox(request.Context(), accountID, input.LocalPart)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(response, status, mailboxAnswer{Mailbox: mb, Billing: a.billingAvailable()})
}

func (a *api) mailGetMailbox(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-read", 120, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	mb, err := a.config.MailDir.GetMailbox(request.Context(), accountID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, mailboxAnswer{Mailbox: mb, Billing: a.billingAvailable()})
}

func (a *api) mailOneClickUnsubscribe(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-unsubscribe", 30, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	if a.config.MailUnsubscribe == nil {
		writeError(response, http.StatusServiceUnavailable, "unsubscribe_unavailable", "One-click unsubscribe is not available.")
		return
	}
	if _, err := a.config.MailDir.GetMailbox(request.Context(), accountID); err != nil {
		writeMailDirError(response, err)
		return
	}
	var input mailUnsubscribeRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "The unsubscribe request could not be read.", maxMailUnsubscribeBytes) {
		return
	}
	if _, err := unsubscribe.ValidateURL(input.URL); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_unsubscribe_url", "This unsubscribe link cannot be used.")
		return
	}
	if !a.allowIdentity(response, request, "mail-unsubscribe", accountID, mailUnsubscribePerHour, time.Hour) {
		return
	}
	if err := a.config.MailUnsubscribe.Send(request.Context(), input.URL); err != nil {
		writeError(response, http.StatusBadGateway, "unsubscribe_failed", "The sender did not accept the request.")
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) mailGetPreferences(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-read", 120, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	prefs, err := a.config.MailDir.GetPreferences(request.Context(), accountID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, prefs)
}

func (a *api) mailUpdatePreferences(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-preferences-write", 30, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailPreferencesRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "Mail settings could not be read.", maxMailPreferencesBytes) {
		return
	}
	if input.RemoteImages == nil || input.SummaryCards == nil || input.Version == nil || input.ComposeMode.nullWhenPresent() || input.UndoSendSeconds.nullWhenPresent() {
		writeError(response, http.StatusBadRequest, "invalid_mail_request", "Mail settings could not be read.")
		return
	}
	next := maildir.Preferences{
		RemoteImages: *input.RemoteImages,
		SummaryCards: *input.SummaryCards,
		Version:      *input.Version,
	}
	if input.ComposeMode.value == nil || input.UndoSendSeconds.value == nil {
		stored, err := a.config.MailDir.GetPreferences(request.Context(), accountID)
		if err != nil {
			writeMailDirError(response, err)
			return
		}
		next.ComposeMode = stored.ComposeMode
		next.UndoSendSeconds = stored.UndoSendSeconds
	}
	if input.ComposeMode.value != nil {
		next.ComposeMode = *input.ComposeMode.value
	}
	if input.UndoSendSeconds.value != nil {
		next.UndoSendSeconds = *input.UndoSendSeconds.value
	}
	prefs, err := a.config.MailDir.UpdatePreferences(request.Context(), accountID, next)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, prefs)
}

func (a *api) mailGetKeyPins(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-read", 120, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	pins, err := a.config.MailDir.GetKeyPins(request.Context(), accountID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, pins)
}

func (a *api) mailPutKeyPins(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-key-pins-write", 60, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailKeyPinsRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "Saved keys could not be read.", maxMailKeyPinsBodyBytes) {
		return
	}
	if input.Version == nil || input.Sealed == nil {
		writeError(response, http.StatusBadRequest, "invalid_mail_request", "Saved keys could not be read.")
		return
	}
	pins, err := a.config.MailDir.PutKeyPins(request.Context(), accountID, *input.Version, *input.Sealed)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, pins)
}

func (a *api) mailGetKeyBackup(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-key-backup-read", 30, time.Minute) {
		return
	}
	caller, ok := a.mailCallerForRequest(response, request)
	if !ok {
		return
	}
	backup, err := a.config.MailDir.GetKeyBackup(request.Context(), caller.accountID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	reply := mailKeyBackupReply{KeyBackup: backup}
	if backup.Sealed != nil && !caller.confirmedRecently() {
		reply.Sealed = nil
		reply.NeedsConfirmation = true
	}
	writeJSON(response, http.StatusOK, reply)
}

func (a *api) mailPutKeyBackup(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-key-backup-write", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailKeyBackupRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "The key backup could not be read.", maxMailKeyBackupBytes) {
		return
	}
	if input.Version == nil || input.Fingerprint == nil || input.Sealed == nil {
		writeError(response, http.StatusBadRequest, "invalid_mail_request", "The key backup could not be read.")
		return
	}
	backup, err := a.config.MailDir.PutKeyBackup(request.Context(), accountID, *input.Version, *input.Fingerprint, *input.Sealed)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, backup)
}

func (a *api) mailRemoveKeyBackup(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-key-backup-write", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailKeyBackupRemoval
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "The key backup could not be read.", 1024) {
		return
	}
	if input.Version == nil {
		writeError(response, http.StatusBadRequest, "invalid_mail_request", "The key backup could not be read.")
		return
	}
	backup, err := a.config.MailDir.RemoveKeyBackup(request.Context(), accountID, *input.Version)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, backup)
}

func (a *api) mailRegisterPGPKey(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-pgp-key", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailPGPKeyRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "OpenPGP key request could not be read.", maxMailPGPBodyBytes) {
		return
	}
	mb, err := a.config.MailDir.RegisterPublicKey(request.Context(), accountID, input.PublicKey)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, mb)
}

func (a *api) mailClaimAlias(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-alias-write", 30, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailAliasCreateRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "Alias details could not be read.") {
		return
	}
	alias, err := a.config.MailDir.ClaimAlias(request.Context(), accountID, input.LocalPart, input.Domain)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusCreated, alias)
}

func (a *api) mailDisableAlias(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-alias-write", 30, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	aliasID := strings.TrimSpace(request.PathValue("aliasID"))
	if err := a.config.MailDir.DisableAlias(request.Context(), accountID, aliasID); err != nil {
		writeMailDirError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) mailClaimDomain(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-domain-write", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	var input mailDomainCreateRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "Domain details could not be read.") {
		return
	}
	domain, err := a.config.MailDir.ClaimCustomDomain(request.Context(), accountID, input.Domain)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusCreated, domain)
}

func (a *api) mailVerifyDomain(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-domain-verify", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	domainID := strings.TrimSpace(request.PathValue("domainID"))
	domain, err := a.config.MailDir.VerifyCustomDomain(request.Context(), accountID, domainID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, domain)
}

func (a *api) mailDeleteDomain(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-domain-write", 20, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	domainID := strings.TrimSpace(request.PathValue("domainID"))
	if err := a.config.MailDir.DeleteCustomDomain(request.Context(), accountID, domainID); err != nil {
		writeMailDirError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) mailListAppPasswords(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-app-password-read", 60, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	items, err := a.config.MailDir.ListAppPasswords(request.Context(), accountID)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"appPasswords": items})
}

func (a *api) mailCreateAppPassword(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-app-password-write", 20, time.Minute) {
		return
	}
	caller, ok := a.mailCallerForRequest(response, request)
	if !ok {
		return
	}
	var input mailAppPasswordCreateRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "App password details could not be read.") {
		return
	}
	if !caller.confirmedRecently() {
		writeMailConfirmationRequired(response)
		return
	}
	created, err := a.config.MailDir.CreateAppPassword(request.Context(), caller.accountID, caller.securityGeneration, input.Label)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	a.tellAboutMailAppPassword(request.Context(), caller.accountID)
	writeJSON(response, http.StatusCreated, created)
}

func (a *api) tellAboutMailAppPassword(ctx context.Context, accountID string) {
	user, _, err := a.config.Accounts.FindByID(ctx, accountID)
	if err != nil {
		requestLog(ctx).Warn("Sesame security notification could not be sent", "kind", "security-mail-app-password")
		return
	}
	a.sendSecurityNotification(ctx, user, "security-mail-app-password", "An app password was made for your Sesame Mail", "Another mail app can now read and send your mail with a new app password.")
}

func (a *api) mailRevokeAppPassword(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "mail-app-password-write", 30, time.Minute) {
		return
	}
	accountID, ok := a.mailAccountIDForRequest(response, request)
	if !ok {
		return
	}
	passwordID := strings.TrimSpace(request.PathValue("passwordID"))
	if err := a.config.MailDir.RevokeAppPassword(request.Context(), accountID, passwordID); err != nil {
		writeMailDirError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) mailInternalLookupSubject(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	subject := strings.TrimSpace(request.PathValue("subject"))
	rec, err := a.config.MailDir.LookupDirectoryBySubject(request.Context(), subject)
	if err != nil {
		if errors.Is(err, maildir.ErrNotFound) || errors.Is(err, maildir.ErrAccountSuspended) || errors.Is(err, maildir.ErrEmailUnverified) {
			writeError(response, http.StatusNotFound, "directory_entry_not_found", "Mailbox directory entry was not found.")
			return
		}
		writeError(response, http.StatusInternalServerError, "directory_lookup_failed", "Directory lookup failed.")
		return
	}
	writeJSON(response, http.StatusOK, rec)
}

func (a *api) mailInternalLookupRecipient(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	address := strings.TrimSpace(request.URL.Query().Get("address"))
	rec, err := a.config.MailDir.LookupDirectoryByRecipient(request.Context(), address)
	if err != nil {
		if errors.Is(err, maildir.ErrRecentlySuspended) {
			writeError(response, http.StatusLocked, "recipient_unavailable", "Mail for this recipient can't be accepted right now. Try again later.")
			return
		}
		if errors.Is(err, maildir.ErrNotFound) || errors.Is(err, maildir.ErrAccountSuspended) || errors.Is(err, maildir.ErrEmailUnverified) {
			writeError(response, http.StatusNotFound, "directory_entry_not_found", "Recipient directory entry was not found.")
			return
		}
		writeError(response, http.StatusInternalServerError, "directory_lookup_failed", "Directory lookup failed.")
		return
	}
	writeJSON(response, http.StatusOK, rec)
}

func (a *api) mailInternalVerifyAppPassword(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	var input mailAppPasswordVerifyRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "App password verification request could not be read.") {
		return
	}
	rec, err := a.config.MailDir.VerifyAppPassword(request.Context(), input.Login, input.Password)
	if err != nil {
		if errors.Is(err, accounts.ErrPasswordWorkBusy) {
			writePasswordWorkBusy(response)
			return
		}
		if errors.Is(err, maildir.ErrAppPasswordInvalid) || errors.Is(err, maildir.ErrAccountSuspended) || errors.Is(err, maildir.ErrEmailUnverified) || errors.Is(err, maildir.ErrNotFound) {
			writeError(response, http.StatusUnauthorized, "invalid_credentials", "App password authentication failed.")
			return
		}
		writeError(response, http.StatusInternalServerError, "app_password_verify_failed", "App password verification failed.")
		return
	}
	writeJSON(response, http.StatusOK, rec)
}

func (a *api) mailInternalMTAHook(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(response, http.StatusUnsupportedMediaType, "json_required", "Send MTA hook payloads as JSON.")
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxMTAHookBodyBytes)
	var hookReq maildir.MTAHookRequest
	decoder := json.NewDecoder(request.Body)
	if err := decoder.Decode(&hookReq); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_mta_hook", "MTA hook payload could not be decoded.")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(response, http.StatusBadRequest, "invalid_mta_hook", "MTA hook payload contained trailing data.")
		return
	}
	decision, err := a.config.MailDir.EvaluateMTAHook(request.Context(), hookReq)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "mta_hook_failed", "MTA hook evaluation failed.")
		return
	}
	writeJSON(response, http.StatusOK, decision)
}

func (a *api) mailInternalFeedback(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	var input maildir.DeliveryFeedback
	if !decodeJSONBodyWith(response, request, &input, "invalid_mail_request", "Delivery feedback payload could not be read.") {
		return
	}
	res, err := a.config.MailDir.RecordDeliveryFeedback(request.Context(), input)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, res)
}

func setWKDPublicHeaders(response http.ResponseWriter) {
	response.Header().Del("Access-Control-Allow-Credentials")
	response.Header().Del("Vary")
	response.Header().Set("Access-Control-Allow-Origin", "*")
	response.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
}

func (a *api) mailWKDPolicy(response http.ResponseWriter, request *http.Request) {
	setWKDPublicHeaders(response)
	if !a.allowRequest(response, request, "mail-wkd", 300, time.Minute) {
		return
	}
	response.Header().Set("Content-Type", "text/plain; charset=utf-8")
	response.Header().Set("Cache-Control", "public, max-age=300")
	response.WriteHeader(http.StatusOK)
}

func (a *api) mailWKDTwoSegment(response http.ResponseWriter, request *http.Request) {
	setWKDPublicHeaders(response)
	first := strings.ToLower(strings.TrimSpace(request.PathValue("first")))
	second := strings.TrimSpace(request.PathValue("second"))
	if first == "hu" {
		host := request.Host
		if splitHost, _, err := net.SplitHostPort(host); err == nil {
			host = splitHost
		}
		domain := strings.ToLower(strings.TrimSpace(host))
		domain = strings.TrimPrefix(domain, "openpgpkey.")
		a.serveWKDKey(response, request, domain, second)
		return
	}
	if strings.EqualFold(second, "policy") {
		hosted, err := a.config.MailDir.IsHostedWKDPolicyDomain(request.Context(), first)
		if err != nil || !hosted {
			writeError(response, http.StatusNotFound, "not_found", "The requested API endpoint does not exist.")
			return
		}
		a.mailWKDPolicy(response, request)
		return
	}
	writeError(response, http.StatusNotFound, "not_found", "The requested API endpoint does not exist.")
}

func (a *api) mailWKDAdvancedKey(response http.ResponseWriter, request *http.Request) {
	a.serveWKDKey(response, request, request.PathValue("domain"), request.PathValue("hash"))
}

func (a *api) serveWKDKey(response http.ResponseWriter, request *http.Request, domain, hash string) {
	setWKDPublicHeaders(response)
	if !a.allowRequest(response, request, "mail-wkd", 300, time.Minute) {
		return
	}
	keyBytes, err := a.config.MailDir.LookupWKDKey(request.Context(), domain, hash)
	if errors.Is(err, maildir.ErrNotFound) {
		writeError(response, http.StatusNotFound, "wkd_key_not_found", "No OpenPGP public key was found for that address.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "wkd_lookup_failed", "The key lookup failed. Try again later.")
		return
	}
	response.Header().Set("Content-Type", "application/octet-stream")
	response.Header().Set("Cache-Control", "public, max-age=300")
	response.WriteHeader(http.StatusOK)
	_, _ = io.Copy(response, bytes.NewReader(keyBytes))
}
