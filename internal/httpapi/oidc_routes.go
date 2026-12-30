package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
)

const maxOIDCBodyBytes = 16 * 1024

type oidcApproveRequest struct {
	RequestID string `json:"requestId"`
}

func (a *api) oidcRoute(mux *http.ServeMux, policy routePolicy, pattern string, handler http.HandlerFunc) {
	if a.config.OIDC == nil {
		return
	}
	a.route(mux, policy, pattern, handler)
}

func (a *api) registerOIDCRoutes(mux *http.ServeMux) {
	oidcPolicy := routePolicy{audience: audienceOIDCProvider}
	web := routePolicy{audience: audienceWebsiteSession}
	privateWebRead := routePolicy{audience: audienceWebsiteSession, requireWebOrigin: true}

	a.oidcRoute(mux, oidcPolicy, "GET /.well-known/openid-configuration", a.oidcDiscovery)
	a.oidcRoute(mux, oidcPolicy, "GET /oauth/keys", a.oidcKeys)
	a.oidcRoute(mux, oidcPolicy, "GET /oauth/authorize", a.oidcAuthorize)
	a.oidcRoute(mux, oidcPolicy, "GET /oauth/authorize/callback", a.oidcCallback)
	a.oidcRoute(mux, oidcPolicy, "POST /oauth/token", a.oidcToken)
	a.oidcRoute(mux, oidcPolicy, "GET /oauth/userinfo", a.oidcUserInfo)
	a.oidcRoute(mux, oidcPolicy, "POST /oauth/userinfo", a.oidcUserInfo)
	a.oidcRoute(mux, oidcPolicy, "POST /oauth/introspect", a.oidcIntrospect)
	a.oidcRoute(mux, oidcPolicy, "POST /oauth/revoke", a.oidcRevoke)
	a.oidcRoute(mux, oidcPolicy, "GET "+oidcprovider.PathEndSession, a.oidcEndSession)

	a.oidcRoute(mux, privateWebRead, "GET /v1/account/oidc/requests/{requestID}", a.accountOIDCRequest)
	a.oidcRoute(mux, web, "POST /v1/account/oidc/approve", a.accountOIDCApprove)
}

func (a *api) serveOIDCBounded(response http.ResponseWriter, request *http.Request, bucket string, limit int) {
	if !a.allowRequest(response, request, bucket, limit, time.Minute) {
		return
	}
	if request.Body != nil {
		request.Body = http.MaxBytesReader(response, request.Body, maxOIDCBodyBytes)
	}
	a.config.OIDC.Handler().ServeHTTP(response, request)
}

func (a *api) oidcDiscovery(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-discovery", 300)
}

func (a *api) oidcKeys(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-keys", 300)
}

func (a *api) oidcAuthorize(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "oidc-authorize", 60, time.Minute) {
		return
	}
	if request.Body != nil {
		request.Body = http.MaxBytesReader(response, request.Body, maxOIDCBodyBytes)
	}
	a.config.OIDC.Handler().ServeHTTP(response, a.withSignedInBrowser(request))
}

func (a *api) firstPartyClientID() string {
	if a.config.MailDir == nil {
		return ""
	}
	return a.config.MailDir.OIDCClientID()
}

func (a *api) withSignedInBrowser(request *http.Request) *http.Request {
	clientID := a.firstPartyClientID()
	if clientID == "" || request.URL.Query().Get("client_id") != clientID {
		return request
	}
	store, ok := a.config.Accounts.(accounts.AccountSecurityStore)
	if !ok {
		return request
	}
	cookie, err := request.Cookie(a.sessionCookieName())
	if err != nil || cookie.Value == "" {
		return request
	}
	user, session, err := store.SessionForToken(request.Context(), accounts.HashSessionToken(cookie.Value))
	if err != nil || !user.Ready || user.Suspended {
		return request
	}
	return request.WithContext(oidcprovider.WithSignedInBrowser(request.Context(), oidcprovider.SignedInBrowser{
		ClientID:           clientID,
		AccountID:          user.ID,
		SessionID:          session.ID,
		SecurityGeneration: session.SecurityGeneration,
		AuthTime:           session.AuthenticatedAt,
		OnFirstApproval: func(ctx context.Context) {
			a.recordAccountEvent(ctx, user.ID, "oidc_sign_in", browserLabel(request), nil)
		},
	}))
}

func (a *api) oidcToken(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-token", 120)
}

func (a *api) oidcUserInfo(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-userinfo", 240)
}

func (a *api) oidcIntrospect(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-introspect", 240)
}

func (a *api) oidcRevoke(response http.ResponseWriter, request *http.Request) {
	a.serveOIDCBounded(response, request, "oidc-revoke", 120)
}

type endSessionWriter struct {
	http.ResponseWriter
	beforeHeader func(http.ResponseWriter)
	wrote        bool
}

func (w *endSessionWriter) WriteHeader(status int) {
	if !w.wrote {
		w.wrote = true
		w.beforeHeader(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *endSessionWriter) Write(body []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (a *api) oidcEndSession(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "oidc-end-session", 60, time.Minute) {
		return
	}
	ctx := request.Context()
	ended := false
	if a.config.Accounts != nil {
		if cookie, err := request.Cookie(a.sessionCookieName()); err == nil && cookie.Value != "" {
			tokenHash := accounts.HashSessionToken(cookie.Value)
			user, err := a.config.Accounts.UserBySession(ctx, tokenHash)
			switch {
			case err == nil:
				ctx = oidcprovider.WithBrowserSession(ctx, user.ID, func(endCtx context.Context) error {
					if err := a.config.Accounts.DeleteSession(endCtx, tokenHash); err != nil {
						return err
					}
					ended = true
					return nil
				})
			case !errors.Is(err, accounts.ErrNotFound):
				writeLookupUnavailable(response, request, err)
				return
			}
		}
	}
	writer := &endSessionWriter{ResponseWriter: response, beforeHeader: func(w http.ResponseWriter) {
		if ended {
			a.clearSessionCookie(w)
		}
	}}
	a.config.OIDC.Handler().ServeHTTP(writer, request.WithContext(ctx))
}

func (a *api) oidcCallback(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "oidc-callback", 60, time.Minute) {
		return
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if !user.Ready || user.Suspended {
		writeError(response, http.StatusForbidden, "oidc_account_ineligible", "Your account cannot complete this sign-in.")
		return
	}
	id := strings.TrimSpace(request.URL.Query().Get("id"))
	if id == "" {
		writeError(response, http.StatusBadRequest, "invalid_oidc_request", "Sign-in request id is required.")
		return
	}
	if err := a.config.OIDC.VerifyCallbackOwner(request.Context(), id, user.ID, session.ID, session.SecurityGeneration); err != nil {
		if errors.Is(err, oidcprovider.ErrAuthRequestOwner) {
			writeError(response, http.StatusForbidden, "oidc_request_mismatch", "This sign-in request does not belong to your account.")
			return
		}
		if errors.Is(err, oidcprovider.ErrAccountIneligible) {
			writeError(response, http.StatusForbidden, "oidc_account_ineligible", "Your account cannot complete this sign-in.")
			return
		}
		writeError(response, http.StatusBadRequest, "invalid_oidc_request", "This sign-in request is invalid or expired.")
		return
	}
	a.config.OIDC.Handler().ServeHTTP(response, request)
}

func (a *api) accountOIDCRequest(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "oidc-inspect", 60, time.Minute) {
		return
	}
	user, session, _, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if !user.Ready {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before signing in to Sesame apps.")
		return
	}
	id := strings.TrimSpace(request.PathValue("requestID"))
	if id == "" {
		writeError(response, http.StatusBadRequest, "invalid_oidc_request", "Sign-in request id is required.")
		return
	}
	record, err := a.config.OIDC.PendingAuthRequest(request.Context(), id)
	if err != nil {
		writeError(response, http.StatusNotFound, "oidc_request_not_found", "This sign-in request is invalid or expired.")
		return
	}
	confirmed := !record.NeedsConfirmation()
	signInAgain := record.NeedsSignIn(session.AuthenticatedAt)
	if oidcprovider.AsksForSignIn(record.ID) {
		confirmed = !signInAgain
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"requestId":   record.ID,
		"clientId":    record.ClientID,
		"signInAgain": signInAgain,
		"skipConfirm": record.ClientID == a.firstPartyClientID() && confirmed,
		"redirectUri": record.RedirectURI,
		"scopes":      record.Scopes,
		"expiresAt":   record.ExpiresAt.UTC(),
	})
}

func (a *api) accountOIDCApprove(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "oidc-approve", 30, time.Minute) {
		return
	}
	user, session, sessionTokenHash, ok := a.sessionForRequest(response, request)
	if !ok {
		return
	}
	if !user.Ready {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before signing in to Sesame apps.")
		return
	}
	if user.Suspended {
		writeError(response, http.StatusLocked, "account_suspended", "This Sesame account is suspended.")
		return
	}
	var input oidcApproveRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_oidc_request", "Sign-in request body is invalid.") {
		return
	}
	requestID := strings.TrimSpace(input.RequestID)
	if requestID == "" {
		writeError(response, http.StatusBadRequest, "invalid_oidc_request", "Sign-in request id is required.")
		return
	}
	if oidcprovider.AsksForSignIn(requestID) && !a.dropSessionConfirmation(response, request, sessionTokenHash) {
		return
	}
	callbackURL, err := a.config.OIDC.ApproveAuthRequest(request.Context(), requestID, user.ID, session.ID, session.SecurityGeneration, session.AuthenticatedAt)
	if errors.Is(err, oidcprovider.ErrAccountIneligible) {
		writeError(response, http.StatusForbidden, "oidc_account_ineligible", "Your account cannot complete this sign-in.")
		return
	}
	if errors.Is(err, oidcprovider.ErrSignInRequired) {
		writeError(response, http.StatusForbidden, "confirmation_required", "Confirm it's you to continue.")
		return
	}
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_oidc_request", "This sign-in request is invalid or expired.")
		return
	}
	a.recordAccountEvent(request.Context(), user.ID, "oidc_sign_in", browserLabel(request), nil)
	writeJSON(response, http.StatusOK, map[string]any{"redirectUrl": callbackURL})
}
