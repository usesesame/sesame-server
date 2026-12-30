package httpapi

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

const (
	adminSessionCookie = "sesame_admin_session"
	adminCSRFCookie    = "sesame_admin_csrf"
	maxAdminBodyBytes  = 32 * 1024
)

type adminLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

type adminSetupRequest struct {
	Token    string `json:"token"`
	Password string `json:"password,omitempty"`
	Code     string `json:"code,omitempty"`
}

type adminStepUpRequest struct {
	Password string `json:"password,omitempty"`
	Code     string `json:"code,omitempty"`
}

func (a *api) registerAdminRoutes(mux *http.ServeMux) {
	admin := routePolicy{audience: audienceAdminConsole}
	a.route(mux, admin, "GET /v1/admin/auth/csrf", a.adminCSRF)
	a.route(mux, admin, "POST /v1/admin/auth/login", a.adminLogin)
	a.route(mux, admin, "POST /v1/admin/auth/logout", a.adminLogout)
	a.route(mux, admin, "POST /v1/admin/auth/step-up", a.adminStepUp)
	a.route(mux, admin, "GET /v1/admin/auth/me", a.adminMe)
	a.route(mux, admin, "POST /v1/admin/auth/setup/begin", a.adminSetupBegin)
	a.route(mux, admin, "POST /v1/admin/auth/setup/complete", a.adminSetupComplete)
	a.route(mux, admin, "GET /v1/admin/overview", a.adminOverview)
	a.route(mux, admin, "GET /v1/admin/users", a.adminUsers)
	a.route(mux, admin, "GET /v1/admin/users/{accountID}", a.adminUserView)
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}", a.adminUserDelete)
	a.projectRoute(mux, admin, "POST /v1/admin/users/{accountID}/owner-release", a.adminUserAction("owner-release", true))
	a.projectRoute(mux, admin, "DELETE /v1/admin/users/{accountID}/owner-release", a.adminUserAction("owner-release", false))
	a.route(mux, admin, "POST /v1/admin/invites", a.createSignUpInvite)
	a.route(mux, admin, "GET /v1/admin/invites", a.pendingSignUpInvites)
	a.route(mux, admin, "DELETE /v1/admin/invites/{inviteID}", a.revokeSignUpInvite)
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/beta", a.adminUserAction("beta", true))
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/beta", a.adminUserAction("beta", false))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/suspend", a.adminUserAction("suspend", true))
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/suspend", a.adminUserAction("suspend", false))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/suspend/extend", a.adminExtendRestriction(adminstore.MeasureSuspension))
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/sessions", a.adminUserAction("sessions", false))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/mail-outbound", a.adminUserAction("mail-outbound", true))
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/mail-outbound", a.adminUserAction("mail-outbound", false))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/mail-outbound/extend", a.adminExtendRestriction(adminstore.MeasureMailPause))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/mail-limit", a.adminSetSendingLimit)
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/mail-limit", a.adminClearSendingLimit)
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/warn", a.adminUserAction("warn", true))
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/devices/{deviceID}", a.adminUserAction("devices", false))
	a.route(mux, admin, "POST /v1/admin/users/{accountID}/sync-licence", a.adminGrantSyncLicence)
	a.route(mux, admin, "DELETE /v1/admin/users/{accountID}/sync-licence", a.adminEndSyncLicence)
	a.route(mux, admin, "GET /v1/admin/flags", a.adminFlags)
	a.route(mux, admin, "PATCH /v1/admin/flags/{key}", a.adminFlag)
	a.projectRoute(mux, admin, "GET /v1/admin/releases", a.adminReleases)
	a.projectRoute(mux, admin, "POST /v1/admin/releases/{releaseID}/publish", a.adminReleasePublish)
	a.projectRoute(mux, admin, "POST /v1/admin/releases/{releaseID}/rollout", a.adminReleaseRollout)
	a.projectRoute(mux, admin, "POST /v1/admin/releases/{releaseID}/emergency-stop", a.adminReleaseEmergencyStop)
	a.projectRoute(mux, admin, "POST /v1/admin/releases/{releaseID}/withdraw", a.adminReleaseWithdraw)
	a.projectRoute(mux, admin, "GET /v1/admin/extension-publications", a.adminExtensionPublications)
	a.projectRoute(mux, admin, "POST /v1/admin/extension-publications", a.adminExtensionPublicationAccept)
	a.projectRoute(mux, admin, "POST /v1/admin/extension-publications/{publicationID}/transition", a.adminExtensionPublicationTransition)
	a.projectRoute(mux, admin, "GET /v1/admin/plans", a.adminPlans)
	a.projectRoute(mux, admin, "PATCH /v1/admin/plans/{planID}", a.adminPlan)
	a.route(mux, admin, "GET /v1/admin/admins", a.adminAccounts)
	a.route(mux, admin, "POST /v1/admin/admins", a.inviteAdminAccount)
	a.route(mux, admin, "DELETE /v1/admin/admins/{adminID}", a.deleteAdminAccount)
	a.route(mux, admin, "PATCH /v1/admin/admins/{adminID}", a.updateAdminAccount)
	a.route(mux, admin, "GET /v1/admin/audit", a.adminAudit)
	a.route(mux, admin, "GET /v1/admin/audit/me", a.adminAuditMe)
	a.route(mux, admin, "GET /v1/admin/audit/export", a.adminAuditExport)
	a.route(mux, admin, "GET /v1/admin/system/health", a.adminSystemHealth)
	a.projectRoute(mux, admin, "POST /v1/admin/system/mail-retry", a.adminMailRetry)
	a.projectRoute(mux, admin, "GET /v1/admin/mail/health", a.adminMailHealth)
	a.projectRoute(mux, admin, "GET /v1/admin/mail/people", a.adminPeopleHeldBack)
	a.projectRoute(mux, admin, "POST /v1/admin/mail/outgoing-pause", a.adminPauseOutgoingMail)
	a.projectRoute(mux, admin, "DELETE /v1/admin/mail/outgoing-pause", a.adminResumeOutgoingMail)
	a.route(mux, admin, "GET /v1/admin/system/config", a.adminSystemConfig)
	a.route(mux, admin, "GET /v1/admin/support", a.adminSupportTickets)
	a.route(mux, admin, "GET /v1/admin/support/assignees", a.adminSupportAssignees)
	a.route(mux, admin, "GET /v1/admin/diagnostics/{code}", a.adminSupportDiagnosticsReport)
	a.route(mux, admin, "GET /v1/admin/support/{ticketID}", a.adminSupportTicketView)
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/reply", a.adminSupportTicketAction("reply"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/decision", a.adminSupportTicketAction("decision"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/release", a.adminSupportTicketAction("release"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/notes", a.adminSupportTicketAction("notes"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/assign", a.adminSupportTicketAction("assign"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/status", a.adminSupportTicketAction("status"))
	a.route(mux, admin, "POST /v1/admin/support/{ticketID}/priority", a.adminSupportTicketAction("priority"))
	a.route(mux, admin, "GET /v1/admin/saved-replies", a.adminSupportSavedReplies)
	a.route(mux, admin, "POST /v1/admin/saved-replies", a.adminSupportSavedReplyAction("create"))
	a.route(mux, admin, "PATCH /v1/admin/saved-replies/{replyID}", a.adminSupportSavedReplyAction("update"))
	a.route(mux, admin, "DELETE /v1/admin/saved-replies/{replyID}", a.adminSupportSavedReplyAction("delete"))
}

func (a *api) requireAdminStore(response http.ResponseWriter) (*adminstore.Store, bool) {
	if a.config.Admin == nil {
		writeError(response, http.StatusServiceUnavailable, "admin_unavailable", "The admin service is not configured.")
		return nil, false
	}
	return a.config.Admin, true
}

func (a *api) adminCSRF(response http.ResponseWriter, request *http.Request) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		writeError(response, http.StatusServiceUnavailable, "csrf_unavailable", "The admin security token is temporarily unavailable.")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	http.SetCookie(response, &http.Cookie{Name: adminCSRFCookie, Value: token, Path: "/v1/admin", Domain: a.config.AdminSessionDomain, MaxAge: 3600, HttpOnly: true, Secure: a.config.AdminSecure, SameSite: http.SameSiteStrictMode})
	writeJSON(response, http.StatusOK, map[string]string{"token": token})
}

func (a *api) validAdminCSRF(request *http.Request) bool {
	header := request.Header.Get("X-Sesame-CSRF")
	cookie, err := request.Cookie(adminCSRFCookie)
	if err != nil || header == "" || cookie.Value == "" || len(header) != len(cookie.Value) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) == 1
}

func (a *api) setAdminSessionCookie(response http.ResponseWriter, token string) {
	http.SetCookie(response, &http.Cookie{Name: adminSessionCookie, Value: token, Path: "/v1/admin", Domain: a.config.AdminSessionDomain, MaxAge: int(a.config.AdminSessionTTL.Seconds()), HttpOnly: true, Secure: a.config.AdminSecure, SameSite: http.SameSiteStrictMode})
}

func (a *api) clearAdminSessionCookie(response http.ResponseWriter) {
	http.SetCookie(response, &http.Cookie{Name: adminSessionCookie, Value: "", Path: "/v1/admin", Domain: a.config.AdminSessionDomain, MaxAge: -1, HttpOnly: true, Secure: a.config.AdminSecure, SameSite: http.SameSiteStrictMode})
}

func (a *api) adminIPHash(request *http.Request) string {
	return adminstore.HashIP(a.clientIP(request), a.config.AdminIPPepper)
}

func (a *api) adminLogin(response http.ResponseWriter, request *http.Request) {
	store, ok := a.requireAdminStore(response)
	if !ok {
		return
	}
	var input adminLoginRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if !a.allowRequest(response, request, "admin-login-peer", 20, time.Minute) {
		return
	}
	email, valid := normalizedEmail(input.Email)
	if !valid {
		if !spendDummyPassword(response, request) {
			return
		}
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "Email, password, or MFA code is incorrect.")
		return
	}
	// Bounded by the attempted email and by the peer, so a multi-IP attacker gets no fresh per-account budget.
	if !a.allowKeyed(response, request, "admin-login:"+adminstore.HashIP(email, a.config.AdminIPPepper), 5, time.Minute) {
		return
	}
	if len(input.Password) < 12 || len(input.Code) != 6 {
		if !spendDummyPassword(response, request) {
			return
		}
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "Email, password, or MFA code is incorrect.")
		return
	}
	admin, passwordHash, secret, lastUsedCounter, err := store.FindByEmail(request.Context(), email)
	if err != nil && !errors.Is(err, adminstore.ErrNotFound) && !errors.Is(err, adminstore.ErrSecretUnreadable) {
		writeLookupUnavailable(response, request, err)
		return
	}
	if err != nil {
		// The response stays identical so it reveals nothing about whether the email exists.
		if !errors.Is(err, adminstore.ErrNotFound) {
			requestLog(request.Context()).Warn("admin sign-in could not read the account",
				"reason", "the stored MFA secret did not decrypt",
				"error", err)
		}
		if !spendDummyPassword(response, request) {
			return
		}
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "Email, password, or MFA code is incorrect.")
		return
	}
	counter, totpOK := adminstore.VerifyTOTP(secret, input.Code, time.Now().UTC())
	passwordMatched := false
	if !admin.Suspended && admin.MFAVerified {
		matched, decided := checkPassword(response, request, passwordHash, input.Password)
		if !decided {
			return
		}
		passwordMatched = matched
	}
	if admin.Suspended || !admin.MFAVerified || !passwordMatched || !totpOK || counter <= lastUsedCounter {
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "Email, password, or MFA code is incorrect.")
		return
	}
	token, tokenHash, err := adminstore.NewToken()
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_login_unavailable", "Admin sign-in is temporarily unavailable.")
		return
	}
	if err := store.CreateSession(request.Context(), admin, tokenHash, a.adminIPHash(request), request.UserAgent(), time.Now().UTC().Add(a.config.AdminSessionTTL), counter); err != nil {
		if errors.Is(err, adminstore.ErrTOTPReplay) {
			writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "Email, password, or MFA code is incorrect.")
		} else {
			writeError(response, http.StatusServiceUnavailable, "admin_login_unavailable", "Admin sign-in is temporarily unavailable.")
		}
		return
	}
	a.setAdminSessionCookie(response, token)
	admin.Permissions = adminstore.EffectivePermissions(admin.Role)
	a.writeAdminIdentity(response, admin)
}

func (a *api) adminSetupBegin(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "admin-setup-begin", 10, time.Minute) {
		return
	}
	store, ok := a.requireAdminStore(response)
	if !ok {
		return
	}
	var input adminSetupRequest
	if !decodeAdminJSON(response, request, &input) || len(input.Token) < 32 {
		return
	}
	account, secret, err := store.SetupDetails(request.Context(), adminstore.HashToken(input.Token), time.Now().UTC())
	if err != nil {
		// A fresh link reporting itself expired means the encryption key does not match.
		if errors.Is(err, adminstore.ErrSecretUnreadable) {
			requestLog(request.Context()).Warn("admin setup link could not be opened",
				"reason", "SESAME_ADMIN_ENCRYPTION_KEY does not match the stored MFA secret")
		}
		writeError(response, http.StatusBadRequest, "admin_setup_expired", "That admin setup link is invalid or expired.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"email": account.Email, "role": account.Role, "secret": secret, "uri": adminstore.TOTPURI(account.Email, secret)})
}

func (a *api) adminSetupComplete(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "admin-setup-complete", 5, time.Minute) {
		return
	}
	store, ok := a.requireAdminStore(response)
	if !ok {
		return
	}
	var input adminSetupRequest
	if !decodeAdminJSON(response, request, &input) || len(input.Token) < 32 || !validPassword(input.Password) || len(input.Code) != 6 {
		writeError(response, http.StatusBadRequest, "invalid_admin_setup", "Use a password of 12 to 1024 characters and the current six-digit MFA code.")
		return
	}
	if refuseCommonPassword(response, input.Password) {
		return
	}
	_, secret, err := store.SetupDetails(request.Context(), adminstore.HashToken(input.Token), time.Now().UTC())
	counter, totpOK := adminstore.VerifyTOTP(secret, input.Code, time.Now().UTC())
	if err != nil || !totpOK {
		writeError(response, http.StatusBadRequest, "invalid_admin_setup", "The setup link or MFA code is invalid or expired.")
		return
	}
	passwordHash, err := hashPassword(response, request, input.Password)
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_setup_unavailable", "Admin setup is temporarily unavailable.")
		return
	}
	account, err := store.CompleteSetup(request.Context(), adminstore.HashToken(input.Token), passwordHash, time.Now().UTC(), a.adminIPHash(request), counter)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_setup_unavailable", "Admin setup is temporarily unavailable.")
		return
	}
	token, tokenHash, err := adminstore.NewToken()
	if err != nil || store.CreateSessionAfterSetup(request.Context(), account, tokenHash, a.adminIPHash(request), request.UserAgent(), time.Now().UTC().Add(a.config.AdminSessionTTL), counter) != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_setup_unavailable", "Admin setup completed, but the session could not be created. Sign in again.")
		return
	}
	a.setAdminSessionCookie(response, token)
	account.Permissions = adminstore.EffectivePermissions(account.Role)
	a.writeAdminIdentity(response, account)
}

func (a *api) adminForRequest(response http.ResponseWriter, request *http.Request) (adminstore.Account, bool) {
	account, _, _, ok := a.adminSessionForRequest(response, request)
	return account, ok
}

func (a *api) adminSessionForRequest(response http.ResponseWriter, request *http.Request) (adminstore.Account, []byte, time.Time, bool) {
	store, ok := a.requireAdminStore(response)
	if !ok {
		return adminstore.Account{}, nil, time.Time{}, false
	}
	cookie, err := request.Cookie(adminSessionCookie)
	if err != nil || cookie.Value == "" {
		writeError(response, http.StatusUnauthorized, "admin_not_authenticated", "Sign in with an admin account to continue.")
		return adminstore.Account{}, nil, time.Time{}, false
	}
	tokenHash := adminstore.HashToken(cookie.Value)
	account, authenticatedAt, err := store.AccountBySession(request.Context(), tokenHash)
	if err != nil && !errors.Is(err, adminstore.ErrNotFound) {
		writeLookupUnavailable(response, request, err)
		return adminstore.Account{}, nil, time.Time{}, false
	}
	if err != nil {
		a.clearAdminSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "admin_not_authenticated", "The admin session is invalid or expired.")
		return adminstore.Account{}, nil, time.Time{}, false
	}
	return account, tokenHash, authenticatedAt, true
}

func (a *api) requireAdminPermission(response http.ResponseWriter, request *http.Request, permission adminstore.Permission) (adminstore.Account, bool) {
	account, ok := a.adminForRequest(response, request)
	if !ok {
		return adminstore.Account{}, false
	}
	if !adminstore.Allowed(account.Role, permission) {
		writeError(response, http.StatusForbidden, "admin_forbidden", "Your admin role cannot perform this action.")
		return adminstore.Account{}, false
	}
	return account, true
}

func (a *api) requireAdminStepUp(response http.ResponseWriter, request *http.Request, permission adminstore.Permission) (adminstore.Account, bool) {
	account, _, authenticatedAt, ok := a.adminSessionForRequest(response, request)
	if !ok {
		return adminstore.Account{}, false
	}
	if !adminstore.Allowed(account.Role, permission) {
		writeError(response, http.StatusForbidden, "admin_forbidden", "Your admin role cannot perform this action.")
		return adminstore.Account{}, false
	}
	if time.Since(authenticatedAt) > a.config.AdminStepUpTTL {
		writeError(response, http.StatusForbidden, "admin_step_up_required", "Re-enter your admin password and MFA code to continue.")
		return adminstore.Account{}, false
	}
	return account, true
}

func (a *api) adminStepUp(response http.ResponseWriter, request *http.Request) {
	store, ok := a.requireAdminStore(response)
	if !ok {
		return
	}
	account, tokenHash, _, ok := a.adminSessionForRequest(response, request)
	if !ok {
		return
	}
	if !a.allowIdentity(response, request, "admin-step-up", account.ID, identityGuessLimit, identityGuessWindow) {
		return
	}
	if !a.allowRequest(response, request, "admin-step-up-peer", 20, time.Minute) {
		return
	}
	var input adminStepUpRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if input.Password == "" || input.Code == "" {
		writeError(response, http.StatusBadRequest, "invalid_admin_step_up", "Send the admin password and a current six-digit MFA code.")
		return
	}
	now := time.Now().UTC()
	passwordHash, err := store.PasswordHash(request.Context(), account.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_step_up_unavailable", "Admin re-authentication is temporarily unavailable.")
		return
	}
	matched, decided := checkPassword(response, request, passwordHash, input.Password)
	if !decided {
		return
	}
	if !matched {
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "The admin password or MFA code is incorrect.")
		return
	}
	secret, lastUsedCounter, err := store.TOTPSecret(request.Context(), account.ID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_step_up_unavailable", "Admin re-authentication is temporarily unavailable.")
		return
	}
	totpCounter, totpOK := adminstore.VerifyTOTP(secret, input.Code, now)
	if !totpOK || totpCounter <= lastUsedCounter {
		writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "The admin password or MFA code is incorrect.")
		return
	}
	if err := store.MarkSessionAuthenticated(request.Context(), account, tokenHash, a.adminIPHash(request), now, totpCounter); err != nil {
		if errors.Is(err, adminstore.ErrTOTPReplay) {
			writeError(response, http.StatusUnauthorized, "invalid_admin_credentials", "The admin password or MFA code is incorrect.")
			return
		}
		adminStoreError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"stepUpExpiresAt": now.Add(a.config.AdminStepUpTTL), "windowSeconds": int(a.config.AdminStepUpTTL.Seconds())})
}

func (a *api) adminMe(response http.ResponseWriter, request *http.Request) {
	account, ok := a.adminForRequest(response, request)
	if ok {
		a.writeAdminIdentity(response, account)
	}
}

func (a *api) adminLogout(response http.ResponseWriter, request *http.Request) {
	store, ok := a.requireAdminStore(response)
	if !ok {
		return
	}
	account, authenticated := a.adminForRequest(response, request)
	if !authenticated {
		return
	}
	if cookie, err := request.Cookie(adminSessionCookie); err == nil && cookie.Value != "" {
		if err := store.DeleteSession(request.Context(), account, adminstore.HashToken(cookie.Value), a.adminIPHash(request)); err != nil {
			adminStoreError(response, err)
			return
		}
	}
	a.clearAdminSessionCookie(response)
	response.WriteHeader(http.StatusNoContent)
}

func decodeAdminJSON(response http.ResponseWriter, request *http.Request, target any) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(response, http.StatusUnsupportedMediaType, "admin_json_required", "Admin requests must use application/json.")
		return false
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxAdminBodyBytes)
	body, err := io.ReadAll(request.Body)
	if err != nil || len(body) == 0 {
		writeError(response, http.StatusBadRequest, "invalid_admin_request", "The admin request could not be read.")
		return false
	}
	var raw any
	if json.Unmarshal(body, &raw) != nil {
		writeError(response, http.StatusBadRequest, "invalid_admin_request", "The admin request must be valid JSON.")
		return false
	}
	if containsVaultShapedField(raw) {
		writeError(response, http.StatusBadRequest, "vault_data_not_accepted", "The admin API does not accept vault data or vault credentials.")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_admin_request", "The admin request contains unsupported fields.")
		return false
	}
	return true
}

func containsVaultShapedField(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if _, forbidden := adminstore.VaultShapedFields[key]; forbidden {
				return true
			}
			if containsVaultShapedField(nested) {
				return true
			}
		}
	case []any:
		for _, nested := range typed {
			if containsVaultShapedField(nested) {
				return true
			}
		}
	}
	return false
}

func adminStoreError(response http.ResponseWriter, err error) {
	if errors.Is(err, adminstore.ErrNotFound) {
		writeError(response, http.StatusNotFound, "admin_record_not_found", "That record does not exist.")
		return
	}
	for _, refusal := range withheldRefusals {
		if errors.Is(err, refusal.err) {
			writeError(response, refusal.status, refusal.code, refusal.message)
			return
		}
	}
	if errors.Is(err, adminstore.ErrNotAllowed) {
		writeError(response, http.StatusConflict, "admin_action_not_allowed", "That admin action is not allowed.")
		return
	}
	if errors.Is(err, accounts.ErrPasswordWorkBusy) {
		writePasswordWorkBusy(response)
		return
	}
	writeError(response, http.StatusServiceUnavailable, "admin_action_unavailable", "The admin action could not be completed and no change was committed.")
}

func (a *api) writeAdminIdentity(response http.ResponseWriter, account adminstore.Account) {
	body := map[string]any{"admin": account, "deploymentProfile": a.config.DeploymentProfile, "billing": a.billingAvailable()}
	if a.config.mailTestEnabled() && adminstore.Allowed(account.Role, adminstore.PermissionUsersManage) {
		body["mailTestInvites"] = true
	}
	writeJSON(response, http.StatusOK, body)
}
