package busyrefusal_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"usesesame.app/backend/internal/busyrefusal"
)

type marking struct {
	http.ResponseWriter
	marked bool
}

func (m *marking) MarkRefusedAsBusy() { m.marked = true }

type wrapping struct{ http.ResponseWriter }

func (w wrapping) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestMarkingBusyWithoutARecorderDoesNothing(t *testing.T) {
	busyrefusal.Mark(httptest.NewRecorder())
	busyrefusal.Mark(nil)
	busyrefusal.Mark(wrapping{httptest.NewRecorder()})
}

func TestTheMarkReachesTheRecorderThroughWrappersAndStaysWithIt(t *testing.T) {
	inner := &marking{ResponseWriter: httptest.NewRecorder()}
	other := &marking{ResponseWriter: httptest.NewRecorder()}
	busyrefusal.Mark(wrapping{wrapping{inner}})
	if !inner.marked {
		t.Fatal("the mark did not reach the recorder behind two wrappers")
	}
	if other.marked {
		t.Fatal("the mark reached another response")
	}
}
