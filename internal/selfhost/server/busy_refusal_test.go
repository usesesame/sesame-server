package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"usesesame.app/backend/internal/busyrefusal"
)

type levelRecord struct {
	level slog.Level
	attrs map[string]string
}

type levelHandler struct {
	mu      *sync.Mutex
	records *[]levelRecord
}

func (h levelHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h levelHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Message != "Sesame server request" {
		return nil
	}
	attrs := map[string]string{}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.mu.Lock()
	*h.records = append(*h.records, levelRecord{level: record.Level, attrs: attrs})
	h.mu.Unlock()
	return nil
}
func (h levelHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h levelHandler) WithGroup(string) slog.Handler      { return h }

func TestSelfHostedBusyRefusalsAreWarnings(t *testing.T) {
	var mu sync.Mutex
	var records []levelRecord
	previous := slog.Default()
	slog.SetDefault(slog.New(levelHandler{mu: &mu, records: &records}))
	defer slog.SetDefault(previous)

	s := &server{metrics: newMetrics()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/busy", func(response http.ResponseWriter, _ *http.Request) {
		busyrefusal.Mark(response)
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Fictional busy answer.")
	})
	mux.HandleFunc("POST /v1/marked-then-failed", func(response http.ResponseWriter, _ *http.Request) {
		busyrefusal.Mark(response)
		writeError(response, http.StatusInternalServerError, "internal_error", "Fictional failure.")
	})
	mux.HandleFunc("POST /v1/real-outage", func(response http.ResponseWriter, _ *http.Request) {
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Fictional outage.")
	})
	mux.HandleFunc("POST /v1/busy-then-panic", func(response http.ResponseWriter, _ *http.Request) {
		busyrefusal.Mark(response)
		writeError(response, http.StatusServiceUnavailable, "sync_unavailable", "Fictional busy answer.")
		panic("fictional failure after a busy answer")
	})
	handler := s.wrap(mux)
	for _, path := range []string{"/v1/busy", "/v1/marked-then-failed", "/v1/real-outage", "/v1/busy-then-panic"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(records) != 4 {
		t.Fatalf("request lines = %+v, want four", records)
	}
	if records[0].level != slog.LevelWarn || records[0].attrs["refusal"] != "busy" || records[0].attrs["status"] != "503" {
		t.Fatalf("busy refusal line = %+v, want WARN with refusal busy and status 503", records[0])
	}
	for _, record := range records[1:] {
		if record.level != slog.LevelError {
			t.Fatalf("line %+v is not an error", record)
		}
		if _, marked := record.attrs["refusal"]; marked {
			t.Fatalf("line %+v carries a refusal field", record)
		}
	}
}
