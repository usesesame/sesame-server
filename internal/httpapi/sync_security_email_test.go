package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"usesesame.app/backend/internal/busyrefusal"
)

func TestABusySyncRefusalStillReachesTheRequestLog(t *testing.T) {
	logged := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	outcome := &syncOutcome{ResponseWriter: logged}
	busyrefusal.Mark(outcome)
	outcome.WriteHeader(http.StatusServiceUnavailable)
	if !refusedAsBusy(logged, logged.statusCode()) {
		t.Fatal("the busy mark stopped at the Sync outcome wrapper")
	}
	if outcome.status != http.StatusServiceUnavailable {
		t.Fatalf("outcome status = %d", outcome.status)
	}
}

func TestEverySecurityEmailKindTheAPISendsIsListed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile(`"(security-[a-z-]+)"`)
	found := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "security_email_kinds.go" {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range literal.FindAllStringSubmatch(string(source), -1) {
			found[match[1]] = true
		}
	}
	if len(found) == 0 {
		t.Fatal("no security email kinds found in the API source")
	}
	for kind := range found {
		if !slices.Contains(SecurityEmailKinds, kind) {
			t.Errorf("the API sends %s, which SecurityEmailKinds does not list", kind)
		}
	}
	for _, kind := range SecurityEmailKinds {
		if !found[kind] {
			t.Errorf("SecurityEmailKinds lists %s, which the API never sends", kind)
		}
	}
}
