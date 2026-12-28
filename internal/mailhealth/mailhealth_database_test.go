package mailhealth

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

func openStore(t *testing.T) (*Store, *accounts.PostgresStore) {
	t.Helper()
	database := testdb.Open(t, accounts.Open)
	clear := func() {
		if _, err := database.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_health_latest; DELETE FROM sesame_mail_health_hours`); err != nil {
			t.Fatalf("clear mail health: %v", err)
		}
	}
	clear()
	t.Cleanup(clear)
	return NewStore(database.DB()), database
}

func record(t *testing.T, store *Store, at time.Time, fields string) error {
	t.Helper()
	reading, err := Parse(body(at, fields), at)
	if err != nil {
		t.Fatal(err)
	}
	return store.Record(context.Background(), reading)
}

func TestRecordKeepsTheNewestReadingAndThePeaks(t *testing.T) {
	store, _ := openStore(t)
	hour := sampleTime.Truncate(time.Hour)
	readings := []struct {
		at     time.Time
		fields string
	}{
		{hour, `"queued":4,"overdueSeconds":20,"mailboxBytes":90,"diskUsedBytes":100,"diskTotalBytes":200`},
		{hour.Add(15 * time.Second), `"queued":9,"overdueSeconds":50,"mailboxBytes":100,"diskUsedBytes":150,"diskTotalBytes":200`},
		{hour.Add(30 * time.Second), `"backupAgeSeconds":4`},
		{hour.Add(time.Minute), `"queued":2,"overdueSeconds":0,"mailboxBytes":95,"diskUsedBytes":20,"diskTotalBytes":200`},
		{hour.Add(90 * time.Second), `"backupAgeSeconds":4`},
		{hour.Add(time.Hour), `"backupAgeSeconds":5`},
	}
	for _, reading := range readings {
		if err := record(t, store, reading.at, reading.fields); err != nil {
			t.Fatal(err)
		}
	}
	for _, old := range []time.Time{hour.Add(time.Hour), hour.Add(59 * time.Minute)} {
		if err := record(t, store, old, `"queued":500`); !errors.Is(err, ErrStale) {
			t.Fatalf("a reading from %v gave %v", old, err)
		}
	}
	report, err := store.Report(context.Background(), hour.Add(time.Hour+time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if report.Current.Queued != nil || *report.Current.BackupAgeSeconds != 5 {
		t.Fatalf("the current reading is %+v", report.Current)
	}
	hours, err := json.Marshal(report.Hours)
	want := `[{"hour":"2026-12-27T19:00:00Z","readings":5,"queuedPeak":9,"overdueSecondsPeak":50,"mailboxBytes":95,"diskFreeBytesMin":50},{"hour":"2026-12-27T20:00:00Z","readings":1}]`
	if err != nil || string(hours) != want {
		t.Fatalf("the hours are %s, %v", hours, err)
	}
}

func TestReportKeepsEveryMeasurementInItsPlace(t *testing.T) {
	store, _ := openStore(t)
	withoutCertificate := strings.TrimSuffix(wholeReading, `,"certificateDaysLeft":40`)
	withoutMailboxes := strings.Replace(wholeReading, `"mailboxBytes":4096,`, "", 1)
	const otherReading = `"queued":9,"overdueSeconds":40,"mailboxBytes":8192,"diskUsedBytes":1700,"diskTotalBytes":2000,"backupAgeSeconds":700,"offsiteBackupAgeSeconds":1000,"certificateDaysLeft":39`
	withoutDisk := strings.Replace(otherReading, `"diskUsedBytes":1700,"diskTotalBytes":2000,`, "", 1)
	emptyQueue := strings.Replace(wholeReading, `"queued":3,"overdueSeconds":12`, `"queued":0,"overdueSeconds":0`, 1)
	for _, test := range []struct {
		at           time.Time
		fields, want string
		readAfter    time.Duration
	}{
		{sampleTime, wholeReading, `{"sampledAt":"2026-12-27T19:33:20Z","freshForMs":90000,"problems":[],` + wholeReading + `}`, 0},
		{sampleTime.Add(20 * time.Second), otherReading, `{"sampledAt":"2026-12-27T19:33:40Z","freshForMs":90000,"problems":["disk"],` + otherReading + `}`, 0},
		{sampleTime.Add(40 * time.Second), withoutDisk, `{"sampledAt":"2026-12-27T19:34:00Z","freshForMs":90000,"problems":["incomplete"],` + withoutDisk + `}`, 0},
		{sampleTime.Add(time.Minute), withoutCertificate, `{"sampledAt":"2026-12-27T19:34:20Z","freshForMs":90000,"problems":["incomplete"],` + withoutCertificate + `}`, 0},
		{sampleTime.Add(2 * time.Minute), wholeReading, `{"sampledAt":"2026-12-27T19:35:20Z","freshForMs":0,"problems":["silent"]}`, 3 * time.Minute},
		{sampleTime.Add(3 * time.Minute), withoutMailboxes, `{"sampledAt":"2026-12-27T19:36:20Z","freshForMs":90000,"problems":["incomplete"],` + withoutMailboxes + `}`, 0},
		{sampleTime.Add(time.Hour), emptyQueue, `{"sampledAt":"2026-12-27T20:33:20Z","freshForMs":90000,"problems":[],` + emptyQueue + `}`, 0},
	} {
		if err := record(t, store, test.at, test.fields); err != nil {
			t.Fatal(err)
		}
		report, err := store.Report(context.Background(), test.at.Add(test.readAfter))
		if err != nil {
			t.Fatal(err)
		}
		if current, err := json.Marshal(report.Current); err != nil || string(current) != test.want {
			t.Fatalf("the current reading is %s instead of %s, %v", current, test.want, err)
		}
	}
	report, err := store.Report(context.Background(), sampleTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"hour":"2026-12-27T19:00:00Z","readings":6,"queuedPeak":9,"overdueSecondsPeak":40,"mailboxBytes":4096,"diskFreeBytesMin":140},{"hour":"2026-12-27T20:00:00Z","readings":1,"queuedPeak":0,"overdueSecondsPeak":0,"mailboxBytes":4096,"diskFreeBytesMin":140}]`
	if hours, err := json.Marshal(report.Hours); err != nil || string(hours) != want {
		t.Fatalf("the hours are %s, %v", hours, err)
	}
}

func TestReportKeepsTheLargestNumbers(t *testing.T) {
	store, _ := openStore(t)
	const largest = `"queued":9007199254740991,"overdueSeconds":315360000,"mailboxBytes":9007199254740991,"diskUsedBytes":1,"diskTotalBytes":9007199254740991,"backupAgeSeconds":315360000,"offsiteBackupAgeSeconds":315360000,"certificateDaysLeft":3650`
	const ordinary = `"queued":3,"overdueSeconds":12,"mailboxBytes":5368709120,"diskUsedBytes":8589934592,"diskTotalBytes":17179869184,"backupAgeSeconds":600,"offsiteBackupAgeSeconds":900,"certificateDaysLeft":40`
	for _, test := range []struct {
		at                    time.Time
		fields, current, hour string
	}{
		{sampleTime, largest, `"problems":["overdue","backup"],` + largest, `"queuedPeak":9007199254740991,"overdueSecondsPeak":315360000,"mailboxBytes":9007199254740991,"diskFreeBytesMin":9007199254740990`},
		{sampleTime.Add(time.Hour), ordinary, `"problems":[],` + ordinary, `"queuedPeak":3,"overdueSecondsPeak":12,"mailboxBytes":5368709120,"diskFreeBytesMin":8589934592`},
	} {
		if err := record(t, store, test.at, test.fields); err != nil {
			t.Fatal(err)
		}
		report, err := store.Report(context.Background(), test.at)
		if err != nil {
			t.Fatal(err)
		}
		if current, err := json.Marshal(report.Current); err != nil || !strings.HasSuffix(string(current), test.current+`}`) {
			t.Fatalf("the current reading is %s instead of %s, %v", current, test.current, err)
		}
		if hours, err := json.Marshal(report.Hours); err != nil || !strings.HasSuffix(string(hours), `"readings":1,`+test.hour+`}]`) {
			t.Fatalf("the hours are %s instead of %s, %v", hours, test.hour, err)
		}
	}
}

func TestAMissingMeasurementNeverShowsTheEarlierOne(t *testing.T) {
	store, _ := openStore(t)
	at := sampleTime
	for _, missing := range []struct{ fields, problems string }{
		{`"queued":3,`, `["incomplete"]`},
		{`"overdueSeconds":12,`, `["incomplete"]`},
		{`"queued":3,"overdueSeconds":12,`, `["incomplete"]`},
		{`"mailboxBytes":4096,`, `["incomplete"]`},
		{`"diskUsedBytes":60,"diskTotalBytes":200,`, `["incomplete"]`},
		{`"backupAgeSeconds":600,`, `["incomplete"]`},
		{`"offsiteBackupAgeSeconds":900,`, `[]`},
		{`,"certificateDaysLeft":40`, `["incomplete"]`},
	} {
		fields := strings.Replace(wholeReading, missing.fields, "", 1)
		if fields == wholeReading {
			t.Fatalf("%s is not in the whole reading", missing.fields)
		}
		for _, reading := range []struct{ fields, problems string }{{wholeReading, `[]`}, {fields, missing.problems}} {
			at = at.Add(time.Second)
			if err := record(t, store, at, reading.fields); err != nil {
				t.Fatal(err)
			}
			report, err := store.Report(context.Background(), at)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf(`{"sampledAt":%q,"freshForMs":90000,"problems":%s,%s}`, at.Format(time.RFC3339), reading.problems, reading.fields)
			if current, err := json.Marshal(report.Current); err != nil || string(current) != want {
				t.Fatalf("the current reading is %s instead of %s, %v", current, want, err)
			}
		}
	}
}

func TestAnHourWithoutAMeasurementShowsNone(t *testing.T) {
	store, _ := openStore(t)
	for count, want := range []string{
		`[{"hour":"2026-12-27T19:00:00Z","readings":1}]`,
		`[{"hour":"2026-12-27T19:00:00Z","readings":2}]`,
	} {
		at := sampleTime.Add(time.Duration(count) * time.Second)
		if err := record(t, store, at, `"backupAgeSeconds":4`); err != nil {
			t.Fatal(err)
		}
		report, err := store.Report(context.Background(), at)
		if err != nil {
			t.Fatal(err)
		}
		if hours, err := json.Marshal(report.Hours); err != nil || string(hours) != want {
			t.Fatalf("the hours are %s instead of %s, %v", hours, want, err)
		}
	}
	if err := record(t, store, sampleTime.Add(2*time.Second), wholeReading); err != nil {
		t.Fatal(err)
	}
	report, err := store.Report(context.Background(), sampleTime.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"hour":"2026-12-27T19:00:00Z","readings":3,"queuedPeak":3,"overdueSecondsPeak":12,"mailboxBytes":4096,"diskFreeBytesMin":140}]`
	if hours, err := json.Marshal(report.Hours); err != nil || string(hours) != want {
		t.Fatalf("the hours are %s instead of %s, %v", hours, want, err)
	}
}

func TestReportShowsOneMoment(t *testing.T) {
	store, database := openStore(t)
	ctx := context.Background()
	lock, err := database.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.ExecContext(ctx, `LOCK TABLE sesame_mail_deletions IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var report Report
	finished := make(chan error, 1)
	go func() {
		var err error
		report, err = store.Report(ctx, sampleTime)
		finished <- err
	}()
	for waiting, deadline := 0, time.Now().Add(10*time.Second); waiting == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the report never waited for the locked table")
		}
		if err := lock.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks WHERE relation = 'sesame_mail_deletions'::regclass AND NOT granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := record(t, store, sampleTime, `"queued":1`); err != nil {
		t.Fatal(err)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil || report.Current != nil || len(report.Hours) != 0 {
		t.Fatalf("the report mixes two moments: %+v, %+v, %v", report.Current, report.Hours, err)
	}
}

func TestAReadingIsSavedWholeOrNotAtAll(t *testing.T) {
	store, database := openStore(t)
	ctx := context.Background()
	limit := func(statement string) {
		t.Helper()
		if _, err := database.DB().ExecContext(ctx, `ALTER TABLE sesame_mail_health_hours `+statement); err != nil {
			t.Fatal(err)
		}
	}
	saved := func() string {
		t.Helper()
		report, err := store.Report(ctx, sampleTime.Add(30*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(*report.Current.Queued, *report.Hours[0].QueuedPeak, report.Hours[0].Readings)
	}
	if err := record(t, store, sampleTime, `"queued":3`); err != nil {
		t.Fatal(err)
	}
	limit(`ADD CONSTRAINT fictional_limit CHECK (readings < 2)`)
	t.Cleanup(func() { limit(`DROP CONSTRAINT IF EXISTS fictional_limit`) })
	next := sampleTime.Add(30 * time.Second)
	if err := record(t, store, next, `"queued":10`); err == nil || errors.Is(err, ErrStale) {
		t.Fatalf("a reading whose hour could not be saved gave %v", err)
	}
	if got := saved(); got != "3 3 1" {
		t.Fatalf("a failed reading left %s", got)
	}
	limit(`DROP CONSTRAINT fictional_limit`)
	if err := record(t, store, next, `"queued":10`); err != nil {
		t.Fatalf("the same reading sent again gave %v", err)
	}
	if got := saved(); got != "10 10 2" {
		t.Fatalf("the reading sent again left %s", got)
	}
	limit(`ADD CONSTRAINT fictional_limit UNIQUE (readings) DEFERRABLE INITIALLY DEFERRED`)
	for count, want := range []bool{true, false} {
		if err := record(t, store, sampleTime.Add(time.Duration(count+1)*time.Hour), `"queued":20`); want != (err == nil) {
			t.Fatalf("hour %d gave %v", count+1, err)
		}
	}
}

func TestOneOfTwoSimultaneousReadingsWins(t *testing.T) {
	store, _ := openStore(t)
	results := make([]error, 8)
	var group sync.WaitGroup
	for index := range results {
		group.Go(func() {
			reading, err := Parse(body(sampleTime, `"queued":1`), sampleTime)
			if err == nil {
				err = store.Record(context.Background(), reading)
			}
			results[index] = err
		})
	}
	group.Wait()
	saved := 0
	for _, err := range results {
		switch {
		case err == nil:
			saved++
		case !errors.Is(err, ErrStale):
			t.Fatal(err)
		}
	}
	report, err := store.Report(context.Background(), sampleTime)
	if err != nil || saved != 1 || len(report.Hours) != 1 || report.Hours[0].Readings != 1 {
		t.Fatalf("%d readings were saved: %+v, %v", saved, report.Hours, err)
	}
}

func TestReportBeforeTheFirstReading(t *testing.T) {
	store, database := openStore(t)
	if _, err := database.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_deletions`); err != nil {
		t.Fatal(err)
	}
	report, err := store.Report(context.Background(), sampleTime)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := json.Marshal(report); err != nil || string(got) != `{"current":null,"deletions":{"waiting":0},"hours":[]}` {
		t.Fatalf("an empty report is %s, %v", got, err)
	}
	if _, err := database.DB().ExecContext(context.Background(), `INSERT INTO sesame_mail_deletions (address, deleted_at) VALUES ('gone@mail.example.test', $1), ('later@mail.example.test', $2)`, sampleTime.Add(-time.Hour), sampleTime.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = database.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_deletions`) })
	report, err = store.Report(context.Background(), sampleTime)
	if err != nil || report.Deletions.Waiting != 2 || *report.Deletions.OldestAgeSeconds != 3600 {
		t.Fatalf("waiting deletions are %+v, %v", report.Deletions, err)
	}
}

func TestHoursEndAfterThirtyDays(t *testing.T) {
	store, database := openStore(t)
	now := time.Now().UTC()
	for _, age := range []time.Duration{KeepHours + 2*time.Hour, KeepHours - 2*time.Hour} {
		if err := record(t, store, now.Add(-age), `"queued":1`); err != nil {
			t.Fatal(err)
		}
	}
	if report, err := store.Report(context.Background(), now); err != nil || len(report.Hours) != 1 {
		t.Fatalf("the report shows %+v, %v", report.Hours, err)
	}
	if err := database.PurgeExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := database.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_mail_health_hours`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d hours are left, %v", left, err)
	}
}

func TestReportEndsWithTheCurrentHour(t *testing.T) {
	store, _ := openStore(t)
	now := time.Date(2026, 12, 27, 19, 59, 58, 0, time.UTC)
	for _, at := range []time.Time{now.Add(-KeepHours).Truncate(time.Hour), now.Add(-KeepHours).Truncate(time.Hour).Add(time.Hour), now, now.Add(2 * time.Second)} {
		if err := record(t, store, at, `"queued":1`); err != nil {
			t.Fatal(err)
		}
	}
	report, err := store.Report(context.Background(), now)
	if err != nil || len(report.Hours) != 2 || !report.Hours[1].Hour.Equal(now.Truncate(time.Hour)) {
		t.Fatalf("the hours are %+v, %v", report.Hours, err)
	}
}

func TestReportOnTheHourHasThirtyDays(t *testing.T) {
	store, _ := openStore(t)
	now := time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{now.Add(-KeepHours), now.Add(-KeepHours + time.Hour), now} {
		if err := record(t, store, at, `"queued":1`); err != nil {
			t.Fatal(err)
		}
	}
	report, err := store.Report(context.Background(), now)
	if err != nil || len(report.Hours) != 2 || !report.Hours[0].Hour.Equal(now.Add(-KeepHours+time.Hour)) {
		t.Fatalf("the hours are %+v, %v", report.Hours, err)
	}
}

func TestHoursEndAfterThirtyDaysAcrossAClockChange(t *testing.T) {
	store, _ := openStore(t)
	now := time.Now().UTC()
	yearDay := func(at time.Time) int {
		return time.Date(2027, at.Month(), min(at.Day(), 28), 0, 0, 0, 0, time.UTC).YearDay()
	}
	changed, later := yearDay(now.AddDate(0, 0, -15)), yearDay(now.AddDate(0, 0, 100))
	for name, days := range map[string][2]int{"forward": {changed, later}, "back": {later, changed}} {
		t.Run(name, func(t *testing.T) {
			separator := "?"
			if strings.Contains(testdb.URL(t), "?") {
				separator = "&"
			}
			zone := fmt.Sprintf("AAA0BBB-1,J%d/0,J%d/0", days[0], days[1])
			local, err := accounts.Open(context.Background(), testdb.URL(t)+separator+"timezone="+url.QueryEscape(zone))
			if err != nil {
				t.Fatal(err)
			}
			defer local.Close()
			var moved bool
			if err := local.DB().QueryRowContext(context.Background(), `SELECT NOW() - INTERVAL '30 days' <> NOW() - INTERVAL '720 hours'`).Scan(&moved); err != nil || !moved {
				t.Fatalf("the clock did not change in %s, %v", zone, err)
			}
			if _, err := store.db.ExecContext(context.Background(), `DELETE FROM sesame_mail_health_hours`); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(context.Background(), `INSERT INTO sesame_mail_health_hours (hour, readings) VALUES ($1, 1), ($2, 2)`, now.Add(-KeepHours-30*time.Minute), now.Add(-KeepHours+30*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := local.PurgeExpired(context.Background()); err != nil {
				t.Fatal(err)
			}
			var left, readings int
			if err := store.db.QueryRowContext(context.Background(), `SELECT COUNT(*), COALESCE(MIN(readings), 0) FROM sesame_mail_health_hours`).Scan(&left, &readings); err != nil || left != 1 || readings != 2 {
				t.Fatalf("%d hours are left with %d readings, %v", left, readings, err)
			}
		})
	}
}

func TestReportCoversThirtyDaysAcrossAClockChange(t *testing.T) {
	vilnius, err := time.LoadLocation("Europe/Vilnius")
	if err != nil {
		t.Fatal(err)
	}
	for _, month := range []time.Month{time.April, time.November} {
		store, _ := openStore(t)
		now := time.Date(2026, month, 4, 12, 30, 0, 0, vilnius)
		younger, older := now.UTC().Truncate(time.Hour).Add(-719*time.Hour), now.UTC().Truncate(time.Hour).Add(-720*time.Hour)
		if _, err := store.db.ExecContext(context.Background(), `INSERT INTO sesame_mail_health_hours (hour, readings) VALUES ($1, 1), ($2, 1)`, younger, older); err != nil {
			t.Fatal(err)
		}
		report, err := store.Report(context.Background(), now)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Hours) != 1 || !report.Hours[0].Hour.Equal(younger) {
			t.Fatalf("in %v the hours are %+v instead of only %v", month, report.Hours, younger)
		}
	}
}
