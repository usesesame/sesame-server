package syncv3http

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"usesesame.app/backend/internal/syncsvc"
)

func TestAnUnexpectedServiceFailureIsLoggedForTheOperatorAndAnsweredWithoutDetail(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	recorder := httptest.NewRecorder()
	writeServiceError(recorder, errors.New("database is locked fictional-detail"))

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), "fictional-detail") {
		t.Fatalf("the response leaks the failure detail: %s", recorder.Body.String())
	}
	if !strings.Contains(logged.String(), "fictional-detail") {
		t.Fatalf("the failure was not logged: %q", logged.String())
	}

	logged.Reset()
	writeServiceError(httptest.NewRecorder(), syncsvc.ErrConflict)
	if logged.Len() != 0 {
		t.Fatalf("an expected refusal must not be logged as a failure: %q", logged.String())
	}
}

func TestAFullServerIsAnsweredWithItsOwnCodeAndNoDetail(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	recorder := httptest.NewRecorder()
	writeServiceError(recorder, fmt.Errorf("upload: %w: write /srv/sesame-fictional/sesame.db-wal: no space left on device", syncsvc.ErrStorageFull))

	if recorder.Code != http.StatusInsufficientStorage {
		t.Fatalf("status %d", recorder.Code)
	}
	want := `{"error":{"code":"sync_server_full","message":"This server has run out of storage space."}}` + "\n"
	if recorder.Body.String() != want {
		t.Fatalf("body %q, want %q", recorder.Body.String(), want)
	}
	if recorder.Header().Get("Retry-After") != "" {
		t.Fatalf("a full server asked for a retry after %q", recorder.Header().Get("Retry-After"))
	}
	if !strings.Contains(logged.String(), "sesame-fictional") {
		t.Fatalf("the failure was not logged for the operator: %q", logged.String())
	}

	direct := httptest.NewRecorder()
	WriteServerFull(direct)
	if direct.Code != http.StatusInsufficientStorage || direct.Body.String() != want {
		t.Fatalf("WriteServerFull = %d %q", direct.Code, direct.Body.String())
	}
}
