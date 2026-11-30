package accounts

import (
	"context"
	"regexp"
	"testing"
	"time"
)

var reportCodeShape = regexp.MustCompile(`^SD-[0-9A-HJKMNP-TV-Z]{5}-[0-9A-HJKMNP-TV-Z]{5}$`)

func TestDiagnosticsReportCodesUseTheCrockfordAlphabet(t *testing.T) {
	seen := map[string]bool{}
	for range 2000 {
		code, err := newDiagnosticsReportCode()
		if err != nil {
			t.Fatalf("new report code: %v", err)
		}
		if !reportCodeShape.MatchString(code) {
			t.Fatalf("report code %q does not match SD-XXXXX-XXXXX in Crockford base32", code)
		}
		if seen[code] {
			t.Fatalf("report code %q repeated within 2000 draws", code)
		}
		seen[code] = true
	}
}

func fictionalDiagnosticsReport() DiagnosticsReport {
	crash := uint64(42)
	return DiagnosticsReport{
		TiedBy: DiagnosticsTiedByNone, AppVersion: "0.6.1", Platform: "linux", SyncState: "set_up",
		Events: []DiagnosticsEvent{{Timestamp: 1795300000, Session: "k3J9fictional", Operation: "sync", Code: "sync_busy", Level: "warn", CrashSite: &crash}},
	}
}

func TestPurgeExpiredDiagnosticsReportsDeletesOnlyReportsPastTheirExpiry(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_diagnostics_reports`); err != nil {
		t.Fatal(err)
	}
	receipt, err := store.CreateDiagnosticsReport(ctx, fictionalDiagnosticsReport())
	if err != nil {
		t.Fatalf("create report: %v", err)
	}
	if got := receipt.ExpiresAt.Sub(time.Now().UTC()); got < AnonymousDiagnosticsRetention-time.Minute || got > AnonymousDiagnosticsRetention+time.Minute {
		t.Fatalf("anonymous report expires in %s, want %s", got, AnonymousDiagnosticsRetention)
	}
	count := func() int {
		return countRows(t, db, `SELECT COUNT(*) FROM sesame_diagnostics_reports WHERE report_code = $1`, receipt.Code)
	}

	if removed, err := store.PurgeExpiredDiagnosticsReports(ctx, time.Now().UTC().Add(6*24*time.Hour)); err != nil || removed != 0 {
		t.Fatalf("purge 6 days later removed %d: %v", removed, err)
	}
	if count() != 1 {
		t.Fatal("an anonymous report younger than 7 days was deleted")
	}
	if removed, err := store.PurgeExpiredDiagnosticsReports(ctx, time.Now().UTC().Add(8*24*time.Hour)); err != nil || removed != 1 {
		t.Fatalf("purge 8 days later removed %d: %v", removed, err)
	}
	if count() != 0 {
		t.Fatal("a report past its expiry survived the purge")
	}
}

func TestPurgeExpiredRunsTheDiagnosticsSweep(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	receipt, err := store.CreateDiagnosticsReport(ctx, fictionalDiagnosticsReport())
	if err != nil {
		t.Fatalf("create report: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_diagnostics_reports SET expires_at = NOW() - INTERVAL '1 second' WHERE report_code = $1`, receipt.Code); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatalf("purge expired: %v", err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_diagnostics_reports WHERE report_code = $1`, receipt.Code); got != 0 {
		t.Fatal("the hourly maintenance kept an expired report")
	}
}

func TestDiagnosticsReportTableRefusesInconsistentTies(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	for name, statement := range map[string]string{
		"none with an account":      `INSERT INTO sesame_diagnostics_reports (id, report_code, account_id, tied_by, app_version, platform, events, expires_at) VALUES ('diag-check-1', 'SD-AAAAA-AAAA1', 'missing-account', 'none', '0.6.1', 'linux', '[]', NOW())`,
		"desktop without a device":  `INSERT INTO sesame_diagnostics_reports (id, report_code, tied_by, app_version, platform, events, expires_at) VALUES ('diag-check-2', 'SD-AAAAA-AAAA2', 'desktop', '0.6.1', 'linux', '[]', NOW())`,
		"unknown platform":          `INSERT INTO sesame_diagnostics_reports (id, report_code, tied_by, app_version, platform, events, expires_at) VALUES ('diag-check-3', 'SD-AAAAA-AAAA3', 'none', '0.6.1', 'android', '[]', NOW())`,
		"code outside the alphabet": `INSERT INTO sesame_diagnostics_reports (id, report_code, tied_by, app_version, platform, events, expires_at) VALUES ('diag-check-4', 'SD-AAAAA-AAAAU', 'none', '0.6.1', 'linux', '[]', NOW())`,
		"events not an array":       `INSERT INTO sesame_diagnostics_reports (id, report_code, tied_by, app_version, platform, events, expires_at) VALUES ('diag-check-5', 'SD-AAAAA-AAAA5', 'none', '0.6.1', 'linux', '{}', NOW())`,
	} {
		if _, err := db.ExecContext(ctx, statement); err == nil {
			t.Fatalf("the table accepted a row with %s", name)
		}
	}
}
