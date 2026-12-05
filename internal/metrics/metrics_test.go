package metrics

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTheExpositionCountsRequestsByRouteAndStatusClass(t *testing.T) {
	registry := New()
	registry.ObserveRequest("GET /v1/sync/state", 200, 20*time.Millisecond)
	registry.ObserveRequest("GET /v1/sync/state", 204, 10*time.Millisecond)
	registry.ObserveRequest("GET /v1/sync/state", 503, 5*time.Millisecond)
	registry.ObserveRequest("unmatched", 404, time.Millisecond)
	registry.ObserveRequest("odd", 999, time.Millisecond)
	registry.ObserveBusyRefusal("POST /v1/sync/snapshots", time.Millisecond)
	var out strings.Builder
	if _, err := registry.WriteTo(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"# TYPE sesame_http_requests_total counter\n",
		`sesame_http_requests_total{route="GET /v1/sync/state",status="2xx"} 2` + "\n",
		`sesame_http_requests_total{route="GET /v1/sync/state",status="5xx"} 1` + "\n",
		`sesame_http_requests_total{route="unmatched",status="4xx"} 1` + "\n",
		`sesame_http_requests_total{route="odd",status="other"} 1` + "\n",
		`sesame_http_requests_total{route="POST /v1/sync/snapshots",status="busy"} 1` + "\n",
		`sesame_http_request_seconds_total{route="GET /v1/sync/state",status="2xx"} 0.03` + "\n",
		"sesame_go_goroutines ",
		"sesame_go_heap_bytes ",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("exposition lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, `route="GET /v1/sync/state",status="2xx"`) > strings.Index(text, `route="GET /v1/sync/state",status="5xx"`) {
		t.Fatal("the exposition is not sorted")
	}
}

func TestPoolsAndCountersAreReadAtScrapeTime(t *testing.T) {
	registry := New()
	waits := int64(3)
	registry.AddPool("accounts", func() sql.DBStats {
		return sql.DBStats{MaxOpenConnections: 25, OpenConnections: 7, InUse: 4, WaitCount: waits, WaitDuration: 1500 * time.Millisecond}
	})
	retries := uint64(2)
	registry.AddCounter("sesame_sync_conflict_retries_total", "Sync updates retried.", func() uint64 { return retries })
	read := func() string {
		var out strings.Builder
		if _, err := registry.WriteTo(&out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	first := read()
	for _, want := range []string{
		`sesame_db_open_connections{pool="accounts"} 7`,
		`sesame_db_in_use_connections{pool="accounts"} 4`,
		`sesame_db_max_open_connections{pool="accounts"} 25`,
		`sesame_db_waits_total{pool="accounts"} 3`,
		`sesame_db_wait_seconds_total{pool="accounts"} 1.5`,
		"# TYPE sesame_sync_conflict_retries_total counter\nsesame_sync_conflict_retries_total 2\n",
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("exposition lacks %q:\n%s", want, first)
		}
	}
	waits, retries = 9, 5
	second := read()
	if !strings.Contains(second, `sesame_db_waits_total{pool="accounts"} 9`) || !strings.Contains(second, "sesame_sync_conflict_retries_total 5\n") {
		t.Fatalf("a scrape did not read the current values:\n%s", second)
	}
}

func TestLabelValuesAreEscaped(t *testing.T) {
	registry := New()
	registry.ObserveRequest("GET /a\"b\\c\nd", 200, time.Millisecond)
	var out strings.Builder
	if _, err := registry.WriteTo(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `route="GET /a\"b\\c\nd"`) {
		t.Fatalf("label not escaped:\n%s", out.String())
	}
}

func TestTheHandlerServesOnlyMetricsWithGET(t *testing.T) {
	registry := New()
	registry.ObserveRequest("GET /livez", 200, time.Millisecond)
	handler := registry.Handler()
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/metrics", http.StatusOK},
		{http.MethodHead, "/metrics", http.StatusOK},
		{http.MethodPost, "/metrics", http.StatusMethodNotAllowed},
		{http.MethodGet, "/", http.StatusNotFound},
		{http.MethodGet, "/metrics/extra", http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != tc.status {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, response.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			if got := response.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
				t.Fatalf("content type = %q", got)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("metrics may be cached")
			}
			if tc.method == http.MethodHead && response.Body.Len() != 0 {
				t.Fatal("HEAD returned a body")
			}
			if tc.method == http.MethodGet && !strings.Contains(response.Body.String(), `route="GET /livez"`) {
				t.Fatalf("GET body = %s", response.Body.String())
			}
		}
	}
}

func TestConcurrentObservationsAreAllCounted(t *testing.T) {
	registry := New()
	done := make(chan struct{})
	for range 8 {
		go func() {
			for range 1000 {
				registry.ObserveRequest("GET /v1/sync/state", 200, time.Microsecond)
			}
			done <- struct{}{}
		}()
	}
	for range 8 {
		<-done
	}
	var out strings.Builder
	if _, err := registry.WriteTo(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `sesame_http_requests_total{route="GET /v1/sync/state",status="2xx"} 8000`) {
		t.Fatalf("lost observations:\n%s", out.String())
	}
}
