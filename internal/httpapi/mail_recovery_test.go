package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMailHealthRecovery(t *testing.T) {
	const backup = `{"state":"ok","ageSeconds":1200}`
	const restore = `{"capturedAt":1799998500000,"startedAt":1799999900000,"completedAt":1799999939000}`
	read := func(backup, restore string, delay int64) *OperationalMail {
		return readMailHealth(mailSample(t, "{"+exampleChecks+`,"backup":`+backup+`,"restore":`+restore+"}"), time.Unix(1800000000+delay, 0))
	}
	got := read(backup, restore, 1)
	body, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(body), `"backupAgeSeconds":1201`) || !strings.Contains(string(body), `"restore":{"ageSeconds":62,"durationSeconds":39}`) || got.Checks["backup"] != OperationalReady || got.Checks["restore"] != OperationalReady || strings.Contains(string(body), "capturedAt") {
		t.Fatal("missing or unsafe recovery status")
	}
	for _, raw := range []string{"null", "{}", `{"state":"ok"}`, strings.Replace(restore, "1799999939000", "1800000000001", 1), strings.Replace(restore, "1799999900000", "1799999940000", 1), strings.Replace(restore, "1799998500000", "1792224000000", 1), strings.Replace(restore, "1799998500000", "-1", 1), strings.Replace(restore, "{", `{"other":true,`, 1)} {
		got := read(backup, raw, 0)
		if got.Checks["backup"] != OperationalReady || got.Checks["restore"] != OperationalUnavailable {
			t.Fatal("unconfirmed restore")
		}
	}
	for _, raw := range []string{"null", "{}", `{"state":"ok","ageSeconds":-1}`, `{"state":"ok","ageSeconds":true}`, `{"state":"ok","ageSeconds":93600}`, `{"state":"failed","ageSeconds":1}`} {
		got := read(raw, restore, 1)
		if got.Checks["backup"] == OperationalReady || got.Checks["restore"] != OperationalReady {
			t.Fatal("backup and restore results confused")
		}
	}
	if got := read(backup, strings.Replace(restore, "1799998500000", "1792224000500", 1), 0); got.FreshForMS != 500 {
		t.Fatal("restore outlives retention")
	}
	if body, _ := json.Marshal(read(backup, restore, 61)); strings.Contains(string(body), "restore") || strings.Contains(string(body), "backup") {
		t.Fatal("stale recovery status")
	}
}
