package syncv3http

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOneDeviceUploadsOneSnapshotAtATime(t *testing.T) {
	gate := newTransferGate(defaultUploadBudgetBytes, defaultDownloadLimit)
	release, ok := gate.beginUpload("owner-a", "device-a", 1<<20)
	if !ok {
		t.Fatal("the first upload was refused")
	}
	if _, ok := gate.beginUpload("owner-a", "device-a", 1<<20); ok {
		t.Fatal("the same device started a second upload")
	}
	if _, ok := gate.beginUpload("owner-b", "device-a", 1<<20); !ok {
		t.Fatal("another owner was refused while the budget had room")
	}
	release()
	if _, ok := gate.beginUpload("owner-a", "device-a", 1<<20); !ok {
		t.Fatal("the device could not upload after the first upload finished")
	}
}

func TestOneOwnerCannotTakeMoreThanHalfTheUploadBudget(t *testing.T) {
	gate := newTransferGate(defaultUploadBudgetBytes, defaultDownloadLimit)
	releaseFirst, ok := gate.beginUpload("owner-a", "device-1", snapshotBodyBytes)
	if !ok {
		t.Fatal("the owner's first snapshot was refused")
	}
	if _, ok := gate.beginUpload("owner-a", "device-2", snapshotBodyBytes); ok {
		t.Fatal("a second device of the same owner took more than half the upload budget")
	}
	if _, ok := gate.beginUpload("owner-a", "device-3", -1); ok {
		t.Fatal("an upload of unknown length from the same owner took more than half the upload budget")
	}
	if _, ok := gate.beginUpload("owner-a", "device-2", 1); !ok {
		t.Fatal("a small upload from another device of the owner was refused while the owner had room")
	}
	if _, ok := gate.beginUpload("owner-b", "device-1", snapshotBodyBytes); !ok {
		t.Fatal("another owner was refused while the budget had room")
	}
	releaseFirst()
	if _, ok := gate.beginUpload("owner-a", "device-4", snapshotBodyBytes); !ok {
		t.Fatal("the owner could not upload a snapshot after its first one finished")
	}
}

func TestASmallUploadBudgetStillAdmitsOneSnapshot(t *testing.T) {
	gate := newTransferGate(snapshotBodyBytes+smallBodyBytes, defaultDownloadLimit)
	if _, ok := gate.beginUpload("owner-a", "device-1", snapshotBodyBytes); !ok {
		t.Fatal("a budget that fits one snapshot refused it")
	}
	if _, ok := gate.beginUpload("owner-a", "device-2", 1); ok {
		t.Fatal("an owner went past the whole snapshot it was allowed")
	}
	if _, ok := gate.beginUpload("owner-b", "device-1", 1); !ok {
		t.Fatal("another owner was refused while the budget had room")
	}
}

func TestUploadsShareAByteBudget(t *testing.T) {
	gate := newTransferGate(2*snapshotBodyBytes, defaultDownloadLimit)
	releaseA, ok := gate.beginUpload("owner-a", "device-a", snapshotBodyBytes)
	if !ok {
		t.Fatal("the first full upload was refused")
	}
	if _, ok := gate.beginUpload("owner-b", "device-a", -1); !ok {
		t.Fatal("an upload of unknown length did not fit the remaining budget")
	}
	if _, ok := gate.beginUpload("owner-c", "device-a", 1); ok {
		t.Fatal("an upload was admitted past the budget")
	}
	releaseA()
	for index := range snapshotBodyBytes / smallBodyBytes {
		if _, ok := gate.beginUpload(string(rune('d'+index)), "device-a", 1); !ok {
			t.Fatalf("small upload %d did not fit the freed budget", index)
		}
	}
	if _, ok := gate.beginUpload("owner-z", "device-a", 1); ok {
		t.Fatal("a small upload was admitted past the budget")
	}
}

func TestAnOversizedDeclarationCountsAsAFullUpload(t *testing.T) {
	if uploadWeight(snapshotBodyBytes+1) != snapshotBodyBytes || uploadWeight(-1) != snapshotBodyBytes {
		t.Fatal("an oversized or unknown length must weigh as much as the largest upload")
	}
	if uploadWeight(0) != smallBodyBytes {
		t.Fatal("a tiny upload must still weigh something")
	}
}

func TestDownloadsAreLimitedInTotalAndPerOwner(t *testing.T) {
	gate := newTransferGate(defaultUploadBudgetBytes, 4)
	releaseFirst, ok := gate.beginDownload("owner-a")
	if !ok {
		t.Fatal("the first download was refused")
	}
	if _, ok := gate.beginDownload("owner-a"); !ok {
		t.Fatal("a second device of the same owner was refused")
	}
	if _, ok := gate.beginDownload("owner-a"); ok {
		t.Fatal("one owner took more than half of the download slots")
	}
	if _, ok := gate.beginDownload("owner-b"); !ok {
		t.Fatal("another owner was refused while slots were free")
	}
	if _, ok := gate.beginDownload("owner-c"); !ok {
		t.Fatal("the last slot was refused")
	}
	if _, ok := gate.beginDownload("owner-d"); ok {
		t.Fatal("a download was admitted past the limit")
	}
	releaseFirst()
	if _, ok := gate.beginDownload("owner-d"); !ok {
		t.Fatal("a freed slot was not reusable")
	}
}

type markingRecorder struct {
	*httptest.ResponseRecorder
	marked bool
}

func (recorder *markingRecorder) MarkRefusedAsBusy() { recorder.marked = true }

func TestABusyTransferRefusalIsMarkedAndAnAdmittedTransferIsNot(t *testing.T) {
	gate := newTransferGate(smallBodyBytes, 1)
	release, admitted := gate.beginUpload("owner-fictional", "device-a", 1024)
	if !admitted {
		t.Fatal("the first upload was refused")
	}
	defer release()

	refused := &markingRecorder{ResponseRecorder: httptest.NewRecorder()}
	_, refusedAdmitted := gate.beginUpload("owner-fictional", "device-a", 1024)
	if _, ok := startTransfer(refused, nil, refusedAdmitted); ok {
		t.Fatal("a second upload from the same owner was admitted")
	}
	if !refused.marked || refused.Code != http.StatusServiceUnavailable || refused.Header().Get("Retry-After") == "" {
		t.Fatalf("refused upload marked %v status %d retry %q, want a marked 503 with Retry-After", refused.marked, refused.Code, refused.Header().Get("Retry-After"))
	}

	downloadRelease, downloadAdmitted := gate.beginDownload("owner-fictional")
	if !downloadAdmitted {
		t.Fatal("the first download was refused")
	}
	defer downloadRelease()
	refusedDownload := &markingRecorder{ResponseRecorder: httptest.NewRecorder()}
	_, secondDownload := gate.beginDownload("owner-fictional")
	if _, ok := startTransfer(refusedDownload, nil, secondDownload); ok || !refusedDownload.marked {
		t.Fatalf("a download over the limit was admitted %v or not marked %v", ok, refusedDownload.marked)
	}

	accepted := &markingRecorder{ResponseRecorder: httptest.NewRecorder()}
	if _, ok := startTransfer(accepted, func() {}, true); !ok || accepted.marked {
		t.Fatalf("an admitted transfer returned %v and marked %v", ok, accepted.marked)
	}
}
