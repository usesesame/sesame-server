package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const (
	termsVersion   = "2027-01-02"
	privacyVersion = "2027-01-02"
)

type authRequest struct {
	Username            string          `json:"username,omitempty"`
	RecoveryEmail       string          `json:"recoveryEmail,omitempty"`
	Email               string          `json:"email"`
	Password            string          `json:"password"`
	InviteCode          string          `json:"inviteCode,omitempty"`
	TermsAccepted       bool            `json:"termsAccepted,omitempty"`
	TermsVersion        string          `json:"termsVersion,omitempty"`
	PrivacyAcknowledged bool            `json:"privacyAcknowledged,omitempty"`
	PrivacyVersion      string          `json:"privacyVersion,omitempty"`
	Work                *workProofInput `json:"work,omitempty"`
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
	Code            string `json:"code,omitempty"`
}

type accountDeleteRequest struct {
	Password string `json:"password"`
	Code     string `json:"code,omitempty"`
}

func (a *api) csrf(response http.ResponseWriter, request *http.Request) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		writeError(response, http.StatusServiceUnavailable, "csrf_unavailable", "The website security token is temporarily unavailable.")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(bytes)
	http.SetCookie(response, &http.Cookie{
		Name: a.csrfCookieName(), Value: token, Path: "/", Domain: a.config.SessionDomain,
		MaxAge: 3600, HttpOnly: true, Secure: a.config.SessionSecure, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(response, http.StatusOK, map[string]string{"token": token})
}

func (a *api) validCSRF(request *http.Request) bool {
	header := request.Header.Get("X-Sesame-CSRF")
	cookie, err := request.Cookie(a.csrfCookieName())
	if err != nil || header == "" || cookie.Value == "" || len(header) != len(cookie.Value) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) == 1
}

func (a *api) register(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "register") {
		return
	}
	registrationMode := a.runtimeRegistrationMode(request.Context())
	if registrationMode == "closed" {
		writeError(response, http.StatusForbidden, "registration_closed", "Sesame beta registration is not open.")
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	input, ok := decodeAuthRequest(response, request)
	if !ok {
		return
	}
	if input.Username != "" {
		a.registerUsername(response, request, input, registrationMode)
		return
	}
	email, valid := normalizedEmail(input.Email)
	if !valid || !validPassword(input.Password) || len(input.InviteCode) > 256 {
		writeError(response, http.StatusBadRequest, "invalid_registration", "Use a valid email address and a password of 12 to 1024 characters.")
		return
	}
	if refuseCommonPassword(response, input.Password) {
		return
	}
	if !a.spendWorkProof(response, request, "register", input.Work) || !a.allowRequest(response, request, "register-day", signUpLimit, signUpWindow) {
		return
	}
	if !a.allowIdentity(response, request, "register", email, identityMailLimit, identityMailWindow) {
		return
	}
	if !input.TermsAccepted || !input.PrivacyAcknowledged || input.TermsVersion != termsVersion || input.PrivacyVersion != privacyVersion {
		writeError(response, http.StatusBadRequest, "legal_documents_not_accepted", "Read and accept the current Terms of Use and acknowledge the Privacy Policy to create an account.")
		return
	}
	passwordHash, err := hashPassword(response, request, input.Password)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "registration_unavailable", "Account registration is temporarily unavailable.")
		return
	}
	verificationToken, verificationHash, err := accounts.NewSessionToken()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "registration_unavailable", "Account registration is temporarily unavailable.")
		return
	}
	var inviteHash []byte
	if input.InviteCode != "" {
		inviteHash = accounts.HashSessionToken(input.InviteCode)
	}
	now := time.Now().UTC()
	user, err := store.RegisterEligible(request.Context(), accounts.Registration{
		Email: email, PasswordHash: passwordHash,
		VerificationTokenHash: verificationHash, VerificationExpiresAt: now.Add(emailVerificationTTL),
		InviteHash: inviteHash, AllowPublic: registrationMode == "public", RequireInviteMode: a.config.mailTestOrigin(),
		TermsAcceptedAt: now, TermsVersion: termsVersion,
		PrivacyAcknowledgedAt: now, PrivacyVersion: privacyVersion,
	})
	if errors.Is(err, accounts.ErrRegistrationClosed) {
		writeError(response, http.StatusForbidden, "registration_closed", "Sesame beta registration is not open.")
		return
	}
	if errors.Is(err, accounts.ErrNotEligible) {
		writeError(response, http.StatusForbidden, "registration_not_eligible", "This beta invitation is unavailable or does not match that email address.")
		return
	}
	if err != nil && !errors.Is(err, accounts.ErrEmailTaken) && !errors.Is(err, accounts.ErrRegistrationNotCreated) {
		writeError(response, http.StatusServiceUnavailable, "registration_unavailable", "Account registration is temporarily unavailable.")
		return
	}
	if err == nil && a.config.EmailSender != nil {
		if a.sendAccountEmail(request.Context(), false, "verify-email", user.Email, verificationToken, now.Add(emailVerificationTTL)) != nil {
			slog.Warn("Sesame verification email could not be queued", "requestId", response.Header().Get(requestIDHeader))
		}
	}
	response.WriteHeader(http.StatusAccepted)
}

func (a *api) login(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "login") {
		return
	}
	input, ok := decodeAuthRequest(response, request)
	if !ok {
		return
	}
	signInName, find, refusal, valid := a.loginTarget(input)
	if !valid || len(input.Password) == 0 {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", refusal)
		return
	}
	// The budget is spent for an unregistered address too, so a refusal says nothing about whether the account exists.
	if !a.allowIdentityFromClient(response, request, "login-client", signInName, identityGuessLimit, identityGuessWindow) {
		return
	}
	known, lookup, isKnown := a.knownBrowserForAccount(request, signInName, time.Now(), find)
	if isKnown {
		if !a.allowIdentity(response, request, "login-known-browser", known.budgetIdentity(), identityGuessLimit, identityGuessWindow) {
			return
		}
	} else if !a.allowIdentity(response, request, "login", signInName, identityCeilingLimit, identityCeilingWindow) {
		return
	}
	if lookup == nil {
		user, passwordHash, err := find(request.Context(), signInName)
		lookup = &accountLookup{user: user, passwordHash: passwordHash, err: err}
	}
	user, passwordHash, err := lookup.user, lookup.passwordHash, lookup.err
	if err != nil && !errors.Is(err, accounts.ErrNotFound) {
		writeLookupUnavailable(response, request, err)
		return
	}
	if err != nil {
		if !spendDummyPassword(response, request) {
			return
		}
		writeError(response, http.StatusUnauthorized, "invalid_credentials", refusal)
		return
	}
	matched, decided := checkPassword(response, request, passwordHash, input.Password)
	if !decided {
		return
	}
	if !matched {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", refusal)
		return
	}
	if user.Suspended {
		a.writeAccountSuspended(response, request, user.ID)
		return
	}
	if accounts.NeedsRehash(passwordHash) {
		if newHash, hashErr := hashPasswordWork(request.Context(), input.Password); hashErr == nil {
			_ = a.config.Accounts.UpdatePassword(request.Context(), user.ID, user.SecurityGeneration, newHash)
		}
	}
	protection, err := a.twoStepMethod(request.Context(), user.ID)
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	if protection != "" {
		a.startSecondStep(response, request, user, refusal)
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	if err == nil {
		err = a.config.Accounts.CreateSession(request.Context(), user.ID, user.SecurityGeneration, tokenHash, time.Now().Add(a.config.SessionDuration), browserLabel(request))
	}
	if errors.Is(err, accounts.ErrSecurityStateChanged) {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", refusal)
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "login_unavailable", "Sign in is temporarily unavailable.")
		return
	}
	a.setSessionCookie(response, token)
	a.rememberBrowser(response, user, time.Now())
	a.recordAccountEvent(request.Context(), user.ID, "sign_in", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-sign-in", "New Sesame account sign-in", "Someone signed in to your Sesame website account from "+browserLabel(request)+".")
	writeJSON(response, http.StatusOK, map[string]any{"user": user})
}

func (a *api) loginTarget(input authRequest) (string, accountFinder, string, bool) {
	if input.Username == "" {
		email, valid := normalizedEmail(input.Email)
		return email, a.config.Accounts.FindByEmail, "Email or password is incorrect.", valid
	}
	const refusal = "Username or password is incorrect."
	store, ok := a.config.Accounts.(accounts.UsernameStore)
	name := strings.ToLower(strings.TrimSpace(input.Username))
	if !ok || input.Email != "" || name == "" || len(name) > 64 {
		return "", nil, refusal, false
	}
	return name, store.FindByUsername, refusal, true
}

func (a *api) logout(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "logout", 30, time.Minute) {
		return
	}
	if cookie, err := request.Cookie(a.sessionCookieName()); err == nil && cookie.Value != "" {
		_ = a.config.Accounts.DeleteSession(request.Context(), accounts.HashSessionToken(cookie.Value))
	}
	a.clearSessionCookie(response)
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) me(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "me", 60, time.Minute) {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"user": user})
}

func (a *api) changePassword(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "password") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return
	}
	// The current-password check is a password oracle bound to one account.
	if !a.allowIdentity(response, request, "password-change", user.ID, identityGuessLimit, identityGuessWindow) {
		return
	}
	input, ok := decodePasswordChange(response, request)
	if !ok {
		return
	}
	_, passwordHash, err := a.config.Accounts.FindByID(request.Context(), user.ID)
	if errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your current password is incorrect.")
		return
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	matched, decided := checkPassword(response, request, passwordHash, input.CurrentPassword)
	if !decided {
		return
	}
	if !matched {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your current password is incorrect.")
		return
	}
	if !validPassword(input.NewPassword) {
		writeError(response, http.StatusBadRequest, "invalid_password", "Use a new password of 12 to 1024 characters.")
		return
	}
	if refuseCommonPassword(response, input.NewPassword) {
		return
	}
	unchanged, decided := checkPassword(response, request, passwordHash, input.NewPassword)
	if !decided {
		return
	}
	if unchanged {
		writeError(response, http.StatusBadRequest, "password_unchanged", "Choose a password different from your current one.")
		return
	}
	newHash, err := hashPassword(response, request, input.NewPassword)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	token, tokenHash, tokenErr := accounts.NewSessionToken()
	if err != nil || tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "password_update_unavailable", "Changing your password is temporarily unavailable.")
		return
	}
	if !a.passSecondStepOrConfirmation(response, request, user.ID, input.Code, sessionTokenHash) {
		return
	}
	now := time.Now().UTC()
	err = store.ChangePasswordAndRotateSession(request.Context(), accounts.PasswordRotation{
		AccountID: user.ID, ExpectedGeneration: session.SecurityGeneration, ExpectedPasswordHash: passwordHash, PasswordHash: newHash, SessionTokenHash: tokenHash,
		SessionExpiresAt: now.Add(a.config.SessionDuration), SessionLabel: browserLabel(request), AuthenticatedAt: now,
	})
	if errors.Is(err, accounts.ErrSecurityStateChanged) {
		a.writeSessionExpired(response)
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_update_unavailable", "Changing your password is temporarily unavailable.")
		return
	}
	a.setSessionCookie(response, token)
	a.recordAccountEvent(request.Context(), user.ID, "password_changed", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-password-changed", "Your Sesame account password changed", "Your Sesame website-account password was changed. Other website sessions were revoked.")
	writeJSON(response, http.StatusOK, map[string]any{"user": user, "otherSessionsRevoked": true})
}

type passwordSetupRequest struct {
	NewPassword string `json:"newPassword"`
}

func (a *api) passwordSetupNeedsConfirmation(response http.ResponseWriter, request *http.Request, user accounts.User) (bool, bool) {
	if !user.Ready {
		return false, true
	}
	_, existingHash, err := a.config.Accounts.FindByID(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_setup_unavailable", "Setting your password is temporarily unavailable.")
		return false, false
	}
	if existingHash != "" {
		writeError(response, http.StatusConflict, "password_already_set", "This account already has a password. Change it from the security settings.")
		return false, false
	}
	confirmations, ok := a.confirmationStore(response)
	if !ok {
		return false, false
	}
	setupRequired, err := confirmations.CredentialSetupRequired(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_setup_unavailable", "Setting your password is temporarily unavailable.")
		return false, false
	}
	return !setupRequired, true
}

func (a *api) setupPassword(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "password-setup") {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return
	}
	var input passwordSetupRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "Password details could not be read.") {
		return
	}
	if !validPassword(input.NewPassword) {
		writeError(response, http.StatusBadRequest, "invalid_password", "Use a new password of 12 to 1024 characters.")
		return
	}
	if refuseCommonPassword(response, input.NewPassword) {
		return
	}
	needsConfirmation, ok := a.passwordSetupNeedsConfirmation(response, request, user)
	if !ok {
		return
	}
	passwordHash, err := hashPassword(response, request, input.NewPassword)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_setup_unavailable", "Setting your password is temporarily unavailable.")
		return
	}
	if needsConfirmation && !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	err = store.EnrollPassword(request.Context(), user.ID, session.SecurityGeneration, passwordHash)
	if errors.Is(err, accounts.ErrSecurityStateChanged) {
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	}
	if errors.Is(err, accounts.ErrEmailUnverified) {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before setting a password.")
		return
	}
	if errors.Is(err, accounts.ErrPasswordAlreadySet) {
		writeError(response, http.StatusConflict, "password_already_set", "This account already has a password. Change it from the security settings.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_setup_unavailable", "Setting your password is temporarily unavailable.")
		return
	}
	a.recordAccountEvent(request.Context(), user.ID, "password_set", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-password-changed", "A password was set on your Sesame account", "A password was set on your Sesame website account.")
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) deleteAccount(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "delete") {
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return
	}
	if !a.allowIdentity(response, request, "account-delete", user.ID, identityGuessLimit, identityGuessWindow) {
		return
	}
	input, ok := decodeAccountDelete(response, request)
	if !ok {
		return
	}
	_, passwordHash, err := a.config.Accounts.FindByID(request.Context(), user.ID)
	if errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your password is incorrect.")
		return
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	if passwordHash == "" {
		if !a.useSessionConfirmation(response, request, sessionTokenHash) {
			return
		}
	} else {
		matched, decided := checkPassword(response, request, passwordHash, input.Password)
		if !decided {
			return
		}
		if !matched {
			writeError(response, http.StatusUnauthorized, "invalid_credentials", "Your password is incorrect.")
			return
		}
		if !a.passSecondStepOrConfirmation(response, request, user.ID, input.Code, sessionTokenHash) {
			return
		}
	}
	billingLock, release, err := a.lockBillingForDeletion(request.Context(), user.ID)
	if err != nil {
		response.Header().Set("Retry-After", "5")
		writeError(response, http.StatusServiceUnavailable, "account_delete_unavailable", "Deleting your account is temporarily unavailable.")
		return
	}
	defer release()
	resume, err := a.pauseVaultCreationForDeletion(request.Context())
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_delete_unavailable", "Deleting your account is temporarily unavailable.")
		return
	}
	defer resume()
	if !a.sessionStillHolds(response, request, session.SecurityGeneration) {
		return
	}
	if err := a.deleteAccountSyncVault(request.Context(), user.ID); err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_delete_unavailable", "Deleting your account is temporarily unavailable.")
		return
	}
	if err := a.cancelBillingForDeletion(request.Context(), billingLock); err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_delete_unavailable", "Deleting your account did not finish, and your synced vault may already be deleted. Try again to finish.")
		return
	}
	if err := a.config.Accounts.DeleteAccount(request.Context(), user.ID, session.SecurityGeneration); err != nil {
		writeError(response, http.StatusServiceUnavailable, "account_delete_unavailable", "Deleting your account did not finish, and your synced vault may already be deleted. Try again to finish.")
		return
	}
	a.sweepDeletedAccountSyncVault(request.Context(), user.ID)
	a.clearSessionCookie(response)
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) recordAccountEvent(ctx context.Context, accountID, eventType, label string, metadata map[string]string) {
	store, ok := a.config.Accounts.(accounts.AccountActivityStore)
	if !ok {
		return
	}
	if err := store.RecordAccountEvent(ctx, accounts.AccountEvent{AccountID: accountID, Type: eventType, Label: label, Metadata: metadata}); err != nil {
		requestLog(ctx).Warn("Sesame account event could not be recorded", "event", eventType)
	}
}

func (a *api) sendSecurityNotification(ctx context.Context, user accounts.User, kind, subject, body string) {
	a.sendSecurityNotice(ctx, user, "", kind, subject, body)
}

func (a *api) sendSecurityNotice(ctx context.Context, user accounts.User, copyTo, kind, subject, body string) {
	if a.config.EmailSender == nil || user.ID == "" {
		return
	}
	// Mandatory; contains no action link, token, vault identifier, or raw network address.
	if err := a.config.EmailSender.SendAccountEmail(ctx, AccountEmail{
		Kind: kind, To: user.Email, AccountID: user.ID, CopyTo: copyTo, Subject: subject, Body: body,
		ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
	}); err != nil {
		requestLog(ctx).Warn("Sesame security notification could not be sent", "kind", kind)
	}
}
