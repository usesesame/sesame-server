package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	adminstore "usesesame.app/backend/internal/admin"
)

func (e *supportTestEnv) projectNumbers(t *testing.T, actor adminstore.Account) (adminstore.ProjectNumbers, bool, string) {
	t.Helper()
	response := e.adminRequest(t, actor, http.MethodGet, "/v1/admin/overview", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("overview = %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Overview *adminstore.Overview       `json:"overview"`
		Numbers  *adminstore.ProjectNumbers `json:"numbers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Overview == nil {
		t.Fatalf("the overview is missing: %s", response.Body.String())
	}
	if payload.Numbers == nil {
		return adminstore.ProjectNumbers{}, false, response.Body.String()
	}
	return *payload.Numbers, true, response.Body.String()
}

func namedCount(counts []adminstore.NamedCount, name string) int {
	for _, count := range counts {
		if count.Name == name {
			return count.Count
		}
	}
	return 0
}

func TestTheOverviewCountsOnlyLiveDesktopsAndGroupsTextItDoesNotKnow(t *testing.T) {
	env := newSupportTestEnv(t)
	reader := env.seedAdmin(t, "numbers-readonly", "numbers-readonly@example.invalid", adminstore.RoleReadonly)
	before, shown, _ := env.projectNumbers(t, reader)
	if !shown {
		t.Fatal("a readonly admin got no project numbers")
	}
	env.seedAccount(t, "numbers-account", "numbers-person@example.invalid")
	exec := func(query string) {
		t.Helper()
		if _, err := env.db.ExecContext(context.Background(), query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO sesame_desktop_connections (token_hash, account_id, device_id, device_name, platform, app_version, expires_at, last_seen_at) VALUES
		('\x0c01'::bytea, 'numbers-account', 'numbers-device-live', 'Casey laptop', 'linux', '0.7.0', NOW() + INTERVAL '30 days', NOW()),
		('\x0c02'::bytea, 'numbers-account', 'numbers-device-expired', 'Old laptop', 'windows', '0.6.0', NOW() - INTERVAL '1 minute', NOW()),
		('\x0c03'::bytea, 'numbers-account', 'numbers-device-odd', 'Casey tower', 'casey@example.invalid', '0.7.0-casey', NOW() + INTERVAL '30 days', NOW() - INTERVAL '8 days')`)
	exec(`INSERT INTO sesame_licences (id, account_id, product, status, source) VALUES ('numbers-licence-live', 'numbers-account', 'sync', 'active', 'manual')`)
	exec(`INSERT INTO sesame_account_events (id, account_id, event_type, label, created_at, expires_at) VALUES
		('numbers-event-now', 'numbers-account', 'sign_in', 'Firefox on Linux', NOW(), NOW() + INTERVAL '180 days'),
		('numbers-event-old', 'numbers-account', 'password_changed', 'Firefox on Linux', NOW(), NOW() + INTERVAL '180 days')`)
	after, _, body := env.projectNumbers(t, reader)
	deltas := map[string][2]int{
		"accounts":        {before.Accounts, after.Accounts - 1},
		"desktops linked": {before.DesktopsLinked, after.DesktopsLinked - 2},
		"desktops active": {before.DesktopsActive7d, after.DesktopsActive7d - 1},
		"sync licences":   {before.SyncLicences, after.SyncLicences - 1},
		"signed in":       {before.WebActive30d, after.WebActive30d - 1},
		"linux":           {namedCount(before.Platforms, "linux"), namedCount(after.Platforms, "linux") - 1},
		"windows":         {namedCount(before.Platforms, "windows"), namedCount(after.Platforms, "windows")},
		"other platform":  {namedCount(before.Platforms, "other"), namedCount(after.Platforms, "other") - 1},
		"version 0.7.0":   {namedCount(before.Versions, "0.7.0"), namedCount(after.Versions, "0.7.0") - 1},
		"version 0.6.0":   {namedCount(before.Versions, "0.6.0"), namedCount(after.Versions, "0.6.0")},
		"other version":   {namedCount(before.Versions, "other"), namedCount(after.Versions, "other") - 1},
	}
	for name, pair := range deltas {
		if pair[0] != pair[1] {
			t.Errorf("%s moved from %d to %d", name, pair[0], pair[1])
		}
	}
	for _, leak := range []string{"casey", "Casey", "numbers-person", "numbers-account", "numbers-device"} {
		if strings.Contains(body, leak) {
			t.Fatalf("the overview holds %q: %s", leak, body)
		}
	}
}

func TestOnlyAdminsWhoMayReadUsersSeeTheProjectNumbers(t *testing.T) {
	env := newSupportTestEnv(t)
	ops := env.seedAdmin(t, "numbers-ops", "numbers-ops@example.invalid", adminstore.RoleOps)
	if _, shown, body := env.projectNumbers(t, ops); shown {
		t.Fatalf("an ops admin got the project numbers: %s", body)
	}
	if anonymous := env.request(http.MethodGet, "/v1/admin/overview", nil, func(request *http.Request) { request.Header.Set("Origin", supportTestAdminOrigin) }); anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("an anonymous overview = %d", anonymous.Code)
	}
}

func TestTheOverviewStillAnswersWhenTheProjectNumbersFail(t *testing.T) {
	env := newSupportTestEnv(t)
	reader := env.seedAdmin(t, "numbers-outage", "numbers-outage@example.invalid", adminstore.RoleReadonly)
	if _, err := env.db.ExecContext(context.Background(), `ALTER TABLE sesame_daily_totals RENAME TO sesame_daily_totals_away`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.db.ExecContext(context.Background(), `ALTER TABLE sesame_daily_totals_away RENAME TO sesame_daily_totals`)
	})
	if _, shown, body := env.projectNumbers(t, reader); shown {
		t.Fatalf("the numbers came back while their table was missing: %s", body)
	}
}
