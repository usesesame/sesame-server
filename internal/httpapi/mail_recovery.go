package httpapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"time"
)

type MailRestore struct {
	AgeSeconds      int64 `json:"ageSeconds"`
	DurationSeconds int64 `json:"durationSeconds"`
}

func (m *OperationalMail) backupStatus(raw jsontext.Value, now time.Time) OperationalStatus {
	var backup struct {
		State string `json:"state"`
		Age   *int64 `json:"ageSeconds"`
	}
	if json.Unmarshal(raw, &backup, json.RejectUnknownMembers(true)) != nil || backup.Age == nil ||
		*backup.Age < 0 || *backup.Age >= m.SampledAt.Unix() || (backup.State != "ok" && backup.State != "failed") {
		return OperationalUnavailable
	}
	age := *backup.Age + now.Unix() - m.SampledAt.Unix()
	m.BackupAgeSeconds = &age
	const maxAge = 26 * 60 * 60
	if backup.State == "failed" || age > maxAge {
		return OperationalDegraded
	}
	m.FreshForMS = min(m.FreshForMS, (maxAge+1-age)*1000-now.UnixMilli()%1000)
	return OperationalReady
}

func (m *OperationalMail) restoreStatus(raw jsontext.Value, now time.Time) OperationalStatus {
	var result struct {
		Captured  int64 `json:"capturedAt"`
		Started   int64 `json:"startedAt"`
		Completed int64 `json:"completedAt"`
	}
	if json.Unmarshal(raw, &result, json.RejectUnknownMembers(true)) != nil || result.Captured <= 0 ||
		result.Captured > result.Started || result.Started > result.Completed || result.Completed > m.SampledAt.UnixMilli() {
		return OperationalUnavailable
	}
	remaining := (90 * 24 * time.Hour).Milliseconds() - (now.UnixMilli() - result.Captured)
	if remaining <= 0 {
		return OperationalUnavailable
	}
	m.FreshForMS = min(m.FreshForMS, remaining)
	m.Restore = &MailRestore{
		AgeSeconds:      (now.UnixMilli() - result.Completed) / 1000,
		DurationSeconds: (result.Completed - result.Started) / 1000,
	}
	return OperationalReady
}
