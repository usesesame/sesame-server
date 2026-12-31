package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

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
		('\x0c03'::bytea, 'numbers-account', 'numbers-device-odd', 'Casey tower', 'casey@example.invalid', '0.7.0-casey', NOW() + INTERVAL '30 days', NOW() - INTERVAL '8 days'),
		('\x0c04'::bytea, 'numbers-account', 'numbers-device-spaced', 'Casey desk', ' linux ', ' 0.7.0 ', NOW() + INTERVAL '30 days', date_trunc('day', NOW() - INTERVAL '7 days', 'UTC'))`)
	exec(`INSERT INTO sesame_desktop_connections (token_hash, account_id, device_id, device_name, platform, app_version, created_at, expires_at, last_seen_at) VALUES ('\x0c05'::bytea, 'numbers-account', 'numbers-device-future', 'Casey spare', 'macos', '0.7.0', NOW() + INTERVAL '1 hour', NOW() + INTERVAL '30 days', NOW())`)
	exec(`INSERT INTO sesame_accounts (id, email, password_hash) VALUES ('numbers-event-only', 'numbers-event-only@example.invalid', 'fictional-hash')`)
	t.Cleanup(func() {
		_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = 'numbers-event-only'`)
	})
	exec(`UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = 'numbers-account'`)
	exec(`INSERT INTO sesame_licences (id, account_id, product, status, source) VALUES ('numbers-licence-live', 'numbers-account', 'sync', 'active', 'manual')`)
	exec(`INSERT INTO sesame_account_events (id, account_id, event_type, label, created_at, expires_at) VALUES
		('numbers-event-now', 'numbers-event-only', 'sign_in', 'Firefox on Linux', NOW(), NOW() + INTERVAL '180 days'),
		('numbers-event-old', 'numbers-account', 'password_changed', 'Firefox on Linux', NOW(), NOW() + INTERVAL '180 days')`)
	after, _, body := env.projectNumbers(t, reader)
	deltas := map[string][2]int{
		"accounts":        {before.Accounts, after.Accounts - 2},
		"new accounts":    {before.NewAccounts30d, after.NewAccounts30d - 2},
		"desktops linked": {before.DesktopsLinked, after.DesktopsLinked - 3},
		"desktops active": {before.DesktopsActive7d, after.DesktopsActive7d - 2},
		"sync licences":   {before.SyncLicences, after.SyncLicences - 1},
		"signed in":       {before.WebActive30d, after.WebActive30d - 2},
		"linux":           {namedCount(before.Platforms, "linux"), namedCount(after.Platforms, "linux") - 2},
		"windows":         {namedCount(before.Platforms, "windows"), namedCount(after.Platforms, "windows")},
		"other platform":  {namedCount(before.Platforms, "other"), namedCount(after.Platforms, "other") - 1},
		"version 0.7.0":   {namedCount(before.Versions, "0.7.0"), namedCount(after.Versions, "0.7.0") - 2},
		"version 0.6.0":   {namedCount(before.Versions, "0.6.0"), namedCount(after.Versions, "0.6.0")},
		"other version":   {namedCount(before.Versions, "other"), namedCount(after.Versions, "other") - 1},
	}
	for name, pair := range deltas {
		if pair[0] != pair[1] {
			t.Errorf("%s moved from %d to %d", name, pair[0], pair[1])
		}
	}
	for _, groups := range [][]adminstore.NamedCount{after.Platforms, after.Versions} {
		sum := 0
		for _, group := range groups {
			sum += group.Count
		}
		if sum != after.DesktopsLinked {
			t.Errorf("a breakdown adds up to %d, but %d desktops are linked", sum, after.DesktopsLinked)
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
	if _, shown, body := env.projectNumbers(t, reader); shown || !strings.Contains(body, `"numbersUnavailable":true`) {
		t.Fatalf("the overview with its numbers table missing = %s", body)
	}
}

func TestTheHistoryWindowStartsOnAMonday(t *testing.T) {
	env := newSupportTestEnv(t)
	reader := env.seedAdmin(t, "numbers-window", "numbers-window@example.invalid", adminstore.RoleReadonly)
	var today time.Time
	if err := env.db.QueryRowContext(context.Background(), `SELECT (NOW() AT TIME ZONE 'UTC')::date`).Scan(&today); err != nil {
		t.Fatal(err)
	}
	var inserted []string
	for back := 196; back >= 168; back-- {
		day := today.AddDate(0, 0, -back).Format("2006-01-02")
		result, err := env.db.ExecContext(context.Background(), `INSERT INTO sesame_daily_totals (day, accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets) VALUES ($1::date, 0, 0, 0, 0, 0, 0, 0, 0, 0) ON CONFLICT (day) DO NOTHING`, day)
		if err != nil {
			t.Fatal(err)
		}
		if affected, _ := result.RowsAffected(); affected == 1 {
			inserted = append(inserted, day)
		}
	}
	t.Cleanup(func() {
		for _, day := range inserted {
			_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day = $1::date`, day)
		}
	})
	numbers, shown, body := env.projectNumbers(t, reader)
	if !shown || len(numbers.Days) == 0 {
		t.Fatalf("no history came back: %s", body)
	}
	earliest := today.AddDate(0, 0, -182)
	earliest = earliest.AddDate(0, 0, -((int(earliest.Weekday()) + 6) % 7))
	if numbers.Days[0].Day != earliest.Format("2006-01-02") {
		t.Fatalf("the history starts on %s, want the Monday %s", numbers.Days[0].Day, earliest.Format("2006-01-02"))
	}
}

func TestOverviewFieldsFollowCurrentRole(t *testing.T) {
	env := newSupportTestEnv(t)
	ctx := context.Background()
	const day = "(NOW() AT TIME ZONE 'UTC')::date"
	res, err := env.db.ExecContext(ctx, `INSERT INTO sesame_daily_totals (day, accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets) VALUES (`+day+`,0,0,0,0,0,0,0,0,0) ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := res.RowsAffected(); rows == 1 {
		t.Cleanup(func() { _, _ = env.db.ExecContext(ctx, "DELETE FROM sesame_daily_totals WHERE day = "+day) })
	}
	for _, tc := range []struct {
		role                     adminstore.Role
		users, support, sessions bool
	}{
		{adminstore.RoleSuper, true, true, true},
		{adminstore.RoleReadonly, true, true, true},
		{adminstore.RoleSupport, true, true, false},
		{adminstore.RoleBilling, true, false, false},
		{adminstore.RoleOps, false, false, false},
	} {
		t.Run(string(tc.role), func(t *testing.T) {
			id := "overview-" + string(tc.role)
			actor := env.seedAdmin(t, id, id+"@example.invalid", tc.role)
			resp := env.adminRequest(t, actor, http.MethodGet, "/v1/admin/overview?role=super", nil)
			var body struct {
				Overview map[string]int
				Numbers  *struct{ Days []map[string]json.RawMessage }
			}
			if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &body) != nil || body.Overview == nil {
				t.Fatalf("invalid overview: %s", resp.Body.String())
			}
			for key, want := range map[string]bool{
				"users": tc.users, "newUsersThisWeek": tc.users, "betaUsers": tc.users, "unverifiedUsers": tc.users, "suspendedUsers": tc.users,
				"activeAdminSessions": tc.sessions, "openTickets": tc.support, "urgentTickets": tc.support, "unassignedTickets": tc.support, "overdueTickets": tc.support,
			} {
				if _, ok := body.Overview[key]; ok != want {
					t.Errorf("%s present = %t, want %t", key, ok, want)
				}
			}
			if (body.Numbers != nil) != tc.users {
				t.Fatal("unexpected project visibility")
			}
			if tc.users {
				if len(body.Numbers.Days) == 0 {
					t.Fatal("missing history")
				}
				for _, row := range body.Numbers.Days {
					if value, ok := row["newTickets"]; ok != tc.support || string(value) == "null" {
						t.Fatalf("unexpected ticket history for %s", tc.role)
					}
				}
			}
		})
	}
}

func TestBillingOverviewSkipsSupportQueries(t *testing.T) {
	env := newSupportTestEnv(t)
	actor := env.seedAdmin(t, "overview-billing", "billing@example.invalid", adminstore.RoleBilling)
	ctx := context.Background()
	if _, err := env.db.ExecContext(ctx, `ALTER TABLE sesame_support_requests RENAME TO overview_unavailable; ALTER TABLE sesame_daily_totals RENAME COLUMN new_tickets TO hidden_tickets`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(ctx, `ALTER TABLE overview_unavailable RENAME TO sesame_support_requests; ALTER TABLE sesame_daily_totals RENAME COLUMN hidden_tickets TO new_tickets`); err != nil {
			t.Error(err)
		}
	})
	if _, shown, _ := env.projectNumbers(t, actor); !shown {
		t.Error("account activity depends on support data")
	}
}
