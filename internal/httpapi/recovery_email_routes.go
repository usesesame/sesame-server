package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const contactCodeTTL = 30 * time.Minute

type recoveryEmailRequest struct {
	Email string `json:"email"`
}

type contactCodeRequest struct {
	Code string `json:"code"`
}

func (a *api) contactStore(response http.ResponseWriter) (accounts.ContactStore, bool) {
	store, ok := a.config.Accounts.(accounts.ContactStore)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "recovery_email_unavailable", "Recovery email is temporarily unavailable.")
	}
	return store, ok
}

func writeEmailAccountConflict(response http.ResponseWriter) {
	writeError(response, http.StatusConflict, "email_account", "This account signs in with its email address. Change that address instead.")
}

func validContactCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *api) sendRecoveryEmailCode(request *http.Request, store accounts.ContactStore, user accounts.User, email string) (bool, error) {
	sender, ok := a.config.EmailSender.(TransactionalEmailSender)
	if !ok {
		return false, errors.New("recovery codes require a transactional email sender")
	}
	if !a.identityWithinBudget(request, "recovery-email-account", user.ID, identityMailLimit, identityMailWindow) ||
		!a.identityWithinBudget(request, "recovery-email-address", email, identityMailLimit, identityMailWindow) {
		return false, nil
	}
	code, err := accounts.NewContactCode()
	if err != nil {
		return false, err
	}
	expiresAt := time.Now().UTC().Add(contactCodeTTL)
	ctx := request.Context()
	message := AccountEmail{
		Kind: "contact-code", AccountID: user.ID, To: email, ExpiresAt: expiresAt,
		Subject: "Your Sesame confirmation code",
		Body:    "Enter " + code + " in Sesame to use this address for account recovery. The code expires in 30 minutes. If you didn't ask for it, ignore this email.",
	}
	err = store.StartRecoveryEmail(ctx, user.ID, user.SecurityGeneration, email, accounts.HashContactCode(user.ID, email, code), expiresAt, func(tx *sql.Tx) error {
		return sender.SendAccountEmailTx(ctx, tx, message)
	})
	return err == nil, err
}

func (a *api) recoveryEmailNotice(ctx context.Context) accounts.RecoveryEmailNotice {
	return func(tx *sql.Tx, updated accounts.User, previous string) error {
		message := AccountEmail{
			Kind: "security-recovery-email", AccountID: updated.ID, To: updated.Email, CopyTo: previous,
			ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
			Subject:   "Your Sesame recovery email changed",
			Body:      "A recovery email address was set on your Sesame account. Password reset links go to that address now.",
		}
		if updated.Email == "" {
			message.Subject = "Your Sesame recovery email was removed"
			message.Body = "The recovery email address was removed from your Sesame account. Use your recovery code if you forget your password."
		}
		if a.config.EmailSender == nil {
			_, err := accounts.RecordNotice(ctx, tx, a.config.StoredText, accounts.NoticeEntry{
				AccountID: updated.ID, Kind: message.Kind, Subject: message.Subject, Body: message.Body,
			})
			return err
		}
		sender, ok := a.config.EmailSender.(TransactionalEmailSender)
		if !ok {
			return errors.New("recovery notices require a transactional email sender")
		}
		return sender.SendAccountEmailTx(ctx, tx, message)
	}
}

func (a *api) startRecoveryEmail(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "recovery-email") {
		return
	}
	store, ok := a.contactStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	var input recoveryEmailRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_email", "Enter a valid email address.") {
		return
	}
	email, valid := normalizedEmail(input.Email)
	if !valid {
		writeError(response, http.StatusBadRequest, "invalid_email", "Enter a valid email address.")
		return
	}
	if user.Username == "" {
		writeEmailAccountConflict(response)
		return
	}
	if a.config.EmailSender == nil {
		writeError(response, http.StatusServiceUnavailable, "email_unavailable", "Email is not configured.")
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	user.SecurityGeneration = session.SecurityGeneration
	sent, err := a.sendRecoveryEmailCode(request, store, user, email)
	switch {
	case errors.Is(err, accounts.ErrSecurityStateChanged), errors.Is(err, accounts.ErrNotFound):
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
	case errors.Is(err, accounts.ErrNotUsernameAccount):
		writeEmailAccountConflict(response)
	case err != nil:
		writeError(response, http.StatusServiceUnavailable, "recovery_email_unavailable", "Recovery email is temporarily unavailable.")
	case !sent:
		writeError(response, http.StatusTooManyRequests, "rate_limited", "Too many codes were sent. Try again later.")
	default:
		writeJSON(response, http.StatusAccepted, map[string]any{"expiresInSeconds": int(contactCodeTTL / time.Second)})
	}
}

func (a *api) confirmRecoveryEmail(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "recovery-email-confirm") {
		return
	}
	store, ok := a.contactStore(response)
	if !ok {
		return
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	var input contactCodeRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_code", "That code is wrong or has expired.") {
		return
	}
	code := strings.TrimSpace(input.Code)
	if !validContactCode(code) {
		writeError(response, http.StatusBadRequest, "invalid_code", "That code is wrong or has expired.")
		return
	}
	if user.Username == "" {
		writeEmailAccountConflict(response)
		return
	}
	ctx := request.Context()
	updated, err := store.ConfirmRecoveryEmail(ctx, user.ID, session.SecurityGeneration, code, time.Now().UTC(), a.recoveryEmailNotice(ctx))
	switch {
	case errors.Is(err, accounts.ErrContactCodeInvalid):
		writeError(response, http.StatusBadRequest, "invalid_code", "That code is wrong or has expired.")
		return
	case errors.Is(err, accounts.ErrEmailTaken):
		writeError(response, http.StatusConflict, "email_unavailable", "That address can't be used. Try another one.")
		return
	case errors.Is(err, accounts.ErrSecurityStateChanged), errors.Is(err, accounts.ErrNotFound):
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	case errors.Is(err, accounts.ErrNotUsernameAccount):
		writeEmailAccountConflict(response)
		return
	case err != nil:
		writeError(response, http.StatusServiceUnavailable, "recovery_email_unavailable", "Recovery email is temporarily unavailable.")
		return
	}
	a.recordAccountEvent(request.Context(), updated.ID, "recovery_email_set", browserLabel(request), nil)
	writeJSON(response, http.StatusOK, map[string]any{"user": updated})
}

func (a *api) removeRecoveryEmail(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowAuthAttempt(response, request, "recovery-email-remove") {
		return
	}
	store, ok := a.contactStore(response)
	if !ok {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if user.Username == "" {
		writeEmailAccountConflict(response)
		return
	}
	if !a.useSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	ctx := request.Context()
	updated, err := store.RemoveRecoveryEmail(ctx, user.ID, session.SecurityGeneration, a.recoveryEmailNotice(ctx))
	switch {
	case errors.Is(err, accounts.ErrNoRecoveryEmail):
		writeError(response, http.StatusNotFound, "no_recovery_email", "This account has no recovery email.")
		return
	case errors.Is(err, accounts.ErrSecurityStateChanged), errors.Is(err, accounts.ErrNotFound):
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	case errors.Is(err, accounts.ErrNotUsernameAccount):
		writeEmailAccountConflict(response)
		return
	case err != nil:
		writeError(response, http.StatusServiceUnavailable, "recovery_email_unavailable", "Recovery email is temporarily unavailable.")
		return
	}
	a.recordAccountEvent(request.Context(), updated.ID, "recovery_email_removed", browserLabel(request), nil)
	writeJSON(response, http.StatusOK, map[string]any{"user": updated})
}

func (a *api) listAccountNotices(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "account-notices", 60, time.Minute) {
		return
	}
	store, ok := a.contactStore(response)
	if !ok {
		return
	}
	user, _, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	notices, err := store.ListNotices(request.Context(), user.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "notices_unavailable", "Account notices are temporarily unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"notices": notices})
}

func (a *api) writeAccountSuspended(response http.ResponseWriter, request *http.Request, accountID string) {
	const message = "This Sesame account is suspended. Contact support if you think this is a mistake."
	if store, ok := a.config.Accounts.(accounts.ContactStore); ok {
		if statement, found, err := store.LatestSuspensionStatement(request.Context(), accountID); err == nil && found {
			writeErrorFields(response, http.StatusLocked, "account_suspended", message, map[string]any{"statement": statement})
			return
		}
	}
	writeError(response, http.StatusLocked, "account_suspended", message)
}

func (a *api) refusedAsSuspended(response http.ResponseWriter, request *http.Request, err error) bool {
	var suspended *accounts.SuspendedError
	if !errors.As(err, &suspended) {
		return false
	}
	a.writeAccountSuspended(response, request, suspended.AccountID)
	return true
}

func SuspendedRecoveryEmail(reset AccountEmail, statement *accounts.Notice) (AccountEmail, error) {
	link, err := url.Parse(reset.ActionURL)
	if err != nil || !strings.HasSuffix(link.Path, passwordResetPath) {
		return AccountEmail{}, errors.New("invalid reset link")
	}
	const refusal = "Someone asked to reset the password of this account. It can't be reset while the account is suspended."
	message := AccountEmail{
		Kind: "statement-of-reasons", To: reset.To, ExpiresAt: reset.ExpiresAt,
		ActionURL: (&url.URL{Scheme: link.Scheme, Host: link.Host, Path: strings.TrimSuffix(link.Path, passwordResetPath) + "/support"}).String(),
		Subject:   "Your Sesame account is suspended",
		Body:      refusal + "\n\nContact Sesame support at the link below if you think this is a mistake.",
	}
	if statement != nil {
		message.Subject = statement.Subject
		message.Body = refusal + " This is our current notice.\n\n" + statement.Body
	}
	return message, nil
}

func (a *api) requestPasswordRecoveryByName(response http.ResponseWriter, request *http.Request, input recoveryRequest) {
	name := strings.ToLower(strings.TrimSpace(input.Username))
	store, contactOK := a.config.Accounts.(accounts.ContactStore)
	usernames, usernamesOK := a.config.Accounts.(accounts.UsernameStore)
	if input.Email != "" || name == "" || len(name) > 64 || a.config.EmailSender == nil || !contactOK || !usernamesOK {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	if known, _, isKnown := a.knownBrowserForAccount(request, name, time.Now(), usernames.FindByUsername); isKnown {
		if !a.identityWithinBudget(request, "password-recovery-known-browser", known.budgetIdentity(), identityMailLimit, identityMailWindow) {
			response.WriteHeader(http.StatusAccepted)
			return
		}
	} else if !a.identityWithinBudget(request, "password-recovery-name", name, identityMailLimit, identityMailWindow) {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	if !a.identityWithinBudget(request, "password-recovery-name-peer", name+"\x00"+a.clientLimitKey(request), recoveryPeerLimit, identityMailWindow) {
		response.WriteHeader(http.StatusAccepted)
		return
	}
	token, tokenHash, err := accounts.NewSessionToken()
	expiresAt := time.Now().Add(passwordRecoveryTTL)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	user, found, err := store.CreatePasswordRecoveryForUsername(request.Context(), name, tokenHash, expiresAt)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "password_recovery_unavailable", "Password recovery is temporarily unavailable.")
		return
	}
	to := user.Email
	if !found {
		to = "discarded@example.invalid"
	}
	_ = a.sendAccountEmail(request.Context(), !found, "recover-password", to, token, expiresAt)
	response.WriteHeader(http.StatusAccepted)
}
