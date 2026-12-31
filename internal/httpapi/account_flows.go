package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/releases"
)

const (
	emailVerificationTTL   = 24 * time.Hour
	passwordRecoveryTTL    = 30 * time.Minute
	emailChangeTTL         = 30 * time.Minute
	downloadTicketTTL      = 5 * time.Minute
	sessionConfirmationTTL = 5 * time.Minute
	passwordResetPath      = "/reset-password"
)

type EmailSender interface {
	SendAccountEmail(context.Context, AccountEmail) error
}

type TransactionalEmailSender interface {
	SendAccountEmailTx(context.Context, *sql.Tx, AccountEmail) error
}

type AccountEmail struct {
	Kind             string
	To               string
	AccountID        string
	CopyTo           string
	ActionURL        string
	ExpiresAt        time.Time
	Subject          string
	Body             string
	SupportMessageID string
	SuspensionReason string
	Discard          bool
}

type tokenRequest struct {
	Token string `json:"token"`
}

type verificationRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

type recoveryRequest struct {
	Email    string `json:"email"`
	Username string `json:"username,omitempty"`
}

type recoveryConfirmRequest struct {
	Token        string `json:"token"`
	NewPassword  string `json:"newPassword"`
	Code         string `json:"code,omitempty"`
	RecoveryCode string `json:"recoveryCode,omitempty"`
}

type emailChangeRequest struct {
	NewEmail string `json:"newEmail"`
}

type reauthenticateRequest struct {
	Password string `json:"password"`
	Code     string `json:"code,omitempty"`
}

type notificationPreferencesRequest struct {
	BetaReleases         bool `json:"betaReleases"`
	SupportReplies       bool `json:"supportReplies"`
	ProductAnnouncements bool `json:"productAnnouncements"`
}

type downloadTicketRequest struct {
	ReleaseID string `json:"releaseId"`
	Platform  string `json:"platform"`
}

func (a *api) registrationStatus(response http.ResponseWriter, request *http.Request) {
	mode := a.runtimeRegistrationMode(request.Context())
	_, securityReady := a.config.Accounts.(accounts.AccountSecurityStore)
	writeJSON(response, http.StatusOK, map[string]any{
		"mode":                   mode,
		"enabled":                mode != "closed" && securityReady,
		"requiresInvite":         mode == "invite",
		"emailDeliveryAvailable": a.config.EmailSender != nil,
	})
}

func (a *api) requestEmailVerification(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "email-verification") {
		return
	}
	if request.ContentLength > 0 || len(request.TransferEncoding) > 0 {
		writeError(response, http.StatusUnsupportedMediaType, "request_body_not_supported", "This request does not accept a body.")
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	if a.config.EmailSender == nil {
		writeError(response, http.StatusServiceUnavailable, "email_delivery_unavailable", "Account email is temporarily unavailable.")
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	if user.EmailVerified || user.Username != "" {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	if !a.allowIdentity(response, request, "email-verification", user.ID, identityMailLimit, identityMailWindow) {
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	expiresAt := time.Now().Add(emailVerificationTTL)
	if err != nil || store.CreateEmailVerification(request.Context(), user.ID, tokenHash, expiresAt) != nil {
		writeError(response, http.StatusServiceUnavailable, "email_verification_unavailable", "Email verification is temporarily unavailable.")
		return
	}
	if err := a.sendAccountEmail(request.Context(), false, "verify-email", user.Email, token, expiresAt); err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_delivery_unavailable", "Account email is temporarily unavailable.")
		return
	}
	response.WriteHeader(http.StatusAccepted)
}

func (a *api) confirmEmailVerification(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "email-verification-confirm") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	var input verificationRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_verification", "That verification request could not be read.") {
		return
	}
	if !validActionToken(input.Token) || len(input.Password) > 1024 {
		writeError(response, http.StatusBadRequest, "invalid_verification", "That verification link is invalid or expired.")
		return
	}
	token, sessionHash, tokenErr := accounts.NewSessionToken()
	now := time.Now().UTC()
	if tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "email_verification_unavailable", "Email verification is temporarily unavailable.")
		return
	}
	user, err := store.VerifyEmail(request.Context(), accounts.TokenSessionRotation{
		TokenHash:        accounts.HashSessionToken(input.Token),
		SessionTokenHash: sessionHash,
		SessionExpiresAt: now.Add(a.config.SessionDuration),
		SessionLabel:     browserLabel(request),
		AuthenticatedAt:  now,
		ConfirmPassword:  input.Password,
	})
	if errors.Is(err, accounts.ErrTokenExpired) {
		writeError(response, http.StatusBadRequest, "verification_expired", "That verification link is invalid or expired.")
		return
	}
	if a.refusedAsSuspended(response, request, err) {
		return
	}
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		writePasswordWorkBusy(response)
		return
	}
	if errors.Is(err, accounts.ErrPasswordIncorrect) {
		writeError(response, http.StatusUnauthorized, "incorrect_password", "That is not the password chosen when this account was created. Check it, or choose a new password instead.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_verification_unavailable", "Email verification is temporarily unavailable.")
		return
	}
	setupRequired, err := store.CredentialSetupRequired(request.Context(), user.ID)
	if err != nil {
		setupRequired = false
	}
	a.setSessionCookie(response, token)
	writeJSON(response, http.StatusOK, map[string]any{"user": user, "credentialSetupRequired": setupRequired})
}

func (a *api) requestPasswordRecovery(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "password-recovery") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	var input recoveryRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "Recovery details could not be read.") {
		return
	}
	if input.Username != "" {
		a.requestPasswordRecoveryByName(response, request, input)
		return
	}
	email, valid := normalizedEmail(input.Email)
	if !valid {
		// Keep the response identical to a missing account.
		response.WriteHeader(http.StatusAccepted)
		return
	}
	if a.config.EmailSender == nil {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	// Keyed by the target address; a 429 here would disclose recent activity for that address.
	if known, _, isKnown := a.knownBrowserForAccount(request, email, time.Now(), a.config.Accounts.FindByEmail); isKnown {
		if !a.identityWithinBudget(request, "password-recovery-known-browser", known.budgetIdentity(), identityMailLimit, identityMailWindow) {
			response.WriteHeader(http.StatusAccepted)
			return
		}
	} else if !a.identityWithinBudget(request, "password-recovery", email, identityMailLimit, identityMailWindow) {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	if !a.identityWithinBudget(request, "password-recovery-peer", email+"\x00"+a.clientLimitKey(request), recoveryPeerLimit, identityMailWindow) {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	expiresAt := time.Now().Add(passwordRecoveryTTL)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	user, found, err := store.CreatePasswordRecovery(request.Context(), email, tokenHash, expiresAt)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	// Delivery failures are deliberately not reflected: the response must not reveal whether the address has an account.
	_ = a.sendAccountEmail(request.Context(), !found, "recover-password", user.Email, token, expiresAt)
	response.WriteHeader(http.StatusAccepted)
}

func (a *api) confirmPasswordRecovery(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "password-recovery-confirm") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	var input recoveryConfirmRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_recovery", "Recovery details could not be read.") {
		return
	}
	if !validActionToken(input.Token) || !validPassword(input.NewPassword) {
		writeError(response, http.StatusBadRequest, "invalid_recovery", "That recovery link is invalid, expired, or the new password is too short.")
		return
	}
	if refuseCommonPassword(response, input.NewPassword) {
		return
	}
	passwordHash, err := hashPassword(response, request, input.NewPassword)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	token, sessionHash, tokenErr := accounts.NewSessionToken()
	now := time.Now().UTC()
	if err != nil || tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	rotation := accounts.TokenPasswordRotation{
		TokenHash: accounts.HashSessionToken(input.Token), PasswordHash: passwordHash,
		SessionTokenHash: sessionHash, SessionExpiresAt: now.Add(a.config.SessionDuration),
		SessionLabel: browserLabel(request), AuthenticatedAt: now,
	}
	nextCode, ok := a.secondStepForReset(response, request, input, &rotation)
	if !ok {
		return
	}
	user, err := store.ResetPasswordAndRotateSession(request.Context(), rotation)
	if errors.Is(err, accounts.ErrSecondStepRequired) {
		writeError(response, http.StatusForbidden, "second_step_required", secondStepRequiredMessage)
		return
	}
	if errors.Is(err, accounts.ErrRecoveryCodeRequired) {
		writeError(response, http.StatusForbidden, "recovery_code_required", "This account signs in only with a passkey. Enter its recovery code to set a password.")
		return
	}
	if errors.Is(err, accounts.ErrRecoveryCodeInvalid) {
		writeRecoveryCodeWrong(response)
		return
	}
	if errors.Is(err, accounts.ErrTokenExpired) {
		writeError(response, http.StatusBadRequest, "recovery_expired", "That recovery link is invalid or expired.")
		return
	}
	if a.refusedAsSuspended(response, request, err) {
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	a.setSessionCookie(response, token)
	a.recordAccountEvent(request.Context(), user.ID, "password_recovered", browserLabel(request), nil)
	outcome := "Other website sessions were signed out and every passkey on the account was removed."
	if rotation.TwoStepCodeAccepted {
		outcome = "Other website sessions were signed out."
	}
	a.sendSecurityNotification(request.Context(), user, "security-password-changed", "Your Sesame account password changed", "Your Sesame website-account password was reset. "+outcome)
	body := map[string]any{"user": user, "otherSessionsRevoked": true, "passkeysKept": rotation.TwoStepCodeAccepted}
	if nextCode != "" {
		a.reportProtectionEnded(request, user, "Your recovery code was used to reset your password, so the extra sign-in protection was turned off.")
		body["twoStepTurnedOff"] = true
		if user.Username != "" {
			body["recoveryCode"] = nextCode
		}
	}
	writeJSON(response, http.StatusOK, body)
}

func (a *api) secondStepForReset(response http.ResponseWriter, request *http.Request, input recoveryConfirmRequest, rotation *accounts.TokenPasswordRotation) (string, bool) {
	if input.Code == "" && input.RecoveryCode == "" {
		return "", true
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return "", false
	}
	accountID, err := store.AccountForPasswordRecovery(request.Context(), rotation.TokenHash, rotation.AuthenticatedAt)
	if errors.Is(err, accounts.ErrTokenExpired) {
		writeError(response, http.StatusBadRequest, "recovery_expired", "That recovery link is invalid or expired.")
		return "", false
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return "", false
	}
	method, err := store.TwoStepMethod(request.Context(), accountID)
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return "", false
	}
	if method == "" {
		return "", true
	}
	if input.RecoveryCode != "" {
		codeHash, next, nextHash, ok := a.recoveryCodeAttempt(response, request, "password-recovery-code", accountID, input.RecoveryCode)
		rotation.RecoveryCodeHash, rotation.NextRecoveryCodeHash = codeHash, nextHash
		return next, ok
	}
	if method == accounts.TwoStepCode {
		rotation.TwoStepCodeAccepted = a.useTwoStepCode(response, request, accountID, input.Code)
		return "", rotation.TwoStepCodeAccepted
	}
	return "", true
}

func (a *api) reauthenticate(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "reauthenticate") {
		return
	}
	user, _, tokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	// The cheapest password oracle in the API for anyone holding a stolen session cookie.
	if !a.allowIdentity(response, request, "reauthenticate", user.ID, identityGuessLimit, identityGuessWindow) {
		return
	}
	var input reauthenticateRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "Authentication details could not be read.") {
		return
	}
	_, passwordHash, err := a.config.Accounts.FindByID(request.Context(), user.ID)
	if errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your account password is incorrect.")
		return
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	matched, decided := checkPassword(response, request, passwordHash, input.Password)
	if !decided {
		return
	}
	if !matched {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your account password is incorrect.")
		return
	}
	if !a.passSecondStep(response, request, user.ID, input.Code) {
		return
	}
	confirmations, ok := a.confirmationStore(response)
	if !ok {
		return
	}
	if err := confirmations.ConfirmSession(request.Context(), tokenHash, time.Now().UTC()); err != nil {
		writeError(response, http.StatusServiceUnavailable, "reauthentication_unavailable", "Authentication could not be refreshed.")
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) confirmationStore(response http.ResponseWriter) (accounts.SessionConfirmationStore, bool) {
	store, ok := a.config.Accounts.(accounts.SessionConfirmationStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "confirmation_unavailable", "Confirming it's you is temporarily unavailable.")
		return nil, false
	}
	return store, true
}

func (a *api) useSessionConfirmation(response http.ResponseWriter, request *http.Request, tokenHash []byte) bool {
	store, ok := a.confirmationStore(response)
	if !ok {
		return false
	}
	confirmed, err := store.ConsumeSessionConfirmation(request.Context(), tokenHash, time.Now().UTC(), sessionConfirmationTTL)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "confirmation_unavailable", "Confirming it's you is temporarily unavailable.")
		return false
	}
	if !confirmed {
		writeError(response, http.StatusForbidden, "confirmation_required", "Confirm it's you before making this change.")
		return false
	}
	return true
}

func (a *api) requestEmailChange(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "email-change") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if user.Username != "" {
		writeError(response, http.StatusConflict, "username_account", "This account signs in with a username. Change its recovery email instead.")
		return
	}
	if a.config.EmailSender == nil {
		writeError(response, http.StatusServiceUnavailable, "email_delivery_unavailable", "Account email is temporarily unavailable.")
		return
	}
	var input emailChangeRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "Email-change details could not be read.") {
		return
	}
	newEmail, valid := normalizedEmail(input.NewEmail)
	if !valid || newEmail == user.Email {
		writeError(response, http.StatusBadRequest, "invalid_email", "Enter a different valid email address.")
		return
	}
	if !user.EmailVerified {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your current email address before changing it.")
		return
	}
	// Bounded again by the destination so this route cannot mail people with no Sesame account.
	if !a.allowIdentity(response, request, "email-change", user.ID, identityMailLimit, identityMailWindow) ||
		!a.allowIdentity(response, request, "email-change-target", newEmail, identityMailLimit, identityMailWindow) {
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	expiresAt := time.Now().Add(emailChangeTTL)
	if err == nil {
		err = store.CreateEmailChange(request.Context(), user.ID, session.SecurityGeneration, newEmail, tokenHash, expiresAt)
	}
	if errors.Is(err, accounts.ErrEmailUnverified) {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your current email address before changing it.")
		return
	}
	if errors.Is(err, accounts.ErrSecurityStateChanged) {
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	}
	if errors.Is(err, accounts.ErrEmailTaken) {
		writeError(response, http.StatusConflict, "email_unavailable", "That email address cannot be used.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_change_unavailable", "Changing your email is temporarily unavailable.")
		return
	}
	if err := a.sendAccountEmail(request.Context(), false, "change-email", newEmail, token, expiresAt); err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_delivery_unavailable", "Account email is temporarily unavailable.")
		return
	}
	response.WriteHeader(http.StatusAccepted)
}

func (a *api) confirmEmailChange(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "email-change-confirm") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	var input tokenRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_email_change", "That email-change request could not be read.") {
		return
	}
	if !validActionToken(input.Token) {
		writeError(response, http.StatusBadRequest, "invalid_email_change", "That email-change link is invalid or expired.")
		return
	}
	token, sessionHash, err := accounts.NewSessionToken()
	now := time.Now().UTC()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_change_unavailable", "Changing your email is temporarily unavailable.")
		return
	}
	result, err := store.ConfirmEmailChangeAndRotateSession(request.Context(), accounts.TokenSessionRotation{
		TokenHash: accounts.HashSessionToken(input.Token), SessionTokenHash: sessionHash,
		SessionExpiresAt: now.Add(a.config.SessionDuration), SessionLabel: browserLabel(request), AuthenticatedAt: now,
	})
	if errors.Is(err, accounts.ErrTokenExpired) {
		writeError(response, http.StatusBadRequest, "email_change_expired", "That email-change link is invalid or expired.")
		return
	}
	if errors.Is(err, accounts.ErrEmailTaken) {
		writeError(response, http.StatusConflict, "email_unavailable", "That email address cannot be used.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "email_change_unavailable", "Changing your email is temporarily unavailable.")
		return
	}
	outcome := "Other website sessions were signed out and every passkey on the account was removed."
	if result.SignInRequired {
		outcome = "Every website session was signed out."
		a.clearSessionCookie(response)
	} else {
		a.setSessionCookie(response, token)
	}
	a.recordAccountEvent(request.Context(), result.User.ID, "email_changed", "Sesame account", nil)
	previousEmail := ""
	if !strings.EqualFold(result.PreviousEmail, result.User.Email) {
		previousEmail = result.PreviousEmail
	}
	a.sendSecurityNotice(request.Context(), result.User, previousEmail, "security-email-changed", "Your Sesame account email changed", "The email address for your Sesame website account was changed. "+outcome)
	if result.SignInRequired {
		writeJSON(response, http.StatusOK, map[string]any{"signInRequired": true, "otherSessionsRevoked": true})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"user": result.User, "otherSessionsRevoked": true})
}

func (a *api) listAccountSessions(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-sessions", 60, time.Minute) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, current, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	sessions, err := store.SessionsForAccount(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "sessions_unavailable", "Website sessions are temporarily unavailable.")
		return
	}
	for i := range sessions {
		sessions[i].Current = sessions[i].ID == current.ID
	}
	writeJSON(response, http.StatusOK, map[string]any{"sessions": sessions})
}

func (a *api) revokeAllAccountSessions(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "sessions-revoke-all") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, _, ok := a.recentSessionWithoutConfirmation(response, request)
	if !ok {
		return
	}
	if err := store.RevokeAllSessions(request.Context(), user.ID); err != nil {
		writeError(response, http.StatusServiceUnavailable, "session_revoke_unavailable", "Website sessions could not be revoked.")
		return
	}
	a.clearSessionCookie(response)
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) accountSession(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "session-revoke") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, current, ok := a.recentSessionWithoutConfirmation(response, request)
	if !ok {
		return
	}
	id := request.PathValue("sessionID")
	if !validOpaqueID(id) {
		writeError(response, http.StatusBadRequest, "invalid_session", "That website session id is invalid.")
		return
	}
	if err := store.DeleteSessionForAccount(request.Context(), user.ID, id); errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusNotFound, "session_not_found", "That website session no longer exists.")
		return
	} else if err != nil {
		writeError(response, http.StatusServiceUnavailable, "session_revoke_unavailable", "That website session could not be revoked.")
		return
	}
	if id == current.ID {
		a.clearSessionCookie(response)
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) accountAccess(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-access", 60, time.Minute) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	access, err := store.AccountAccess(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_access_unavailable", "Account access is temporarily unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, access)
}

func (a *api) accountActivity(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-activity", 60, time.Minute) {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	store, ok := a.config.Accounts.(accounts.AccountActivityStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "account_activity_unavailable", "Security activity is temporarily unavailable.")
		return
	}
	events, err := store.AccountEvents(request.Context(), user.ID, 50)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_activity_unavailable", "Security activity is temporarily unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"events": events})
}

func (a *api) accountNotificationPreferences(response http.ResponseWriter, request *http.Request) {
	user, store, ok := a.notifierForRequest(response, request)
	if !ok {
		return
	}
	preferences, err := store.NotificationPreferences(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "notifications_unavailable", "Notification preferences are temporarily unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"securityMandatory": true, "preferences": preferences})
}

func (a *api) updateAccountNotificationPreferences(response http.ResponseWriter, request *http.Request) {
	user, store, ok := a.notifierForRequest(response, request)
	if !ok {
		return
	}
	var input notificationPreferencesRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_notification_preferences", "Notification preferences could not be read.") {
		return
	}
	if err := store.UpdateNotificationPreferences(request.Context(), user.ID, accounts.NotificationPreferences{BetaReleases: input.BetaReleases, SupportReplies: input.SupportReplies, ProductAnnouncements: input.ProductAnnouncements}); err != nil {
		writeError(response, http.StatusServiceUnavailable, "notifications_unavailable", "Notification preferences are temporarily unavailable.")
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) notifierForRequest(response http.ResponseWriter, request *http.Request) (accounts.User, accounts.NotificationPreferencesStore, bool) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-notifications", 60, time.Minute) {
		return accounts.User{}, nil, false
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return accounts.User{}, nil, false
	}
	store, ok := a.config.Accounts.(accounts.NotificationPreferencesStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "notifications_unavailable", "Notification preferences are temporarily unavailable.")
		return accounts.User{}, nil, false
	}
	return user, store, true
}

// Never includes vault data, tokens, IP addresses, or browser-helper installation claims.
func (a *api) accountBootstrap(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-bootstrap", 60, time.Minute) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	access, err := store.AccountAccess(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	sessions, err := store.SessionsForAccount(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	for i := range sessions {
		sessions[i].Current = sessions[i].ID == session.ID
	}
	devices := []accounts.DesktopConnection{}
	supportUnread := 0
	desktopLinking := false
	notificationsAvailable := false
	if _, configured := a.config.Accounts.(accounts.NotificationPreferencesStore); configured && a.config.EmailSender != nil {
		notificationsAvailable = true
	}
	if desktop, configured := a.config.Accounts.(accounts.DesktopStore); configured {
		desktopLinking = true
		devices, err = desktop.DesktopConnectionsForAccount(request.Context(), user.ID)
		if err != nil {
			writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
			return
		}
	}
	if tickets, err := store.SupportTicketsForAccount(request.Context(), user.ID); err == nil {
		for _, ticket := range tickets {
			supportUnread += ticket.UnreadCount
		}
	}
	setupRequired, err := store.CredentialSetupRequired(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	_, passwordHash, err := a.config.Accounts.FindByID(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	protection, err := a.twoStepMethod(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	if protection == "" {
		protection = "off"
	}
	security := map[string]any{
		"twoStep":                 protection,
		"activeSessions":          len(sessions),
		"connectedDesktops":       len(devices),
		"recentAuthenticationAt":  session.AuthenticatedAt,
		"credentialSetupRequired": setupRequired,
		"passwordSet":             passwordHash != "",
	}
	if codes, ok := a.config.Accounts.(accounts.UsernameStore); ok {
		set, err := codes.HasRecoveryCode(request.Context(), user.ID)
		if err != nil {
			writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
			return
		}
		security["recoveryCodeSet"] = set
	}
	payload := map[string]any{
		"account":           user,
		"access":            access,
		"licences":          access.Licences,
		"deploymentProfile": a.config.DeploymentProfile,
		"capabilities": map[string]bool{
			"desktopLinking": desktopLinking,
			"passkeys":       a.config.Passkeys != nil,
			"twoStep":        a.config.TwoStep != nil,
			"browserHelper":  false,
			"notifications":  notificationsAvailable,
			"billing":        a.billingAvailable(),
		},
		"notificationCounts": map[string]int{"security": 0, "support": supportUnread, "product": 0},
		"security":           security,
	}
	if mail, known := a.bootstrapMail(request.Context(), user.ID); known {
		payload["mail"] = mail
	}
	if delivery, known := a.verificationEmailDelivery(request.Context(), user); known {
		payload["verificationEmail"] = delivery
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_bootstrap_unavailable", "Account details are temporarily unavailable.")
		return
	}
	digest := sha256.Sum256(encoded)
	etag := `"` + base64.RawURLEncoding.EncodeToString(digest[:]) + `"`
	response.Header().Set("ETag", etag)
	response.Header().Set("Vary", "Origin, Cookie")
	if request.Header.Get("If-None-Match") == etag {
		response.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(response, http.StatusOK, payload)
}

func (a *api) accountDownloads(response http.ResponseWriter, request *http.Request) {
	if !a.requireProjectArtifacts(response) {
		return
	}
	if !a.capabilityEnabled(request.Context(), "downloads_enabled") {
		writeError(response, http.StatusServiceUnavailable, "downloads_disabled", "Verified private-beta downloads are temporarily unavailable.")
		return
	}
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-downloads", 60, time.Minute) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	releases, err := store.SignedDownloads(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "downloads_unavailable", "Verified private-beta downloads are temporarily unavailable.")
		return
	}
	releases = distributableWindowsReleases(releases)
	writeJSON(response, http.StatusOK, map[string]any{"releases": releases})
}

func (a *api) accountDownloadTickets(response http.ResponseWriter, request *http.Request) {
	if !a.requireProjectArtifacts(response) {
		return
	}
	if !a.capabilityEnabled(request.Context(), "downloads_enabled") {
		writeError(response, http.StatusServiceUnavailable, "downloads_disabled", "Verified private-beta downloads are temporarily unavailable.")
		return
	}
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "download-ticket", 12, time.Minute) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	var input downloadTicketRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_download_ticket", "Download details could not be read.") {
		return
	}
	input.ReleaseID = strings.TrimSpace(input.ReleaseID)
	input.Platform = strings.TrimSpace(strings.ToLower(input.Platform))
	if input.ReleaseID == "" || input.Platform == "" {
		writeError(response, http.StatusBadRequest, "invalid_download_ticket", "Choose an eligible release and platform.")
		return
	}
	idempotencyKey := strings.TrimSpace(request.Header.Get("Idempotency-Key"))
	if !validIdempotencyKey(idempotencyKey) {
		writeError(response, http.StatusBadRequest, "idempotency_key_required", "Provide a random Idempotency-Key of at least 24 characters.")
		return
	}
	releases, err := store.SignedDownloads(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "downloads_unavailable", "Verified private-beta downloads are temporarily unavailable.")
		return
	}
	var release *accounts.DownloadRelease
	for index := range releases {
		candidate := &releases[index]
		if candidate.ID == input.ReleaseID && candidate.Platform == input.Platform && candidate.Signed && distributableWindowsRelease(*candidate) && validArtifactObjectKey(candidate.ArtifactObjectKey) {
			release = candidate
			break
		}
	}
	if release == nil {
		writeError(response, http.StatusNotFound, "download_not_available", "That verified private-beta download is not available to this account.")
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "download_ticket_unavailable", "A download ticket could not be created.")
		return
	}
	requestFingerprint := sha256.Sum256([]byte(input.ReleaseID + "\x00" + input.Platform))
	ticket, err := store.CreateOrRefreshDownloadTicket(request.Context(), accounts.DownloadTicketRequest{
		AccountID: user.ID, ReleaseID: release.ID, Platform: release.Platform, ArtifactObjectKey: release.ArtifactObjectKey, ArtifactSHA256: release.SHA256,
		TokenHash: tokenHash, IdempotencyKeyHash: accounts.HashSessionToken(idempotencyKey), RequestHash: requestFingerprint[:], ExpiresAt: time.Now().UTC().Add(downloadTicketTTL),
	})
	if errors.Is(err, accounts.ErrIdempotencyConflict) {
		writeError(response, http.StatusConflict, "idempotency_key_conflict", "That Idempotency-Key was used for a different download request.")
		return
	}
	if errors.Is(err, accounts.ErrDownloadTicketUsed) {
		writeError(response, http.StatusConflict, "download_ticket_completed", "That Idempotency-Key has already completed its download. Start a new download to receive another ticket.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "download_ticket_unavailable", "A download ticket could not be created.")
		return
	}
	if ticket.Created {
		a.recordAccountEvent(request.Context(), user.ID, "download_ticket_issued", "Verified private-beta download", map[string]string{"release": ticket.ReleaseID, "platform": ticket.Platform})
	}
	status := http.StatusOK
	if ticket.Created {
		status = http.StatusCreated
	}
	writeJSON(response, status, map[string]any{
		"downloadUrl": "/v1/downloads/" + token,
		"expiresAt":   ticket.ExpiresAt,
		"releaseId":   ticket.ReleaseID,
		"platform":    ticket.Platform,
	})
}

// Enforced at the HTTP boundary so an alternate store cannot expose an unverified build.
func distributableWindowsReleases(releases []accounts.DownloadRelease) []accounts.DownloadRelease {
	available := make([]accounts.DownloadRelease, 0, len(releases))
	for _, release := range releases {
		if distributableWindowsRelease(release) {
			available = append(available, release)
		}
	}
	return available
}

func distributableWindowsRelease(release accounts.DownloadRelease) bool {
	if release.Platform != "windows" {
		return false
	}
	return releases.ArtifactEligible(release.DistributionClass, release.SigstoreVerified, release.AuthenticodeVerified)
}

func (a *api) redeemDownloadTicket(response http.ResponseWriter, request *http.Request) {
	if !a.requireProjectArtifacts(response) {
		return
	}
	if !a.requireAccounts(response) {
		return
	}
	token := request.PathValue("ticket")
	if token == "" || len(token) < 32 || len(token) > 128 {
		writeError(response, http.StatusNotFound, "download_ticket_not_found", "That download ticket is invalid or expired.")
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	tokenHash := accounts.HashSessionToken(token)
	now := time.Now().UTC()

	ticket, err := store.PeekDownloadTicket(request.Context(), user.ID, tokenHash, now)
	if errors.Is(err, accounts.ErrTokenExpired) {
		writeError(response, http.StatusGone, "download_ticket_expired", "That download ticket has expired or was already used.")
		return
	}
	if err != nil || !validArtifactObjectKey(ticket.ArtifactObjectKey) || a.config.ArtifactDelivery == nil {
		writeError(response, http.StatusServiceUnavailable, "download_unavailable", "This download is temporarily unavailable.")
		return
	}
	artifactURL, err := a.config.ArtifactDelivery.SignedURL(request.Context(), ticket.ArtifactObjectKey, minArtifactURLExpiry(ticket.ExpiresAt))
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "download_unavailable", "This download is temporarily unavailable.")
		return
	}
	if err := store.MarkDownloadTicketRedeemed(request.Context(), user.ID, tokenHash, now); err != nil {
		if errors.Is(err, accounts.ErrTokenExpired) {
			writeError(response, http.StatusGone, "download_ticket_expired", "That download ticket has expired or was already used.")
			return
		}
		writeError(response, http.StatusServiceUnavailable, "download_unavailable", "This download is temporarily unavailable.")
		return
	}
	a.recordAccountEvent(request.Context(), user.ID, "download_redeemed", "Verified private-beta download", map[string]string{"release": ticket.ReleaseID, "platform": ticket.Platform})
	response.Header().Set("Referrer-Policy", "no-referrer")
	response.Header().Set("Cache-Control", "no-store, max-age=0")
	http.Redirect(response, request, artifactURL, http.StatusSeeOther)
}

func validIdempotencyKey(value string) bool {
	if len(value) < 24 || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '-' && character != '_' {
			return false
		}
	}
	return true
}

func minArtifactURLExpiry(ticketExpiry time.Time) time.Time {
	shortLived := time.Now().UTC().Add(5 * time.Minute)
	if ticketExpiry.Before(shortLived) {
		return ticketExpiry
	}
	return shortLived
}

func (a *api) accountSecurity(response http.ResponseWriter) (accounts.AccountSecurityStore, bool) {
	store, ok := a.config.Accounts.(accounts.AccountSecurityStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "account_security_unavailable", "Account security is not configured.")
		return nil, false
	}
	return store, true
}

func (a *api) sessionForRequest(response http.ResponseWriter, request *http.Request) (accounts.User, accounts.SessionInfo, []byte, bool) {
	store, ok := a.accountSecurity(response)
	if !ok {
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	cookie, err := request.Cookie(a.sessionCookieName())
	if err != nil || cookie.Value == "" {
		writeError(response, http.StatusUnauthorized, "not_authenticated", "Sign in to continue.")
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	tokenHash := accounts.HashSessionToken(cookie.Value)
	user, session, err := store.SessionForToken(request.Context(), tokenHash)
	if errors.Is(err, accounts.ErrNotFound) {
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	return user, session, tokenHash, true
}

func (a *api) sessionStillHolds(response http.ResponseWriter, request *http.Request, expectedGeneration int64) bool {
	_, session, _, ok := a.sessionForRequest(response, request)
	if ok && session.SecurityGeneration != expectedGeneration {
		a.writeSessionExpired(response)
		return false
	}
	return ok
}

func (a *api) writeSessionExpired(response http.ResponseWriter) {
	a.clearSessionCookie(response)
	writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
}

func (a *api) recentSessionForRequest(response http.ResponseWriter, request *http.Request) (accounts.User, accounts.SessionInfo, []byte, bool) {
	user, session, tokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	if time.Since(session.AuthenticatedAt) > a.config.RecentAuthDuration {
		writeError(response, http.StatusForbidden, "recent_auth_required", "Confirm your account password before making this change.")
		return accounts.User{}, accounts.SessionInfo{}, nil, false
	}
	return user, session, tokenHash, true
}

func (a *api) recentSessionWithoutConfirmation(response http.ResponseWriter, request *http.Request) (accounts.User, accounts.SessionInfo, bool) {
	user, session, tokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return accounts.User{}, accounts.SessionInfo{}, false
	}
	if !a.dropSessionConfirmation(response, request, tokenHash) {
		return accounts.User{}, accounts.SessionInfo{}, false
	}
	return user, session, true
}

func (a *api) dropSessionConfirmation(response http.ResponseWriter, request *http.Request, tokenHash []byte) bool {
	store, ok := a.config.Accounts.(accounts.SessionConfirmationStore)
	if !ok {
		return true
	}
	if _, err := store.ConsumeSessionConfirmation(request.Context(), tokenHash, time.Now().UTC(), sessionConfirmationTTL); err != nil {
		writeError(response, http.StatusServiceUnavailable, "confirmation_unavailable", "Confirming it's you is temporarily unavailable.")
		return false
	}
	return true
}

func (a *api) sendAccountEmail(ctx context.Context, discard bool, kind, email, token string, expiresAt time.Time) error {
	if a.config.EmailSender == nil {
		return errors.New("account email is not configured")
	}
	path := map[string]string{
		"verify-email":     "/verify-email",
		"recover-password": passwordResetPath,
		"change-email":     "/confirm-email-change",
	}[kind]
	// Token in the URL fragment: never sent in the request line, access logs, or Referer.
	actionURL := strings.TrimSuffix(a.config.WebBaseURL, "/") + path + "#token=" + url.QueryEscape(token)
	return a.config.EmailSender.SendAccountEmail(ctx, AccountEmail{Kind: kind, To: email, ActionURL: actionURL, ExpiresAt: expiresAt.UTC(), Discard: discard})
}

func (a *api) verificationEmailDelivery(ctx context.Context, user accounts.User) (accounts.VerificationEmailDelivery, bool) {
	store, configured := a.config.Accounts.(accounts.VerificationEmailStore)
	if !configured || user.EmailVerified || user.Username != "" {
		return accounts.VerificationEmailDelivery{}, false
	}
	delivery, err := store.VerificationEmailDelivery(ctx, user.ID)
	if err != nil {
		return accounts.VerificationEmailDelivery{}, false
	}
	return delivery, true
}

func validActionToken(token string) bool {
	return len(token) >= 32 && len(token) <= 128 && !strings.ContainsAny(token, " \t\r\n")
}

func validOpaqueID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, character := range value {
		if !strings.ContainsRune("0123456789abcdef", character) {
			return false
		}
	}
	return true
}

func browserLabel(request *http.Request) string {
	agent := strings.ToLower(request.UserAgent())
	browser := firstAgentMatch(agent, "Browser", [][2]string{
		{"edg/", "Edge"}, {"edga/", "Edge"}, {"edgios/", "Edge"}, {"opr/", "Opera"},
		{"firefox/", "Firefox"}, {"fxios/", "Firefox"}, {"chrome/", "Chrome"}, {"crios/", "Chrome"}, {"safari/", "Safari"},
	})
	system := firstAgentMatch(agent, "", [][2]string{
		{"iphone", "iPhone"}, {"ipad", "iPad"}, {"android", "Android"}, {"windows", "Windows"},
		{"mac os", "macOS"}, {"cros", "ChromeOS"}, {"linux", "Linux"},
	})
	if system == "" {
		return browser
	}
	return browser + " on " + system
}

func firstAgentMatch(agent, fallback string, names [][2]string) string {
	for _, name := range names {
		if strings.Contains(agent, name[0]) {
			return name[1]
		}
	}
	return fallback
}

type bootstrapMailState struct {
	URL        string `json:"url"`
	HasMailbox bool   `json:"hasMailbox"`
}

func (a *api) bootstrapMail(ctx context.Context, accountID string) (bootstrapMailState, bool) {
	if a.config.MailDir == nil || strings.TrimSpace(a.config.MailOrigin) == "" {
		return bootstrapMailState{}, false
	}
	hasMailbox, err := a.config.MailDir.HasMailbox(ctx, accountID)
	if err != nil {
		return bootstrapMailState{}, false
	}
	return bootstrapMailState{URL: strings.TrimRight(a.config.MailOrigin, "/") + "/", HasMailbox: hasMailbox}, true
}
