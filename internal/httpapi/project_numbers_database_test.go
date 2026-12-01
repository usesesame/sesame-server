package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	adminstore "usesesame.app/backend/internal/admin"
)

func TestTheOverviewGivesProjectCountsOnlyAndOnlyToAdmins(t *testing.T) {
	env := newSupportTestEnv(t)
	env.seedAccount(t, "numbers-account", "numbers-person@example.invalid")
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO sesame_desktop_connections (account_id, device_id, token_hash, device_name, platform, app_version, expires_at) VALUES ('numbers-account', 'numbers-device-0001', '\x0b01'::bytea, 'Casey laptop', 'linux', '0.7.0', NOW() + INTERVAL '30 days')`); err != nil {
		t.Fatal(err)
	}
	readonly := env.seedAdmin(t, "numbers-readonly", "numbers-readonly@example.invalid", adminstore.RoleReadonly)
	if anonymous := env.request(http.MethodGet, "/v1/admin/overview", nil, func(request *http.Request) { request.Header.Set("Origin", supportTestAdminOrigin) }); anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("an anonymous overview = %d", anonymous.Code)
	}
	response := env.adminRequest(t, readonly, http.MethodGet, "/v1/admin/overview", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("overview = %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Numbers adminstore.ProjectNumbers `json:"numbers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Numbers.Accounts < 1 || payload.Numbers.DesktopsLinked < 1 || len(payload.Numbers.Platforms) == 0 || payload.Numbers.Days == nil {
		t.Fatalf("project numbers = %+v", payload.Numbers)
	}
	for _, leak := range []string{"numbers-person", "numbers-account", "numbers-device", "Casey laptop", "example.invalid"} {
		if strings.Contains(response.Body.String(), leak) {
			t.Fatalf("the overview holds %q: %s", leak, response.Body.String())
		}
	}
}
