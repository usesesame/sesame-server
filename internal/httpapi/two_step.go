package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

const (
	secondStepCookie = "sesame_second_step"
	secondStepTTL    = 10 * time.Minute

	secondStepRequiredMessage = "Enter the code from your authenticator app."
)

type secondStepRequest struct {
	Code         string `json:"code,omitempty"`
	RecoveryCode string `json:"recoveryCode,omitempty"`
}

type twoStepConfirmRequest struct {
	Code string `json:"code"`
}

func (a *api) twoStepStore(response http.ResponseWriter) (accounts.TwoStepStore, bool) {
	store, ok := a.config.Accounts.(accounts.TwoStepStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "two_step_unavailable", "Two-step sign-in is temporarily unavailable.")
	}
	return store, ok
}

func (a *api) twoStepMethod(ctx context.Context, accountID string) (string, error) {
	store, ok := a.config.Accounts.(accounts.TwoStepStore)
	if !ok {
		return "", nil
	}
	return store.TwoStepMethod(ctx, accountID)
}

func (a *api) secondStepCookieName() string {
	return hostOnlySecureCookieName(secondStepCookie, a.config.SessionDomain, a.config.SessionSecure)
}

func (a *api) setSecondStepCookie(response http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(response, &http.Cookie{
		Name: a.secondStepCookieName(), Value: value, Path: "/", Domain: a.config.SessionDomain,
		MaxAge: maxAge, HttpOnly: true, Secure: a.config.SessionSecure, SameSite: http.SameSiteStrictMode,
	})
}

func (a *api) startSecondStep(response http.ResponseWriter, request *http.Request, user accounts.User, refusal string) {
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	if err == nil {
		err = store.CreatePendingSignIn(request.Context(), user.ID, user.SecurityGeneration, tokenHash, time.Now().Add(secondStepTTL))
	}
	if errors.Is(err, accounts.ErrSecurityStateChanged) || errors.Is(err, accounts.ErrNotFound) {
		writeError(response, http.StatusUnauthorized, "invalid_credentials", refusal)
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "login_unavailable", "Sign in is temporarily unavailable.")
		return
	}
	a.setSecondStepCookie(response, token, int(secondStepTTL.Seconds()))
	writeError(response, http.StatusForbidden, "second_step_required", secondStepRequiredMessage)
}

func (a *api) finishSecondStep(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "second-step") {
		return
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	var input secondStepRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "Sign-in details could not be read.") {
		return
	}
	cookie, err := request.Cookie(a.secondStepCookieName())
	if err != nil || cookie.Value == "" {
		a.writeSecondStepExpired(response)
		return
	}
	now := time.Now().UTC()
	pendingHash := accounts.HashSessionToken(cookie.Value)
	accountID, err := store.PendingSignIn(request.Context(), pendingHash, now)
	if errors.Is(err, accounts.ErrTokenExpired) {
		a.writeSecondStepExpired(response)
		return
	}
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return
	}
	token, sessionHash, err := accounts.NewSessionToken()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "login_unavailable", "Sign in is temporarily unavailable.")
		return
	}
	rotation := accounts.TokenSessionRotation{
		TokenHash: pendingHash, SessionTokenHash: sessionHash, SessionExpiresAt: now.Add(a.config.SessionDuration),
		SessionLabel: browserLabel(request), AuthenticatedAt: now,
	}
	var user accounts.User
	nextCode := ""
	method := "authenticator"
	if input.RecoveryCode != "" {
		method = "recovery_code"
		codeHash, next, nextHash, ok := a.recoveryCodeAttempt(response, request, "second-step-recovery", accountID, input.RecoveryCode)
		if !ok {
			return
		}
		nextCode = next
		user, err = store.FinishPendingSignInWithRecoveryCode(request.Context(), rotation, codeHash, nextHash)
	} else {
		if !a.useTwoStepCode(response, request, accountID, input.Code) {
			return
		}
		user, err = store.FinishPendingSignIn(request.Context(), rotation)
	}
	if errors.Is(err, accounts.ErrTokenExpired) {
		a.writeSecondStepExpired(response)
		return
	}
	if errors.Is(err, accounts.ErrRecoveryCodeInvalid) {
		writeRecoveryCodeWrong(response)
		return
	}
	if a.refusedAsSuspended(response, request, err) {
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "login_unavailable", "Sign in is temporarily unavailable.")
		return
	}
	a.setSecondStepCookie(response, "", -1)
	a.setSessionCookie(response, token)
	a.rememberBrowser(response, user, now)
	a.recordAccountEvent(request.Context(), user.ID, "sign_in", browserLabel(request), map[string]string{"method": method})
	a.sendSecurityNotification(request.Context(), user, "security-sign-in", "New Sesame account sign-in", "Someone signed in to your Sesame website account from "+browserLabel(request)+".")
	body := map[string]any{"user": user}
	if method == "recovery_code" {
		a.reportProtectionEnded(request, user, "Your recovery code was used to sign in, so two-step sign-in was turned off. Other website sessions were signed out.")
		body["twoStepTurnedOff"] = true
		if user.Username != "" {
			body["recoveryCode"] = nextCode
		}
	}
	writeJSON(response, http.StatusOK, body)
}

func (a *api) reportProtectionEnded(request *http.Request, user accounts.User, body string) {
	a.recordAccountEvent(request.Context(), user.ID, "two_step_off", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-two-step-off", "Two-step sign-in is off for your Sesame account", body)
}

func (a *api) writeSecondStepExpired(response http.ResponseWriter) {
	a.setSecondStepCookie(response, "", -1)
	writeError(response, http.StatusUnauthorized, "second_step_expired", "That took too long. Sign in again.")
}

func writeRecoveryCodeWrong(response http.ResponseWriter) {
	writeError(response, http.StatusUnauthorized, "invalid_recovery_code", "That recovery code is not right.")
}

func (a *api) recoveryCodeAttempt(response http.ResponseWriter, request *http.Request, operation, accountID, raw string) (codeHash []byte, next string, nextHash []byte, ok bool) {
	if !a.allowIdentity(response, request, operation, accountID, identityGuessLimit, identityGuessWindow) {
		return nil, "", nil, false
	}
	codeHash, valid := accounts.HashRecoveryCode(raw)
	if !valid {
		writeRecoveryCodeWrong(response)
		return nil, "", nil, false
	}
	next, nextHash, err := accounts.NewRecoveryCode()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "recovery_code_unavailable", "A new recovery code is temporarily unavailable.")
		return nil, "", nil, false
	}
	return codeHash, next, nextHash, true
}

func normalizedTwoStepCode(raw string) (string, bool) {
	code := strings.Join(strings.Fields(raw), "")
	if len(code) != 6 {
		return "", false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return "", false
		}
	}
	return code, true
}

func writeTwoStepCodeMalformed(response http.ResponseWriter) {
	writeError(response, http.StatusBadRequest, "invalid_code", "Enter the 6 digits your authenticator app shows.")
}

func (a *api) useTwoStepCode(response http.ResponseWriter, request *http.Request, accountID, raw string) bool {
	store, ok := a.twoStepStore(response)
	if !ok {
		return false
	}
	code, valid := normalizedTwoStepCode(raw)
	if !valid {
		writeTwoStepCodeMalformed(response)
		return false
	}
	return a.acceptedTwoStepCode(response, request, store.UseTwoStepCode(request.Context(), a.config.TwoStep, accountID, code, time.Now().UTC()))
}

func (a *api) acceptedTwoStepCode(response http.ResponseWriter, request *http.Request, err error) bool {
	var limited *accounts.TwoStepLimitedError
	switch {
	case err == nil:
		return true
	case errors.Is(err, accounts.ErrTwoStepCodeWrong):
		writeError(response, http.StatusUnauthorized, "wrong_code", "That code is wrong or was already used. Wait for the next one.")
	case errors.As(err, &limited):
		response.Header().Set("Retry-After", strconv.Itoa(int(limited.RetryAfter.Seconds())+1))
		writeError(response, http.StatusTooManyRequests, "too_many_codes", "Too many wrong codes. Wait a while, or use a passkey or your recovery code.")
	case errors.Is(err, accounts.ErrTwoStepUnreadable):
		requestLog(request.Context()).Error("a two-step secret could not be read with the configured key")
		writeError(response, http.StatusServiceUnavailable, "codes_unavailable", "Codes can't be checked right now. Use a passkey or your recovery code.")
	case errors.Is(err, accounts.ErrTwoStepOff), errors.Is(err, accounts.ErrRecoveryCodeRequired):
		writeError(response, http.StatusConflict, "two_step_changed", "Your sign-in settings changed. Start again.")
	default:
		writeLookupUnavailable(response, request, err)
	}
	return false
}

func (a *api) passSecondStepOrConfirmation(response http.ResponseWriter, request *http.Request, accountID, code string, sessionTokenHash []byte) bool {
	if strings.TrimSpace(code) == "" {
		method, err := a.twoStepMethod(request.Context(), accountID)
		if err != nil {
			writeLookupUnavailable(response, request, err)
			return false
		}
		if method == accounts.TwoStepCode {
			confirmations, ok := a.confirmationStore(response)
			if !ok {
				return false
			}
			confirmed, err := confirmations.ConsumeSessionConfirmation(request.Context(), sessionTokenHash, time.Now().UTC(), sessionConfirmationTTL)
			if err != nil {
				writeError(response, http.StatusServiceUnavailable, "confirmation_unavailable", "Confirming it's you is temporarily unavailable.")
				return false
			}
			if confirmed {
				return true
			}
		}
	}
	return a.passSecondStep(response, request, accountID, code)
}

func (a *api) passSecondStep(response http.ResponseWriter, request *http.Request, accountID, code string) bool {
	method, err := a.twoStepMethod(request.Context(), accountID)
	if err != nil {
		writeLookupUnavailable(response, request, err)
		return false
	}
	if method != accounts.TwoStepCode {
		return true
	}
	if strings.TrimSpace(code) == "" {
		writeError(response, http.StatusForbidden, "second_step_required", secondStepRequiredMessage)
		return false
	}
	return a.useTwoStepCode(response, request, accountID, code)
}

func (a *api) beginTwoStep(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "two-step-begin") {
		return
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	if a.config.TwoStep == nil {
		writeError(response, http.StatusServiceUnavailable, "two_step_unavailable", "Two-step sign-in is temporarily unavailable.")
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return
	}
	secret, err := authkit.NewTOTPSecret()
	var sealed []byte
	if err == nil {
		sealed, err = a.config.TwoStep.Seal(user.ID, secret)
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "two_step_unavailable", "Two-step sign-in is temporarily unavailable.")
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	if err := store.BeginTwoStep(request.Context(), user.ID, session.SecurityGeneration, sealed, time.Now().UTC()); err != nil {
		a.writeProtectionError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]string{"secret": secret, "uri": authkit.TOTPURI("Sesame", user.SignInName(), secret)})
}

func (a *api) confirmTwoStep(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "two-step-confirm") {
		return
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if !a.allowIdentity(response, request, "two-step-confirm", user.ID, identityGuessLimit, identityGuessWindow) {
		return
	}
	var input twoStepConfirmRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_request", "The code could not be read.") {
		return
	}
	code, valid := normalizedTwoStepCode(input.Code)
	if !valid {
		writeTwoStepCodeMalformed(response)
		return
	}
	token, recoveryCode, start, ok := a.protectionStart(response, request, user, session)
	if !ok {
		return
	}
	if err := store.ConfirmTwoStep(request.Context(), a.config.TwoStep, code, start); err != nil {
		a.writeProtectionError(response, request, err)
		return
	}
	a.setSessionCookie(response, token)
	a.recordAccountEvent(request.Context(), user.ID, "two_step_on", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-two-step-on", "Two-step sign-in is on for your Sesame account", "Signing in with your password now also needs a code from your authenticator app. Other website sessions were signed out.")
	writeJSON(response, http.StatusOK, map[string]string{"recoveryCode": recoveryCode})
}

func (a *api) turnOffTwoStep(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "two-step-off") {
		return
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok || !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	if err := store.TurnOffTwoStep(request.Context(), user.ID, session.SecurityGeneration); err != nil {
		a.writeProtectionError(response, request, err)
		return
	}
	a.reportProtectionEnded(request, user, "Signing in with your password no longer needs a code.")
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) removePassword(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "password-remove") {
		return
	}
	store, ok := a.twoStepStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.recentSessionForRequest(response, request)
	if !ok {
		return
	}
	token, recoveryCode, start, ok := a.protectionStart(response, request, user, session)
	if !ok || !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	if err := store.RemovePassword(request.Context(), start); err != nil {
		a.writeProtectionError(response, request, err)
		return
	}
	a.setSessionCookie(response, token)
	a.recordAccountEvent(request.Context(), user.ID, "password_removed", browserLabel(request), nil)
	a.sendSecurityNotification(request.Context(), user, "security-passkey-only", "Your Sesame account now signs in only with a passkey", "The password was removed from your Sesame website account. Other website sessions were signed out.")
	writeJSON(response, http.StatusOK, map[string]string{"recoveryCode": recoveryCode})
}

func (a *api) protectionStart(response http.ResponseWriter, request *http.Request, user accounts.User, session accounts.SessionInfo) (string, string, accounts.ProtectionStart, bool) {
	recoveryCode, recoveryCodeHash, codeErr := accounts.NewRecoveryCode()
	token, tokenHash, tokenErr := accounts.NewSessionToken()
	if codeErr != nil || tokenErr != nil {
		writeError(response, http.StatusServiceUnavailable, "two_step_unavailable", "Two-step sign-in is temporarily unavailable.")
		return "", "", accounts.ProtectionStart{}, false
	}
	now := time.Now().UTC()
	return token, recoveryCode, accounts.ProtectionStart{
		AccountID: user.ID, ExpectedGeneration: session.SecurityGeneration, RecoveryCodeHash: recoveryCodeHash,
		SessionTokenHash: tokenHash, SessionExpiresAt: now.Add(a.config.SessionDuration),
		SessionLabel: browserLabel(request), AuthenticatedAt: now,
	}, true
}

func (a *api) writeProtectionError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, accounts.ErrSecurityStateChanged), errors.Is(err, accounts.ErrNotFound):
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
	case errors.Is(err, accounts.ErrEmailUnverified):
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address first.")
	case errors.Is(err, accounts.ErrTwoStepAlreadyOn):
		writeError(response, http.StatusConflict, "two_step_already_on", "This is already on.")
	case errors.Is(err, accounts.ErrTwoStepOff):
		writeError(response, http.StatusConflict, "two_step_off", "Two-step sign-in is already off.")
	case errors.Is(err, accounts.ErrPasswordRequired):
		writeError(response, http.StatusConflict, "password_required", "Set a password before turning this on.")
	case errors.Is(err, accounts.ErrPasskeyRequired):
		writeError(response, http.StatusConflict, "passkey_required", "Add a passkey before removing your password.")
	case errors.Is(err, accounts.ErrTokenExpired):
		writeError(response, http.StatusBadRequest, "setup_expired", "That took too long. Start again to get a new code.")
	case errors.Is(err, accounts.ErrTwoStepCodeWrong):
		writeError(response, http.StatusUnauthorized, "wrong_code", "That code is not right. Check the time on your phone, then enter the newest code.")
	default:
		requestLog(request.Context()).Error("sign-in protection could not be changed", "error", err)
		writeError(response, http.StatusServiceUnavailable, "two_step_unavailable", "Two-step sign-in is temporarily unavailable.")
	}
}
