package accounts

import (
	"context"
	"testing"
	"time"
)

func TestDesktopsCanBeGroupedOnlyByPlatformOrVersion(t *testing.T) {
	for _, column := range []string{"device_name", "account_id", "platform; DROP TABLE sesame_accounts", ""} {
		if _, err := DesktopGroupsAt(context.Background(), nil, time.Now(), column); err == nil {
			t.Fatalf("grouping by %q was allowed", column)
		}
	}
}
