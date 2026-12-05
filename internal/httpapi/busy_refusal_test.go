package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"usesesame.app/backend/internal/busyrefusal"
)

func (r *recordingObserver) ObserveBusyRefusal(route string, elapsed time.Duration) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.seen = append(r.seen, observation{route: route, status: http.StatusServiceUnavailable, busy: true})
}

func requestLines(lines []loggedLine) []loggedLine {
	var found []loggedLine
	for _, line := range lines {
		if line["msg"] == "Sesame API request" {
			found = append(found, line)
		}
	}
	return found
}

func TestBusyPasswordRefusalsAreWarningsAndCountedAsBusy(t *testing.T) {
	installBusyPasswordWork(t)
	logs := captureRequestLogs(t)
	observer := &recordingObserver{}
	handler := New(Config{Accounts: &passwordTestStore{known: true}, AllowedOrigin: "https://account.example.invalid", AdminOrigin: "https://admin.example.invalid", RegistrationMode: "public", SessionDuration: time.Hour, RecentAuthDuration: time.Hour, Metrics: observer})
	request := jsonRequest(http.MethodPost, "/v1/auth/login", `{"email":"capacity@example.invalid","password":"fictional password"}`)
	request.Header.Set("Origin", "https://account.example.invalid")
	request.Header.Set("X-Sesame-CSRF", "fictional-csrf-token")
	request.AddCookie(&http.Cookie{Name: (&api{}).csrfCookieName(), Value: "fictional-csrf-token"})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	assertPasswordWorkBusy(t, "login through the middleware", response)

	lines := requestLines(logs())
	if len(lines) != 1 || lines[0]["level"] != "WARN" || lines[0]["refusal"] != "busy" || lines[0]["status"] != float64(http.StatusServiceUnavailable) {
		t.Fatalf("request lines = %v, want one WARN line with refusal busy and status 503", lines)
	}
	observer.mutex.Lock()
	defer observer.mutex.Unlock()
	if len(observer.seen) != 1 || !observer.seen[0].busy || observer.seen[0].route != "POST /v1/auth/login" {
		t.Fatalf("observations = %+v, want one busy refusal for the login route", observer.seen)
	}
}

func TestARealServiceUnavailableIsStillAnError(t *testing.T) {
	logs := captureRequestLogs(t)
	observer := &recordingObserver{}
	handler := New(Config{AllowedOrigin: "https://account.example.invalid", AdminOrigin: "https://admin.example.invalid", Metrics: observer})
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/account/support/ticket-fictional", nil))

	lines := requestLines(logs())
	if len(lines) != 1 || lines[0]["status"] != float64(http.StatusServiceUnavailable) || lines[0]["level"] != "ERROR" {
		t.Fatalf("request lines = %v, want one ERROR line with status 503", lines)
	}
	if _, marked := lines[0]["refusal"]; marked {
		t.Fatalf("a real failure carries a refusal field: %v", lines[0])
	}
	observer.mutex.Lock()
	defer observer.mutex.Unlock()
	if len(observer.seen) != 1 || observer.seen[0].busy || observer.seen[0].status != http.StatusServiceUnavailable {
		t.Fatalf("observations = %+v, want one plain 503", observer.seen)
	}
}

func TestABusyMarkDoesNotHideALaterFailure(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusOK, http.StatusTooManyRequests} {
		recorder := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
		busyrefusal.Mark(recorder)
		recorder.WriteHeader(status)
		if refusedAsBusy(recorder, recorder.statusCode()) {
			t.Fatalf("a marked response that answered %d counts as a busy refusal", status)
		}
	}
	recorder := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	busyrefusal.Mark(recorder)
	recorder.WriteHeader(http.StatusServiceUnavailable)
	if !refusedAsBusy(recorder, recorder.statusCode()) {
		t.Fatal("a marked 503 does not count as a busy refusal")
	}
	if refusedAsBusy(recorder, http.StatusInternalServerError) {
		t.Fatal("a marked 503 that the middleware turned into a 500 counts as a busy refusal")
	}
	unmarked := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	unmarked.WriteHeader(http.StatusServiceUnavailable)
	if refusedAsBusy(unmarked, unmarked.statusCode()) {
		t.Fatal("an unmarked 503 counts as a busy refusal")
	}
}

func TestAPanicAfterABusyRefusalIsStillAnError(t *testing.T) {
	logs := captureRequestLogs(t)
	observer := &recordingObserver{}
	service := &api{routes: newRouteRegistry(), config: Config{Metrics: observer}}
	mux := http.NewServeMux()
	service.route(mux, routePolicy{audience: audiencePublicMetadata}, "GET /v1/busy-then-panic", func(response http.ResponseWriter, _ *http.Request) {
		busyrefusal.Mark(response)
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Fictional busy answer.")
		panic("fictional failure after a busy answer")
	})
	service.finishRoutes(mux)
	func() {
		defer func() {
			if recovered := recover(); !isAbortPanic(recovered) {
				t.Fatalf("the middleware surfaced %v, want http.ErrAbortHandler", recovered)
			}
		}()
		service.secureMux(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/busy-then-panic", nil))
	}()
	lines := requestLines(logs())
	if len(lines) != 1 || lines[0]["level"] != "ERROR" {
		t.Fatalf("request lines = %v, want one ERROR line", lines)
	}
	if _, marked := lines[0]["refusal"]; marked {
		t.Fatalf("a request that panicked carries a refusal field: %v", lines[0])
	}
	observer.mutex.Lock()
	defer observer.mutex.Unlock()
	if len(observer.seen) != 1 || observer.seen[0].busy {
		t.Fatalf("observations = %+v, want one request that is not counted as busy", observer.seen)
	}
}
