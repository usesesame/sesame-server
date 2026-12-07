package httpapi

import (
	"crypto/ed25519"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"usesesame.app/backend/internal/syncproto"
)

func TestSyncNumbersAboveTheStoredRangeAreRefusedAsInvalid(t *testing.T) {
	logs := captureLogs(t)
	f := newSyncMailFixture(t, "sync-range-owner-1")
	f.createVault()
	f.pairNewcomer()
	top := strconv.FormatUint(1<<63-1, 10)
	above := strconv.FormatUint(1<<63, 10)
	for _, target := range []string{"/v1/sync/device-list?after=" + above, "/v1/sync/headers?after=" + above} {
		response := f.env.read(f.owner, target)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "sync_invalid") {
			t.Fatalf("%s = %d %s, want 400 sync_invalid", target, response.Code, response.Body.String())
		}
	}
	for target, empty := range map[string]string{"/v1/sync/device-list?after=" + top: `"entries":[]`, "/v1/sync/headers?after=" + top: `"headers":[]`} {
		response := f.env.read(f.owner, target)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), empty) {
			t.Fatalf("%s = %d %s, want 200 with an empty list", target, response.Code, response.Body.String())
		}
	}
	added, pkg := f.addEntry(2, f.created.Digest())
	added.SnapshotFloor = 1 << 63
	added = syncproto.SignDeviceListEntry(f.owner.key, added)
	pkg.EntryDigest = added.Digest()
	pkg.Signature = syncMailB64(ed25519.Sign(f.owner.key, pkg.SigningPayload()))
	response := f.env.signed(f.owner, http.MethodPost, "/v1/sync/devices", map[string]any{"entry": added, "package": syncMailPackage(pkg)})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "sync_invalid") {
		t.Fatalf("an approval with a floor above the range = %d %s, want 400 sync_invalid", response.Code, response.Body.String())
	}
	if list := f.env.read(f.owner, "/v1/sync/device-list?after=1"); !strings.Contains(list.Body.String(), `"entries":[]`) {
		t.Fatalf("the refused approval stored an entry: %s", list.Body.String())
	}
	if strings.Contains(logs.String(), "sync request failed") {
		t.Fatalf("an invalid number was logged as a failure: %s", logs.String())
	}
}
