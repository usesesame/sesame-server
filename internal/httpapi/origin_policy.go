package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"
)

type routeAudience uint8

const (
	audienceUnknown routeAudience = iota
	audiencePublicMetadata
	audienceWebsiteSession
	audienceAdminConsole
	audienceDesktopClient
	audienceReleasePipeline
	audienceBillingProvider
	audienceOIDCProvider
	audienceMailAPI
	audienceMailInternal
)

type routePolicy struct {
	audience             routeAudience
	requireWebOrigin     bool
	streamsBody          bool
	acceptsDesktopClient bool
}

const RequestDeadline = 15 * time.Second

type routeRegistry struct {
	policies  map[string]routePolicy
	preflight map[string][]routePolicy
	methods   map[string][]string
}

func newRouteRegistry() *routeRegistry {
	return &routeRegistry{
		policies:  make(map[string]routePolicy),
		preflight: make(map[string][]routePolicy),
		methods:   make(map[string][]string),
	}
}

var audienceSeverity = []routeAudience{
	audienceAdminConsole, audienceMailInternal, audienceDesktopClient, audienceBillingProvider, audienceMailAPI, audienceWebsiteSession, audienceReleasePipeline, audienceOIDCProvider, audiencePublicMetadata,
}

func strictestAudience(policies []routePolicy) routeAudience {
	for _, severity := range audienceSeverity {
		for _, policy := range policies {
			if policy.audience == severity {
				return policy.audience
			}
		}
	}
	return audienceUnknown
}

func (a *api) route(mux *http.ServeMux, policy routePolicy, pattern string, handler http.HandlerFunc) {
	if _, duplicate := a.routes.policies[pattern]; duplicate {
		panic("duplicate route registration: " + pattern)
	}
	a.routes.policies[pattern] = policy
	if method, bare, ok := strings.Cut(pattern, " "); ok && method != http.MethodOptions {
		a.routes.preflight[bare] = append(a.routes.preflight[bare], policy)
		a.routes.methods[bare] = appendUniqueMethod(a.routes.methods[bare], method)
	}
	mux.HandleFunc(pattern, handler)
}

func (a *api) projectRoute(mux *http.ServeMux, policy routePolicy, pattern string, handler http.HandlerFunc) {
	if !a.projectProfile() {
		return
	}
	a.route(mux, policy, pattern, handler)
}

func (a *api) finishRoutes(mux *http.ServeMux) {
	for bare, policies := range a.routes.preflight {
		merged := routePolicy{audience: strictestAudience(policies), requireWebOrigin: everyRequireWebOrigin(policies)}
		a.routes.policies["OPTIONS "+bare] = merged
		mux.HandleFunc(http.MethodOptions+" "+bare, a.preflightFor(merged))
	}
}

func everyRequireWebOrigin(policies []routePolicy) bool {
	required := false
	for _, policy := range policies {
		required = required || policy.requireWebOrigin
	}
	return required
}

func (a *api) preflightFor(policy routePolicy) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		origin := request.Header.Get("Origin")
		expected := a.expectedOrigin(policy.audience)
		switch {
		case policy.audience == audienceAdminConsole && (expected == "" || origin != expected):
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This origin is not allowed.")
			return
		case (policy.audience == audienceDesktopClient || policy.audience == audienceBillingProvider || policy.audience == audienceMailInternal) && origin != "":
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This origin is not allowed.")
			return
		case policy.audience == audienceMailAPI:
			if origin != "" && origin != expected && (a.config.MailOrigin == "" || origin != a.config.MailOrigin) {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This origin is not allowed.")
				return
			}
			a.writeCORSHeaders(response, request, policy.audience)
			response.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
			response.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Sesame-CSRF")
			response.Header().Set("Access-Control-Max-Age", "600")
			response.WriteHeader(http.StatusNoContent)
			return
		case policy.audience == audienceOIDCProvider:
			if !isBrowserOIDCCORSPath(request.URL.Path) || (origin != "" && (a.config.MailOrigin == "" || origin != a.config.MailOrigin)) {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This origin is not allowed.")
				return
			}
			a.writeCORSHeaders(response, request, policy.audience)
			response.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			response.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			response.Header().Set("Access-Control-Max-Age", "600")
			response.WriteHeader(http.StatusNoContent)
			return
		case origin != "" && origin != expected:
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This origin is not allowed.")
			return
		}
		a.writeCORSHeaders(response, request, policy.audience)
		response.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
		response.Header().Set("Access-Control-Allow-Headers", "Content-Type, Idempotency-Key, X-Sesame-CSRF")
		response.Header().Set("Access-Control-Max-Age", "600")
		response.WriteHeader(http.StatusNoContent)
	}
}

func appendUniqueMethod(methods []string, method string) []string {
	for _, existing := range methods {
		if existing == method {
			return methods
		}
	}
	return append(methods, method)
}

var methodsInAllowOrder = []string{
	http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete,
}

func (a *api) allowedMethodsOnPath(request *http.Request, mux *http.ServeMux) (string, bool) {
	for _, probe := range methodsInAllowOrder {
		candidate := request.Clone(request.Context())
		candidate.Method = probe
		if _, pattern := mux.Handler(candidate); pattern != "" {
			_, bare, ok := strings.Cut(pattern, " ")
			if !ok || len(a.routes.methods[bare]) == 0 {
				continue
			}
			var allow []string
			for _, method := range methodsInAllowOrder {
				if containsString(a.routes.methods[bare], method) {
					allow = append(allow, method)
				}
			}
			return strings.Join(append(allow, http.MethodOptions), ", "), true
		}
	}
	return "", false
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (a *api) expectedOrigin(audience routeAudience) string {
	switch audience {
	case audienceAdminConsole:
		return a.config.AdminOrigin
	case audienceBillingProvider, audienceOIDCProvider, audienceMailInternal:
		return ""
	}
	return a.config.AllowedOrigin
}

func isUnsafeMethod(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

func isBrowserOIDCCORSPath(path string) bool {
	switch path {
	case "/.well-known/openid-configuration", "/oauth/keys", "/oauth/token", "/oauth/userinfo", "/oauth/revoke":
		return true
	default:
		return false
	}
}

func (a *api) writeCORSHeaders(response http.ResponseWriter, request *http.Request, audience routeAudience) {
	origin := request.Header.Get("Origin")
	expected := a.expectedOrigin(audience)
	publicSiteRead := audience == audiencePublicMetadata && origin != "" &&
		a.config.PublicSiteOrigin != "" && origin == a.config.PublicSiteOrigin && !isUnsafeMethod(request.Method)
	if origin != "" && origin == expected {
		response.Header().Set("Access-Control-Allow-Origin", origin)
		response.Header().Set("Access-Control-Allow-Credentials", "true")
		response.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
		response.Header().Set("Vary", "Origin")
	} else if audience == audienceMailAPI && origin != "" && a.config.MailOrigin != "" && origin == a.config.MailOrigin {
		response.Header().Set("Access-Control-Allow-Origin", origin)
		response.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
		response.Header().Set("Vary", "Origin")
	} else if audience == audienceOIDCProvider && isBrowserOIDCCORSPath(request.URL.Path) && origin != "" && a.config.MailOrigin != "" && origin == a.config.MailOrigin {
		response.Header().Set("Access-Control-Allow-Origin", origin)
		response.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
		response.Header().Set("Vary", "Origin")
	} else if publicSiteRead {
		// Deliberately without Access-Control-Allow-Credentials: public-site reads are anonymous.
		response.Header().Set("Access-Control-Allow-Origin", origin)
		response.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
		response.Header().Set("Vary", "Origin")
	}
}

func (a *api) enforce(response http.ResponseWriter, request *http.Request, policy routePolicy) bool {
	audience := policy.audience
	origin := request.Header.Get("Origin")
	expected := a.expectedOrigin(audience)
	a.writeCORSHeaders(response, request, audience)

	if audience == audienceMailInternal {
		if origin != "" {
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This endpoint is not available from a browser.")
			return false
		}
		return true
	}
	if audience == audienceMailAPI {
		hasAuthHeader := strings.TrimSpace(request.Header.Get("Authorization")) != ""
		if hasAuthHeader {
			allowedMailOrigin := origin == "" || origin == expected || (a.config.MailOrigin != "" && origin == a.config.MailOrigin)
			if !allowedMailOrigin {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This request origin is not allowed.")
				return false
			}
			return true
		}
		if expected == "" || origin != expected {
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This request origin is not allowed.")
			return false
		}
		if isUnsafeMethod(request.Method) && !a.validCSRF(request) {
			writeError(response, http.StatusForbidden, "invalid_csrf", "Refresh the Sesame website and try again.")
			return false
		}
		return true
	}

	if isUnsafeMethod(request.Method) {
		switch audience {
		case audienceWebsiteSession:
			if origin == "" && policy.acceptsDesktopClient {
				break
			}
			if origin != expected {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This request origin is not allowed.")
				return false
			}
			if !a.validCSRF(request) {
				writeError(response, http.StatusForbidden, "invalid_csrf", "Refresh the Sesame website and try again.")
				return false
			}
		case audienceAdminConsole:
			if expected == "" || origin != expected {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This request must come from the Sesame admin app.")
				return false
			}
			if !a.validAdminCSRF(request) {
				writeError(response, http.StatusForbidden, "invalid_csrf", "Refresh the Sesame admin app and try again.")
				return false
			}
		case audienceDesktopClient:
			if origin != "" {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "Desktop linking is not available from a browser.")
				return false
			}
		case audienceBillingProvider:
			if origin != "" {
				writeError(response, http.StatusForbidden, "origin_not_allowed", "This endpoint is not available from a browser.")
				return false
			}
		}
	} else if audience == audienceAdminConsole {
		if expected == "" || origin != expected {
			writeError(response, http.StatusForbidden, "origin_not_allowed", "This request must come from the Sesame admin app.")
			return false
		}
	} else if audience == audienceWebsiteSession && policy.requireWebOrigin && origin != expected {
		writeError(response, http.StatusForbidden, "origin_not_allowed", "This request must come from the Sesame website.")
		return false
	}
	if audience == audiencePublicMetadata && (request.ContentLength > 0 || len(request.TransferEncoding) > 0) {
		request.Body.Close()
		writeError(response, http.StatusUnsupportedMediaType, "request_body_not_supported", "This public metadata API does not accept request bodies.")
		return false
	}
	return true
}

func (a *api) secureMux(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		started := time.Now()
		requestID := requestIDFor(request)
		request = request.WithContext(context.WithValue(request.Context(), requestIDContextKey{}, requestID))
		recorder := &statusRecorder{ResponseWriter: response}
		response = recorder
		response.Header().Set(requestIDHeader, requestID)
		response.Header().Set("X-Content-Type-Options", "nosniff")
		response.Header().Set("Referrer-Policy", "no-referrer")
		response.Header().Set("Cross-Origin-Resource-Policy", "same-site")
		response.Header().Set("X-Frame-Options", "DENY")
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		response.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")

		_, pattern := mux.Handler(request)
		policy, matched := a.routes.policies[pattern]
		loggedPattern := pattern
		if !matched {
			loggedPattern = ""
		}
		if !policy.streamsBody {
			ctx, cancel := context.WithTimeout(request.Context(), RequestDeadline)
			defer cancel()
			request = request.WithContext(ctx)
		}
		completed := false
		defer func() {
			var recovered any
			if !completed {
				recovered = recover()
			}
			if recovered != nil && !isAbortPanic(recovered) {
				location := panicLocation()
				requestLog(request.Context()).Error("Sesame API request panicked", "route", routeLabel(loggedPattern), "panicType", fmt.Sprintf("%T", recovered),
					"panicFunction", location.Function, "panicFile", location.File, "panicLine", location.Line)
				if !recorder.committed() {
					recorder.Header().Del("Set-Cookie")
					recorder.Header().Del("Content-Length")
					recorder.Header().Del("ETag")
					recorder.Header().Set("Cache-Control", "no-store")
					writeError(recorder, http.StatusInternalServerError, "internal_error", "Sesame could not complete that request.")
					recovered = nil
				}
			}
			status := recorder.statusCode()
			if !completed && !recorder.committed() {
				status = http.StatusInternalServerError
			}
			busy := completed && refusedAsBusy(recorder, status)
			logRequest(request, loggedPattern, policy.audience, status, busy, started)
			if a.config.Metrics != nil {
				if busy {
					a.config.Metrics.ObserveBusyRefusal(routeLabel(loggedPattern), time.Since(started))
				} else {
					a.config.Metrics.ObserveRequest(routeLabel(loggedPattern), status, time.Since(started))
				}
			}
			if recovered != nil {
				panic(http.ErrAbortHandler)
			}
		}()
		a.dispatch(mux, response, request, pattern, policy, matched)
		completed = true
	})
}

func panicLocation() runtime.Frame {
	callers := make([]uintptr, 64)
	frames := runtime.CallersFrames(callers[:runtime.Callers(2, callers)])
	unwinding := false
	for {
		frame, more := frames.Next()
		if frame.Function == "runtime.gopanic" {
			unwinding = true
		} else if unwinding && !strings.HasPrefix(frame.Function, "runtime.") {
			return frame
		}
		if !more {
			return runtime.Frame{Function: "unknown"}
		}
	}
}

func isAbortPanic(recovered any) bool {
	err, isError := recovered.(error)
	return isError && errors.Is(err, http.ErrAbortHandler)
}

func (a *api) dispatch(mux *http.ServeMux, response http.ResponseWriter, request *http.Request, pattern string, policy routePolicy, matched bool) {
	switch {
	case matched && strings.HasPrefix(pattern, http.MethodOptions+" "):
		mux.ServeHTTP(response, request)
	case matched:
		if a.enforce(response, request, policy) {
			mux.ServeHTTP(response, request)
		}
	default:
		if allow, known := a.allowedMethodsOnPath(request, mux); known {
			response.Header().Set("Allow", allow)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "This endpoint does not allow that method.")
			return
		}
		mux.ServeHTTP(response, request)
	}
}

func newRequestID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "unavailable"
	}
	return base64.RawURLEncoding.EncodeToString(bytes)
}
