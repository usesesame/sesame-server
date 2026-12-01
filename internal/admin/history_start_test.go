package admin

import (
	"testing"
	"time"
)

func TestTheHistoryStartsOnTheMondayOnOrBefore182DaysAgo(t *testing.T) {
	for today, want := range map[string]string{
		"2026-12-01": "2026-06-01",
		"2026-11-30": "2026-06-01",
		"2026-12-06": "2026-06-01",
		"2026-12-07": "2026-06-08",
	} {
		day, err := time.Parse("2006-01-02", today)
		if err != nil {
			t.Fatal(err)
		}
		if got := HistoryStart(day.Add(23 * time.Hour)).Format("2006-01-02"); got != want {
			t.Fatalf("the history for %s starts on %s, want %s", today, got, want)
		}
	}
}
