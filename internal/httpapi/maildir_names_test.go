package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"usesesame.app/backend/internal/maildir"
)

func TestClosedNameClaimsAnswerServiceUnavailable(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeMailDirError(recorder, maildir.ErrNamesUnavailable)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", recorder.Code)
	}
	if recorder.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After header")
	}
	if !strings.Contains(recorder.Body.String(), `"mail_names_unavailable"`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}
