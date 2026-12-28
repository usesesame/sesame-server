package mailhealth

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var sampleTime = time.Unix(1_798_400_000, 0).UTC()

const wholeReading = `"queued":3,"overdueSeconds":12,"mailboxBytes":4096,"diskUsedBytes":60,"diskTotalBytes":200,"backupAgeSeconds":600,"offsiteBackupAgeSeconds":900,"certificateDaysLeft":40`

func body(at time.Time, fields string) []byte {
	return []byte(fmt.Sprintf(`{"sampledAt":%d,%s}`, at.Unix(), fields))
}

func TestParseAcceptsOnlyPlausibleNumbers(t *testing.T) {
	reading, err := Parse(body(sampleTime, wholeReading), sampleTime)
	if err != nil || !reading.SampledAt.Equal(sampleTime) || *reading.Queued != 3 || *reading.CertificateDaysLeft != 40 {
		t.Fatalf("a whole reading gave %+v, %v", reading, err)
	}
	const largest = `"queued":9007199254740991,"overdueSeconds":315360000,"mailboxBytes":9007199254740991,"diskUsedBytes":9007199254740991,"diskTotalBytes":9007199254740991,"backupAgeSeconds":315360000,"offsiteBackupAgeSeconds":315360000,"certificateDaysLeft":3650`
	if reading, err := Parse(body(sampleTime, largest), sampleTime); err != nil || *reading.DiskUsedBytes != largestCount || *reading.BackupAgeSeconds != largestAgeSeconds {
		t.Fatalf("the largest numbers gave %+v, %v", reading, err)
	}
	for _, fields := range []string{`"queued":0`, `"overdueSeconds":0`, `"overdueSeconds":5`} {
		if _, err := Parse(body(sampleTime, fields), sampleTime); err != nil {
			t.Fatalf("%s on its own gave %v", fields, err)
		}
	}
	if _, err := Parse(body(time.Unix(largestCount, 0), `"queued":1`), sampleTime); !errors.Is(err, ErrStale) {
		t.Fatalf("the largest time gave %v", err)
	}
	padded := string(body(sampleTime, wholeReading))
	if _, err := Parse([]byte(padded+strings.Repeat(" ", 4096-len(padded))), sampleTime); err != nil {
		t.Fatalf("a body of exactly the size limit gave %v", err)
	}
	for name, input := range map[string]string{
		"text in a number":           `{"sampledAt":1798400000,"queued":"mira@harbour.example"}`,
		"an unknown field":           `{"sampledAt":1798400000,"queued":1,"address":"mira@harbour.example"}`,
		"another letter case":        `{"sampledAt":1798400000,"Queued":1}`,
		"a repeated field":           `{"sampledAt":1798400000,"queued":1,"queued":0}`,
		"a repeated time":            `{"sampledAt":1,"sampledAt":1798400000,"queued":1}`,
		"a negative number":          `{"sampledAt":1798400000,"queued":-1}`,
		"a fraction":                 `{"sampledAt":1798400000,"queued":1.5}`,
		"a number past the limit":    `{"sampledAt":1798400000,"mailboxBytes":9007199254740992}`,
		"a queue past the limit":     `{"sampledAt":1798400000,"queued":9007199254740992}`,
		"a delay past the limit":     `{"sampledAt":1798400000,"overdueSeconds":315360001}`,
		"a disk past the limit":      `{"sampledAt":1798400000,"diskUsedBytes":1,"diskTotalBytes":9007199254740992}`,
		"a backup past the limit":    `{"sampledAt":1798400000,"backupAgeSeconds":315360001}`,
		"a copy past the limit":      `{"sampledAt":1798400000,"offsiteBackupAgeSeconds":315360001}`,
		"a certificate past it":      `{"sampledAt":1798400000,"certificateDaysLeft":3651}`,
		"a delay without a queue":    `{"sampledAt":1798400000,"queued":0,"overdueSeconds":5}`,
		"more used than there is":    `{"sampledAt":1798400000,"diskUsedBytes":201,"diskTotalBytes":200}`,
		"a disk without a size":      `{"sampledAt":1798400000,"diskUsedBytes":60}`,
		"a size without its use":     `{"sampledAt":1798400000,"diskTotalBytes":200}`,
		"a disk of nothing":          `{"sampledAt":1798400000,"diskUsedBytes":0,"diskTotalBytes":0}`,
		"no measurement":             `{"sampledAt":1798400000}`,
		"only empty measurements":    `{"sampledAt":1798400000,"queued":null}`,
		"one empty measurement":      `{"sampledAt":1798400000,"queued":1,"mailboxBytes":null}`,
		"a time past the limit":      `{"sampledAt":9007199254740992,"queued":1}`,
		"no time":                    `{"queued":1}`,
		"a second document":          `{"sampledAt":1798400000,"queued":1}{}`,
		"a list":                     `[]`,
		"nothing":                    ``,
		"a body past the size limit": `{"sampledAt":1798400000,"queued":1` + strings.Repeat(" ", 4097-len(`{"sampledAt":1798400000,"queued":1}`)) + `}`,
	} {
		if reading, err := Parse([]byte(input), sampleTime); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s was accepted as %+v, %v", name, reading, err)
		}
	}
}

func TestParseRefusesAnotherTime(t *testing.T) {
	for offset, accepted := range map[time.Duration]bool{
		-61 * time.Second: false, -60 * time.Second: true, 0: true, 5 * time.Second: true, 6 * time.Second: false, 24 * time.Hour: false,
	} {
		_, err := Parse(body(sampleTime.Add(offset), wholeReading), sampleTime)
		if accepted != (err == nil) || (err != nil && !errors.Is(err, ErrStale)) {
			t.Errorf("a reading from %v away gave %v", offset, err)
		}
	}
}

func TestCurrentNamesEveryProblem(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*Measurements)
		want   []Problem
	}{
		"healthy":                      {func(*Measurements) {}, []Problem{}},
		"no offsite copy yet":          {func(m *Measurements) { m.OffsiteBackupAgeSeconds = nil }, []Problem{}},
		"just under half an hour late": {func(m *Measurements) { *m.OverdueSeconds = 1799 }, []Problem{}},
		"half an hour late":            {func(m *Measurements) { *m.OverdueSeconds = 1800 }, []Problem{"overdue"}},
		"full disk":                    {func(m *Measurements) { *m.DiskUsedBytes = 170 }, []Problem{"disk"}},
		"just under the disk limit":    {func(m *Measurements) { *m.DiskUsedBytes, *m.DiskTotalBytes = 14_602_888_806, 17_179_869_184 }, []Problem{}},
		"just past the disk limit":     {func(m *Measurements) { *m.DiskUsedBytes, *m.DiskTotalBytes = 14_602_888_807, 17_179_869_184 }, []Problem{"disk"}},
		"the largest disk":             {func(m *Measurements) { *m.DiskUsedBytes, *m.DiskTotalBytes = largestCount, largestCount }, []Problem{"disk"}},
		"old offsite copy":             {func(m *Measurements) { *m.OffsiteBackupAgeSeconds = 90 * 24 * 3600 }, []Problem{}},
		"backup of exactly 26 hours":   {func(m *Measurements) { *m.BackupAgeSeconds = 26 * 3600 }, []Problem{}},
		"certificate for two weeks":    {func(m *Measurements) { *m.CertificateDaysLeft = 14 }, []Problem{}},
		"old backup":                   {func(m *Measurements) { *m.BackupAgeSeconds = 26*3600 + 1 }, []Problem{"backup"}},
		"certificate ends soon":        {func(m *Measurements) { *m.CertificateDaysLeft = 13 }, []Problem{"certificate"}},
		"certificate has ended":        {func(m *Measurements) { *m.CertificateDaysLeft = 0 }, []Problem{"certificate"}},
		"everything at once": {func(m *Measurements) {
			*m.OverdueSeconds, *m.DiskUsedBytes, *m.BackupAgeSeconds, *m.CertificateDaysLeft, m.MailboxBytes = 1800, 170, 26*3600+1, 13, nil
		}, []Problem{"overdue", "disk", "backup", "certificate", "incomplete"}},
		"queue not measured":       {func(m *Measurements) { m.Queued = nil }, []Problem{"incomplete"}},
		"delay not measured":       {func(m *Measurements) { m.OverdueSeconds = nil }, []Problem{"incomplete"}},
		"mailboxes not measured":   {func(m *Measurements) { m.MailboxBytes = nil }, []Problem{"incomplete"}},
		"disk not measured":        {func(m *Measurements) { m.DiskUsedBytes, m.DiskTotalBytes = nil, nil }, []Problem{"incomplete"}},
		"backup not measured":      {func(m *Measurements) { m.BackupAgeSeconds = nil }, []Problem{"incomplete"}},
		"certificate not measured": {func(m *Measurements) { m.CertificateDaysLeft = nil }, []Problem{"incomplete"}},
	} {
		reading, err := Parse(body(sampleTime, wholeReading), sampleTime)
		if err != nil {
			t.Fatal(err)
		}
		test.change(&reading.Measurements)
		if got := currentAt(reading, sampleTime).Problems; !slices.Equal(got, test.want) {
			t.Errorf("%s gave %v instead of %v", name, got, test.want)
		}
	}
}

func TestSilentCollectorKeepsOnlyItsTime(t *testing.T) {
	reading, err := Parse(body(sampleTime, wholeReading), sampleTime)
	if err != nil {
		t.Fatal(err)
	}
	if fresh := currentAt(reading, sampleTime.Add(89*time.Second)); fresh.FreshForMS != 1000 || fresh.Queued == nil {
		t.Fatalf("the reading ended early: %+v", fresh)
	}
	if last := currentAt(reading, sampleTime.Add(FreshFor-500*time.Microsecond)); last.FreshForMS != 1 || last.Queued == nil {
		t.Fatalf("the reading's last moment reads %+v", last)
	}
	for _, age := range []time.Duration{FreshFor, FreshFor + time.Millisecond, 3 * time.Minute, KeepHours} {
		silent, err := json.Marshal(currentAt(reading, sampleTime.Add(age)))
		if err != nil || string(silent) != `{"sampledAt":"2026-12-27T19:33:20Z","freshForMs":0,"problems":["silent"]}` {
			t.Fatalf("a collector silent for %v reads %s, %v", age, silent, err)
		}
	}
}
