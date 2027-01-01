package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/names"
)

const invalidUsernameMessage = "Use 2 to 64 lowercase letters, digits, dots, dashes or underscores, starting and ending with a letter or digit. Some names are reserved."

type usernameCheckRequest struct {
	Username string          `json:"username"`
	Work     *workProofInput `json:"work,omitempty"`
}

type usernameChoiceRequest struct {
	Username string `json:"username"`
}

type recoveryCodeConfirmRequest struct {
	Username    string `json:"username"`
	Code        string `json:"code"`
	NewPassword string `json:"newPassword"`
}

func (a *api) usernameStore(response http.ResponseWriter) (accounts.UsernameStore, bool) {
	store, ok := a.config.Accounts.(accounts.UsernameStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "usernames_unavailable", "Usernames are temporarily unavailable.")
	}
	return store, ok
}

func (a *api) requireNames(response http.ResponseWriter) bool {
	if a.config.Names.Ready() {
		return true
	}
	writeError(response, http.StatusServiceUnavailable, "names_unavailable", "New usernames are temporarily unavailable.")
	return false
}

func writeNameError(response http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, names.ErrTaken):
		writeError(response, http.StatusConflict, "username_taken", "That username is taken.")
	case errors.Is(err, names.ErrInvalid):
		writeError(response, http.StatusBadRequest, "invalid_username", invalidUsernameMessage)
	case errors.Is(err, names.ErrUnavailable):
		writeError(response, http.StatusServiceUnavailable, "names_unavailable", "New usernames are temporarily unavailable.")
	default:
		return false
	}
	return true
}

func (a *api) registerUsername(response http.ResponseWriter, request *http.Request, input authRequest, registrationMode string) {
	store, ok := a.usernameStore(response)
	if !ok {
		return
	}
	if input.Email != "" {
		writeError(response, http.StatusBadRequest, "invalid_registration", "Sign up with a username or an email address, not both.")
		return
	}
	username, err := names.Normalize(input.Username)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_username", invalidUsernameMessage)
		return
	}
	if !validPassword(input.Password) || len(input.InviteCode) > 256 {
		writeError(response, http.StatusBadRequest, "invalid_registration", "Use a password of 12 to 1024 characters.")
		return
	}
	if refuseCommonPassword(response, input.Password) {
		return
	}
	recoveryEmail := ""
	if strings.TrimSpace(input.RecoveryEmail) != "" {
		email, valid := normalizedEmail(input.RecoveryEmail)
		if !valid {
			writeError(response, http.StatusBadRequest, "invalid_email", "Enter a valid recovery email address, or leave it empty.")
			return
		}
		recoveryEmail = email
	}
	if !a.spendWorkProof(response, request, "register", input.Work) || !a.allowRequest(response, request, "register-day", signUpLimit, signUpWindow) {
		return
	}
	if !input.TermsAccepted || !input.PrivacyAcknowledged || input.TermsVersion != termsVersion || input.PrivacyVersion != privacyVersion {
		writeError(response, http.StatusBadRequest, "legal_documents_not_accepted", "Read and accept the current Terms of Use and acknowledge the Privacy Policy to create an account.")
		return
	}
	if !a.requireNames(response) {
		return
	}
	passwordHash, err := hashPassword(response, request, input.Password)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	code, codeHash, codeErr := accounts.NewRecoveryCode()
	token, sessionHash, tokenErr := accounts.NewSessionToken()
	if err != nil || codeErr != nil || tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "registration_unavailable", "Account registration is temporarily unavailable.")
		return
	}
	var inviteHash []byte
	if input.InviteCode != "" {
		inviteHash = accounts.HashSessionToken(input.InviteCode)
	}
	now := time.Now().UTC()
	user, err := store.RegisterWithUsername(request.Context(), accounts.UsernameRegistration{
		Username: username, PasswordHash: passwordHash, RecoveryCodeHash: codeHash,
		InviteHash: inviteHash, AllowPublic: registrationMode == "public", RequireInviteMode: a.config.mailTestOrigin(),
		TermsAcceptedAt: now, TermsVersion: termsVersion,
		PrivacyAcknowledgedAt: now, PrivacyVersion: privacyVersion,
		Names: a.config.Names, SessionTokenHash: sessionHash,
		SessionExpiresAt: now.Add(a.config.SessionDuration), SessionLabel: browserLabel(request), Now: now,
	})
	if errors.Is(err, accounts.ErrRegistrationClosed) {
		writeError(response, http.StatusForbidden, "registration_closed", "Sesame beta registration is not open.")
		return
	}
	if errors.Is(err, accounts.ErrNotEligible) {
		writeError(response, http.StatusForbidden, "registration_not_eligible", "This beta invitation is unavailable.")
		return
	}
	if err != nil {
		if !writeNameError(response, err) {
			writeError(response, http.StatusServiceUnavailable, "registration_unavailable", "Account registration is temporarily unavailable.")
		}
		return
	}
	a.setSessionCookie(response, token)
	a.rememberBrowser(response, user, now)
	a.recordAccountEvent(request.Context(), user.ID, "account_created", browserLabel(request), nil)
	body := map[string]any{"user": user, "recoveryCode": code}
	if recoveryEmail != "" {
		sent := false
		if contacts, ok := a.config.Accounts.(accounts.ContactStore); ok && a.config.EmailSender != nil {
			sent, _ = a.sendRecoveryEmailCode(request, contacts, user, recoveryEmail)
		}
		body["recoveryEmailSent"] = sent
	}
	writeJSON(response, http.StatusCreated, body)
}

func (a *api) checkUsername(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "username-check", 30, time.Minute) {
		return
	}
	var input usernameCheckRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_username", invalidUsernameMessage) {
		return
	}
	if _, err := names.Normalize(input.Username); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_username", invalidUsernameMessage)
		return
	}
	if !a.requireNames(response) || !a.spendWorkProof(response, request, "username-check", input.Work) {
		return
	}
	taken, err := a.config.Names.Taken(request.Context(), input.Username)
	if err != nil {
		if !writeNameError(response, err) {
			writeError(response, http.StatusServiceUnavailable, "names_unavailable", "New usernames are temporarily unavailable.")
		}
		return
	}
	writeJSON(response, http.StatusOK, map[string]bool{"available": !taken})
}

func (a *api) confirmRecoveryCode(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "recovery-code") {
		return
	}
	store, ok := a.usernameStore(response)
	if !ok {
		return
	}
	var input recoveryCodeConfirmRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_recovery_code", "Recovery details could not be read.") {
		return
	}
	if !validPassword(input.NewPassword) {
		writeError(response, http.StatusBadRequest, "invalid_password", "Use a new password of 12 to 1024 characters.")
		return
	}
	if refuseCommonPassword(response, input.NewPassword) {
		return
	}
	const refusal = "That username and recovery code do not match."
	name := strings.ToLower(strings.TrimSpace(input.Username))
	codeHash, valid := accounts.HashRecoveryCode(input.Code)
	if !valid || name == "" || len(name) > 64 {
		writeError(response, http.StatusUnauthorized, "invalid_recovery_code", refusal)
		return
	}
	if !a.allowIdentityFromClient(response, request, "recovery-code-client", name, identityGuessLimit, identityGuessWindow) {
		return
	}
	if known, _, isKnown := a.knownBrowserForAccount(request, name, time.Now(), store.FindByUsername); isKnown {
		if !a.allowIdentity(response, request, "recovery-code-known-browser", known.budgetIdentity(), identityGuessLimit, identityGuessWindow) {
			return
		}
	} else if !a.allowIdentity(response, request, "recovery-code", name, identityCeilingLimit, identityCeilingWindow) {
		return
	}
	user, err := store.AccountForRecoveryCode(request.Context(), name, codeHash)
	if errors.Is(err, accounts.ErrRecoveryCodeInvalid) {
		writeError(response, http.StatusUnauthorized, "invalid_recovery_code", refusal)
		return
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	if user.Suspended {
		a.writeAccountSuspended(response, request, user.ID)
		return
	}
	passwordHash, err := hashPassword(response, request, input.NewPassword)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	nextCode, nextHash, codeErr := accounts.NewRecoveryCode()
	token, sessionHash, tokenErr := accounts.NewSessionToken()
	if err != nil || codeErr != nil || tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	now := time.Now().UTC()
	user, err = store.RecoverWithCode(request.Context(), accounts.CodeRecovery{
		Username: name, CodeHash: codeHash, NextCodeHash: nextHash, PasswordHash: passwordHash,
		SessionTokenHash: sessionHash, SessionExpiresAt: now.Add(a.config.SessionDuration),
		SessionLabel: browserLabel(request), AuthenticatedAt: now,
	})
	if errors.Is(err, accounts.ErrRecoveryCodeInvalid) {
		writeError(response, http.StatusUnauthorized, "invalid_recovery_code", refusal)
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	a.setSessionCookie(response, token)
	a.rememberBrowser(response, user, now)
	a.recordAccountEvent(request.Context(), user.ID, "password_recovered", browserLabel(request), map[string]string{"method": "recovery_code"})
	a.sendSecurityNotification(request.Context(), user, "security-password-changed", "Your Sesame account password changed", "Your Sesame website-account password was reset with the recovery code. Other website sessions were signed out and every passkey on the account was removed.")
	writeJSON(response, http.StatusOK, map[string]any{"user": user, "recoveryCode": nextCode, "otherSessionsRevoked": true})
}

func (a *api) replaceRecoveryCode(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "recovery-code-replace") {
		return
	}
	store, ok := a.usernameStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	protection, err := a.twoStepMethod(request.Context(), user.ID)
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	if user.Username == "" && protection == "" {
		writeError(response, http.StatusConflict, "email_account", "This account signs in with its email address and recovers by email.")
		return
	}
	code, codeHash, err := accounts.NewRecoveryCode()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "recovery_code_unavailable", "A new recovery code is temporarily unavailable.")
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	err = store.ReplaceRecoveryCode(request.Context(), user.ID, session.SecurityGeneration, codeHash)
	if errors.Is(err, accounts.ErrSecurityStateChanged) || errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	}
	if errors.Is(err, accounts.ErrNotUsernameAccount) {
		writeError(response, http.StatusConflict, "email_account", "This account signs in with its email address and recovers by email.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "recovery_code_unavailable", "A new recovery code is temporarily unavailable.")
		return
	}
	a.recordAccountEvent(request.Context(), user.ID, "recovery_code_replaced", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-recovery-code", "Your Sesame recovery code changed", "A new recovery code was made for your Sesame account, and the old one no longer works.")
	writeJSON(response, http.StatusOK, map[string]string{"recoveryCode": code})
}

func (a *api) chooseUsername(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "username-choice") {
		return
	}
	store, ok := a.usernameStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	var input usernameChoiceRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_username", invalidUsernameMessage) {
		return
	}
	username, err := names.Normalize(input.Username)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_username", invalidUsernameMessage)
		return
	}
	if user.Username != "" {
		writeError(response, http.StatusConflict, "username_already_set", "This account already has a username.")
		return
	}
	if !user.EmailVerified {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before choosing a username.")
		return
	}
	if !a.requireNames(response) {
		return
	}
	code, codeHash, err := accounts.NewRecoveryCode()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "usernames_unavailable", "Usernames are temporarily unavailable.")
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	now := time.Now().UTC()
	user, err = store.ChooseUsername(request.Context(), accounts.UsernameChoice{
		AccountID: user.ID, ExpectedGeneration: session.SecurityGeneration,
		Username: username, RecoveryCodeHash: codeHash, Names: a.config.Names, Now: now,
	})
	switch {
	case errors.Is(err, accounts.ErrUsernameAlreadySet):
		writeError(response, http.StatusConflict, "username_already_set", "This account already has a username.")
		return
	case errors.Is(err, accounts.ErrEmailUnverified):
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before choosing a username.")
		return
	case errors.Is(err, accounts.ErrSecurityStateChanged), errors.Is(err, accounts.ErrNotFound):
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	case err != nil:
		if !writeNameError(response, err) {
			writeError(response, http.StatusServiceUnavailable, "usernames_unavailable", "Usernames are temporarily unavailable.")
		}
		return
	}
	a.rememberBrowser(response, user, now)
	a.recordAccountEvent(request.Context(), user.ID, "username_chosen", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-username", "Your Sesame username", "Your Sesame account now signs in with a username instead of this email address. The address stays on the account for recovery.")
	writeJSON(response, http.StatusOK, map[string]any{"user": user, "recoveryCode": code})
}
