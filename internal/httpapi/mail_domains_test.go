package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
)

func testMailDirectory(t *testing.T, primary string, extra ...string) *maildir.Service {
	t.Helper()
	dir, err := maildir.New(&sql.DB{}, maildir.Config{
		PrimaryDomain: primary, AllowedDomains: extra, Names: &names.Claims{}, SubjectPepper: make([]byte, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func testDomainReport() map[string]any {
	records := map[string]string{"DMARC": "match"}
	for _, host := range []string{"web", "account", "api", "mx1"} {
		for _, kind := range []string{"A", "AAAA", "CNAME", "MX", "SPF"} {
			records[host+"."+kind] = "match"
		}
	}
	return map[string]any{"domain": "mail.example.test", "relay": "disabled", "records": records, "raw": "private-marker"}
}

func TestMailHealthDomains(t *testing.T) {
	report := testDomainReport()
	config := Config{MailOrigin: "https://mail.example.test", MailDir: testMailDirectory(t, "mail.example.test")}
	read := func(age int64) *OperationalMail {
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		sample := strings.Replace(`{"domainCheck":`+string(raw)+`,`+exampleChecks+"}", "1800000000", strconv.FormatInt(time.Now().Unix()-age, 10), 1)
		config.MailTestHealthFile = mailSample(t, sample)
		got := newOperationalSnapshotProvider(config).Snapshot(context.Background()).Mail
		body, err := json.Marshal(got)
		if err != nil || strings.Contains(string(body), "private-marker") {
			t.Fatal("unfiltered domain data")
		}
		return got
	}
	if got := read(0); got.Domains == nil || got.Domains.Allowed != "match" || got.Checks["domains"] != OperationalReady || got.Domains.Relay != "disabled" {
		t.Fatal("expected trial plan")
	}
	records := report["records"].(map[string]string)
	records["web.MX"] = "missing"
	records["api.SPF"] = "mismatch"
	records["mx1.A"] = "unknown"
	if got := read(0); got.Checks["domains"] != OperationalDegraded || got.Domains.Relay != "disabled" || got.Domains.Records["web.MX"] != "missing" || got.Domains.Records["api.SPF"] != "mismatch" || got.Domains.Records["mx1.A"] != "unknown" {
		t.Fatal("missing or inconsistent DNS")
	}
	if read(61).Domains != nil || read(-30).Domains != nil {
		t.Fatal("expired or future domains")
	}
	report = testDomainReport()
	report["relay"] = "unexpected"
	if read(0).Checks["domains"] != OperationalDegraded {
		t.Fatal("unexpected external relay")
	}
	report = testDomainReport()
	for _, dir := range []*maildir.Service{testMailDirectory(t, "private-marker.example.test"), testMailDirectory(t, "mail.example.test", "private-marker.example.test")} {
		config.MailDir = dir
		if got := read(0); got.Domains.Allowed != "mismatch" || got.Checks["domains"] != OperationalDegraded {
			t.Fatal("unexpected allowed domain")
		}
	}
	config.MailDir = nil
	if got := read(0); got.Domains.Allowed != "unknown" || got.Checks["domains"] != OperationalUnavailable {
		t.Fatal("missing configuration")
	}
	config.MailDir = testMailDirectory(t, "mail.example.test")
	for _, field := range []map[string]any{
		{"domain": "private-marker.example.test"}, {"records": map[string]string{"web.MX": "match"}}, {"records": true}, {"relay": "private-marker"},
	} {
		report = testDomainReport()
		for k, v := range field {
			report[k] = v
		}
		if got := read(0); got.Checks["domains"] != OperationalUnavailable || got.Queued == nil {
			t.Fatal("invalid domain data changed other checks or passed")
		}
	}
}
