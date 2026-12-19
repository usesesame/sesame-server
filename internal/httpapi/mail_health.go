package httpapi

import (
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"time"
)

type OperationalMail struct {
	AccountOutbox   *OperationalEmailOutbox      `json:"accountOutbox,omitempty"`
	Environment     string                       `json:"environment"`
	Status          OperationalStatus            `json:"status"`
	SampledAt       *time.Time                   `json:"sampledAt,omitempty"`
	FreshForMS      int64                        `json:"freshForMs,omitempty"`
	Stale           bool                         `json:"stale"`
	Checks          map[string]OperationalStatus `json:"checks,omitempty"`
	Queued          *int                         `json:"queued,omitempty"`
	OverdueSeconds  *int                         `json:"overdueSeconds,omitempty"`
	UsedPercent     *int                         `json:"usedPercent,omitempty"`
	CertificateDays *int                         `json:"certificateDays,omitempty"`
}

type mailCheck struct {
	Pending   *int   `json:"pending"`
	Failed    *int   `json:"failed"`
	Missing   *int   `json:"missingLeases"`
	State     string `json:"state"`
	Queued    *int   `json:"queued"`
	Scheduled *int   `json:"scheduled"`
	Invalid   *int   `json:"unpairedOrInvalid"`
	Overdue   *int   `json:"oldestOverdueSeconds"`
	Used      *int   `json:"usedPercent"`
	Days      *int   `json:"daysLeft"`
}

func (c mailCheck) status() OperationalStatus {
	switch c.State {
	case "ok":
		return OperationalReady
	case "warning", "failed", "starting", "expired":
		return OperationalDegraded
	default:
		return OperationalUnavailable
	}
}

func (c mailCheck) notifications() *OperationalEmailOutbox {
	status := c.status()
	if status == OperationalUnavailable || c.Pending == nil || c.Failed == nil || c.Missing == nil || c.Overdue == nil ||
		*c.Pending < 0 || *c.Failed < 0 || *c.Missing < 0 || *c.Overdue < 0 ||
		*c.Missing > *c.Pending || (*c.Pending == 0 && *c.Overdue != 0) {
		return nil
	}
	if *c.Failed > 0 || *c.Missing > 0 || *c.Overdue >= 60 {
		status = OperationalDegraded
	}
	summary := boundedOutboxSummary(OperationalEmailOutbox{Status: status, Pending: *c.Pending, Failed: *c.Failed})
	return &summary
}

func (m *OperationalMail) delivery(c mailCheck) OperationalStatus {
	if c.Queued == nil || c.Scheduled == nil || c.Invalid == nil || c.Overdue == nil ||
		*c.Queued < 0 || *c.Scheduled < 0 || *c.Invalid < 0 || *c.Overdue < 0 || c.status() == OperationalUnavailable {
		return OperationalUnavailable
	}
	if *c.Invalid > 0 || *c.Queued > *c.Scheduled || (*c.Queued == 0 && (*c.Scheduled != 0 || *c.Overdue != 0)) {
		return OperationalDegraded
	}
	queued := min(*c.Queued, 100)
	m.Queued = &queued
	m.OverdueSeconds = c.Overdue
	if *c.Overdue >= 60 {
		return OperationalDegraded
	}
	return c.status()
}

func (m *OperationalMail) certificates(checks map[string]mailCheck) OperationalStatus {
	status := OperationalReady
	var earliest *int
	for _, name := range []string{"apiCertificate", "portalCertificate", "mailCertificate", "jmapGateCertificate", "engineTrustCertificate"} {
		check := checks[name]
		if check.Days == nil || check.status() == OperationalUnavailable {
			if check.State == "failed" {
				return OperationalDegraded
			}
			return OperationalUnavailable
		}
		if *check.Days < 14 || check.status() != OperationalReady {
			status = OperationalDegraded
		}
		if earliest == nil || *check.Days < *earliest {
			earliest = check.Days
		}
	}
	m.CertificateDays = earliest
	return status
}

func readMailHealth(path string, now time.Time) *OperationalMail {
	result := &OperationalMail{Environment: "mail-test", Status: OperationalUnavailable}
	const limit = 16384
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return result
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return result
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return result
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	var report struct {
		Environment string               `json:"environment"`
		Sample      int64                `json:"sampleUnixSeconds"`
		Checks      map[string]mailCheck `json:"checks"`
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &report) != nil || report.Environment != "mail-test" || report.Sample <= 0 || report.Sample > now.Unix() || len(report.Checks) == 0 {
		return result
	}
	sampled := time.Unix(report.Sample, 0).UTC()
	result.SampledAt = &sampled
	remaining := sampled.Add(61 * time.Second).Sub(now)
	if remaining <= 0 {
		result.Stale = true
		return result
	}
	result.FreshForMS = (remaining + time.Millisecond - 1).Milliseconds()
	result.AccountOutbox = report.Checks["accountOutbox"].notifications()
	result.Checks = make(map[string]OperationalStatus)
	for _, name := range []string{"accounts", "accounts-db", "discovery", "mail-engine", "postgres", "edge", "mail", "portal", "jmapGate", "inviteOnly", "mail-log-retention"} {
		result.Checks[name] = report.Checks[name].status()
	}
	result.Checks["mailboxDelivery"] = result.delivery(report.Checks["mailboxDelivery"])
	result.Checks["disk"] = OperationalUnavailable
	if disk := report.Checks["disk"]; disk.Used != nil && *disk.Used >= 0 && *disk.Used <= 100 && disk.status() != OperationalUnavailable {
		result.UsedPercent = disk.Used
		result.Checks["disk"] = disk.status()
		if *disk.Used >= 85 {
			result.Checks["disk"] = OperationalDegraded
		}
	}
	result.Checks["certificates"] = result.certificates(report.Checks)
	result.Status = OperationalReady
	for _, status := range result.Checks {
		if status != OperationalReady {
			result.Status = OperationalDegraded
			break
		}
	}
	return result
}
