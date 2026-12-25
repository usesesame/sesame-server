package httpapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readMailHealth(path string, now time.Time) *OperationalMail {
	return Config{MailTestHealthFile: path, MailOrigin: "https://mail.example.test"}.readMailHealth(now)
}

func mailSample(t *testing.T, data string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "sample.json")
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

const exampleChecks = `"environment":"mail-test","sampleUnixSeconds":1800000000,"checks":{
 "mailboxDelivery":{"state":"warning","queued":234,"scheduled":234,"unpairedOrInvalid":0,"oldestOverdueSeconds":87,"address":"private-marker"},
 "accountOutbox":{"state":"ok","pending":0,"failed":0,"missingLeases":0,"oldestOverdueSeconds":0},
 "disk":{"state":"ok","usedPercent":29},"mail-engine":{"state":"ok"},
 "private-marker":{"state":"ok"}}, "attention":["private-marker"]`

func TestMailHealth(t *testing.T) {
	now := time.Unix(1800000000, 0)
	file := mailSample(t, "{"+exampleChecks+"}")
	for _, origin := range []string{"", "https://mail.example.org", "https://mail.example.test.fake"} {
		if newOperationalSnapshotProvider(Config{MailOrigin: origin, MailTestHealthFile: file}).Snapshot(context.Background()).Mail != nil {
			t.Fatal("cross-environment report")
		}
	}
	if newOperationalSnapshotProvider(Config{MailOrigin: "https://mail.example.test"}).Snapshot(context.Background()).Mail != nil {
		t.Fatal("unexpected opt in")
	}
	got := readMailHealth(file, now)
	body, err := json.Marshal(got)
	if err != nil || strings.Contains(string(body), "private-marker") || got.Queued == nil || *got.Queued != 100 || got.OverdueSeconds == nil || *got.OverdueSeconds != 87 || got.Status != OperationalDegraded || got.Checks["jmapGate"] != OperationalUnavailable || got.Checks["mail-engine"] != OperationalReady {
		t.Fatal("unsafe or misleading report")
	}
	stale := readMailHealth(file, now.Add(61*time.Second))
	if !stale.Stale || stale.SampledAt == nil || stale.Queued != nil || stale.Checks != nil || stale.Status != OperationalUnavailable {
		t.Fatal("stale data exposed as current")
	}
	for _, bad := range []string{"", "{", "{" + exampleChecks + "}{}", "{" + exampleChecks + ",\"environment\":\"mail-test\"}", strings.Repeat(" ", 17000) + "{" + exampleChecks + "}", strings.Replace("{"+exampleChecks+"}", "mail-test", "production", 1), strings.Replace("{"+exampleChecks+"}", "1800000000", "1800000001", 1)} {
		result := readMailHealth(mailSample(t, bad), now)
		if result.Status != OperationalUnavailable || result.SampledAt != nil || result.Queued != nil {
			t.Fatal("invalid report accepted")
		}
	}
}

func TestMailHealthMissingCounts(t *testing.T) {
	for _, change := range []string{`"queued":-1`, `"other":1`, `"queued":null`, `"queued":0`} {
		sample := strings.Replace("{"+exampleChecks+"}", `"queued":234`, change, 1)
		got := readMailHealth(mailSample(t, sample), time.Unix(1800000000, 0))
		if got.Queued != nil || got.Checks["mailboxDelivery"] == OperationalReady {
			t.Fatal("unreliable queue count")
		}
	}
}

func TestMailHealthThresholds(t *testing.T) {
	checks := map[string]any{}
	for _, name := range []string{"accounts", "accounts-db", "discovery", "mail-engine", "postgres", "edge", "mail", "portal", "jmapGate", "inviteOnly", "mail-log-retention"} {
		checks[name] = map[string]any{"state": "ok"}
	}
	for _, name := range []string{"apiCertificate", "portalCertificate", "mailCertificate", "jmapGateCertificate", "engineTrustCertificate"} {
		checks[name] = map[string]any{"state": "ok", "daysLeft": 50}
	}
	checks["disk"] = map[string]any{"state": "ok", "usedPercent": 84}
	queue := map[string]any{"state": "ok", "queued": 0, "scheduled": 0, "unpairedOrInvalid": 0, "oldestOverdueSeconds": 0}
	checks["mailboxDelivery"] = queue
	read := func() *OperationalMail {
		data, err := json.Marshal(map[string]any{"environment": "mail-test", "sampleUnixSeconds": 1800000000, "checks": checks})
		if err != nil {
			t.Fatal(err)
		}
		return readMailHealth(mailSample(t, string(data)), time.Unix(1800000060, 0))
	}
	if got := read(); got.Status != OperationalReady || got.Queued == nil || *got.Queued != 0 || got.CertificateDays == nil || *got.CertificateDays != 50 {
		t.Fatal("healthy sample at age limit")
	}
	checks["accountOutbox"] = map[string]any{"state": "ok", "pending": 1, "failed": 0, "missingLeases": 0, "oldestOverdueSeconds": 120}
	if got := read(); got.Status != OperationalReady || got.AccountOutbox == nil || got.AccountOutbox.Status != OperationalDegraded {
		t.Fatal("account warning must not degrade mailbox delivery")
	}
	queue["queued"], queue["scheduled"], queue["oldestOverdueSeconds"] = 1, 1, 60
	checks["disk"] = map[string]any{"state": "ok", "usedPercent": 85}
	checks["mailCertificate"] = map[string]any{"state": "ok", "daysLeft": 13}
	got := read()
	for _, key := range []string{"mailboxDelivery", "disk", "certificates"} {
		if got.Checks[key] != OperationalDegraded {
			t.Errorf("%s missed threshold", key)
		}
	}
	delete(checks, "engineTrustCertificate")
	if got := read(); got.CertificateDays != nil || got.Checks["certificates"] != OperationalUnavailable {
		t.Fatal("partial certificate coverage")
	}
}

func TestMailHealthAccountNotifications(t *testing.T) {
	now := time.Unix(1800000000, 0)
	read := func(value string, age int) *OperationalMail {
		raw := strings.Replace("{"+exampleChecks+"}", `"state":"ok","pending":0,"failed":0,"missingLeases":0,"oldestOverdueSeconds":0`, value, 1)
		return readMailHealth(mailSample(t, raw), now.Add(time.Duration(age)*time.Second))
	}
	for _, raw := range []string{
		`"state":"ok"`,
		`"state":"ok","pending":0,"failed":-1,"missingLeases":0,"oldestOverdueSeconds":0`,
		`"state":"ok","pending":0,"failed":0,"missingLeases":1,"oldestOverdueSeconds":0`,
		`"state":"ok","pending":0,"failed":0,"missingLeases":0,"oldestOverdueSeconds":65`,
	} {
		if got := read(raw, 0); got.AccountOutbox != nil {
			t.Fatal("invalid notification counts")
		}
	}
	for _, raw := range []string{
		`"state":"ok","pending":201,"failed":0,"missingLeases":0,"oldestOverdueSeconds":60`,
		`"state":"ok","pending":201,"failed":0,"missingLeases":1,"oldestOverdueSeconds":0`,
		`"state":"warning","pending":201,"failed":0,"missingLeases":0,"oldestOverdueSeconds":0`,
		`"state":"ok","pending":201,"failed":300,"missingLeases":0,"oldestOverdueSeconds":0`,
	} {
		got := read(raw, 0)
		if got.AccountOutbox == nil || got.AccountOutbox.Status != OperationalDegraded || got.AccountOutbox.Pending != 100 || got.AccountOutbox.Failed > 100 {
			t.Fatal("notification delay missed")
		}
		if read(raw, 61).AccountOutbox != nil {
			t.Fatal("stale counts")
		}
	}
}

func TestMailHealthRemainingLifetime(t *testing.T) {
	file := mailSample(t, "{"+exampleChecks+"}")
	for _, age := range []int64{0, 32500, 60000, 60999, 61000, 72000} {
		got := readMailHealth(file, time.UnixMilli(1800000000000+age))
		body, err := json.Marshal(got)
		var wire struct {
			FreshForMS *int64 `json:"freshForMs"`
		}
		if err != nil || json.Unmarshal(body, &wire) != nil {
			t.Fatal("marshal")
		}
		if age >= 61000 {
			if !got.Stale || wire.FreshForMS != nil || got.Queued != nil {
				t.Fatalf("expired at %d", age)
			}
		} else if got.Stale || wire.FreshForMS == nil || *wire.FreshForMS != 61000-age {
			t.Fatalf("wrong lifetime at %d", age)
		}
	}
}

func TestMailHealthAccountStorage(t *testing.T) {
	now := time.Unix(1800000000, 0)
	read := func(value string, age time.Duration) string {
		t.Helper()
		file := mailSample(t, `{"accountStorage":`+value+","+exampleChecks+"}")
		got := readMailHealth(file, now.Add(age))
		body, err := json.Marshal(got)
		if err != nil || strings.Contains(string(body), "private-marker") {
			t.Fatal("unsafe storage summary")
		}
		if age == 0 && (got.UsedPercent == nil || *got.UsedPercent != 29 || got.Queued == nil) {
			t.Fatal("storage suppressed disk or queue readings")
		}
		return string(body)
	}
	const measured = `{"usedBytes":2973,"quotaBytes":2147483648,"account":"private-marker"}`
	if body := read(measured, 0); !strings.Contains(body, `"usedBytes":2973`) || !strings.Contains(body, `"quotaBytes":2147483648`) {
		t.Error("missing totals")
	}
	if body := read(`{"usedBytes":0}`, 0); !strings.Contains(body, `"usedBytes":0`) || strings.Contains(body, "quotaBytes") {
		t.Error("confused a measured zero with a missing quota")
	}
	if strings.Contains(read(measured, 61*time.Second), "accountStorage") {
		t.Error("exposed stale storage")
	}
	for _, raw := range []string{`null`, `{}`, `"unknown"`, `{"quotaBytes":123}`, `{"usedBytes":1.5}`, `{"usedBytes":-1}`, `{"usedBytes":9007199254740992}`, `{"usedBytes":"0"}`, `{"usedBytes":1,"quotaBytes":0}`, `{"usedBytes":1,"quotaBytes":9007199254740992}`} {
		if strings.Contains(read(raw, 0), "accountStorage") {
			t.Errorf("accepted invalid reading %s", raw)
		}
	}
}
