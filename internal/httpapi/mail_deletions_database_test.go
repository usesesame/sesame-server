package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMailDeletionRoutesServeOnlyTheMailEngine(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	ctx := context.Background()
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_mail_deletions`); err != nil {
		t.Fatalf("clear mail deletions: %v", err)
	}
	var id string
	if err := store.DB().QueryRowContext(ctx, `
		INSERT INTO sesame_mail_deletions (address, aliases) VALUES ('routed@mail.example.test', '{routed-alias@own.example.test}') RETURNING id
	`).Scan(&id); err != nil {
		t.Fatalf("insert: %v", err)
	}
	call := func(method, path, secret, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = "192.0.2.1:1234"
		if secret != "" {
			request.Header.Set(mailInternalAuthHeader, secret)
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	leftovers := `{"addresses":["routed@mail.example.test","old@mail.example.test"]}`
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/v1/internal/mail/deletions", ""},
		{http.MethodDelete, "/v1/internal/mail/deletions/" + id, ""},
		{http.MethodPost, "/v1/internal/mail/deletions/leftovers", leftovers},
	}
	for _, route := range routes {
		for _, secret := range []string{"", strings.Repeat("x", len(testMailInternalSecret))} {
			response := call(route.method, route.path, secret, route.body)
			if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "routed") {
				t.Fatalf("%s %s without the secret answered %d %s", route.method, route.path, response.Code, response.Body)
			}
		}
	}

	listed := call(http.MethodGet, "/v1/internal/mail/deletions", testMailInternalSecret, "")
	var page struct {
		Deletions []struct {
			ID, Address, DeletedAt string
			Aliases                []string
		}
		Withheld int
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &page); err != nil || listed.Code != http.StatusOK {
		t.Fatalf("list answered %d %s: %v", listed.Code, listed.Body, err)
	}
	if len(page.Deletions) != 1 || page.Deletions[0].ID != id || page.Deletions[0].Address != "routed@mail.example.test" ||
		len(page.Deletions[0].Aliases) != 1 || page.Deletions[0].DeletedAt == "" {
		t.Fatalf("list returned %+v", page)
	}
	if listed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the list may be cached: %q", listed.Header().Get("Cache-Control"))
	}
	if next := call(http.MethodGet, "/v1/internal/mail/deletions?after="+id, testMailInternalSecret, ""); strings.TrimSpace(next.Body.String()) != `{"deletions":[],"withheld":0}` {
		t.Fatalf("the next page is %s", next.Body)
	}
	if counts := call(http.MethodPost, "/v1/internal/mail/deletions/leftovers", testMailInternalSecret, leftovers); strings.TrimSpace(counts.Body.String()) != `{"leftover":1,"waiting":1}` {
		t.Fatalf("leftovers answered %d %s", counts.Code, counts.Body)
	}
	for range 2 {
		if gone := call(http.MethodDelete, "/v1/internal/mail/deletions/"+id, testMailInternalSecret, ""); gone.Code != http.StatusNoContent {
			t.Fatalf("forget answered %d %s", gone.Code, gone.Body)
		}
	}
	if left := call(http.MethodGet, "/v1/internal/mail/deletions", testMailInternalSecret, ""); strings.TrimSpace(left.Body.String()) != `{"deletions":[],"withheld":0}` {
		t.Fatalf("after forgetting: %s", left.Body)
	}
}
