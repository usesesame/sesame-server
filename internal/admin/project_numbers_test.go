package admin

import (
	"reflect"
	"testing"
)

func TestDesktopGroupsNameOnlyKnownValuesAndFoldTheRestIntoOther(t *testing.T) {
	raw := map[string]int{
		"0.7.0": 9, "0.6.0": 8, "0.5.3": 7, "0.5.2": 6, "0.5.1": 5, "0.5.0": 4, "0.4.1": 3, "0.4.0": 2, "0.3.6": 1,
		"": 2, "0.7.0-casey@example.invalid": 1, "Casey's build": 1, "other": 1,
	}
	got := groupDesktopCounts(raw, knownVersion)
	want := []NamedCount{
		{Name: "0.7.0", Count: 9}, {Name: "0.6.0", Count: 8}, {Name: "0.5.3", Count: 7}, {Name: "0.5.2", Count: 6},
		{Name: "0.5.1", Count: 5}, {Name: "0.5.0", Count: 4}, {Name: "0.4.1", Count: 3},
		{Name: "", Count: 2},
		{Name: "other", Count: 6},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %+v, want %+v", got, want)
	}
	total := 0
	for _, group := range got {
		total += group.Count
	}
	if total != 50 {
		t.Fatalf("the groups add up to %d, want all 50 desktops", total)
	}
	if platforms := groupDesktopCounts(map[string]int{"linux": 2, "macos": 1, "Linux": 1, "casey@example.invalid": 1, "": 1}, knownPlatform); !reflect.DeepEqual(platforms, []NamedCount{{Name: "linux", Count: 2}, {Name: "macos", Count: 1}, {Name: "", Count: 1}, {Name: "other", Count: 2}}) {
		t.Fatalf("platforms = %+v", platforms)
	}
}
