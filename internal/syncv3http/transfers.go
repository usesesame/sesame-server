package syncv3http

import (
	"sync"
)

const (
	defaultUploadBudgetBytes = 48 << 20
	defaultDownloadLimit     = 8
)

type transferGate struct {
	mu            sync.Mutex
	uploadBudget  int64
	uploadBytes   int64
	uploading     map[string]struct{}
	ownerBytes    map[string]int64
	downloadLimit int
	downloads     int
	downloading   map[string]int
}

func newTransferGate(uploadBudget int64, downloadLimit int) *transferGate {
	return &transferGate{
		uploadBudget:  max(uploadBudget, smallBodyBytes),
		uploading:     map[string]struct{}{},
		ownerBytes:    map[string]int64{},
		downloadLimit: max(downloadLimit, 1),
		downloading:   map[string]int{},
	}
}

func uploadWeight(declared int64) int64 {
	if declared < 0 || declared > snapshotBodyBytes {
		return snapshotBodyBytes
	}
	return max(declared, smallBodyBytes)
}

func (gate *transferGate) ownerUploadLimit() int64 {
	return max(gate.uploadBudget/2, min(snapshotBodyBytes, gate.uploadBudget))
}

func (gate *transferGate) beginUpload(owner, device string, declared int64) (func(), bool) {
	weight := uploadWeight(declared)
	slot := owner + "/" + device
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if _, busy := gate.uploading[slot]; busy || gate.uploadBytes+weight > gate.uploadBudget || gate.ownerBytes[owner]+weight > gate.ownerUploadLimit() {
		return nil, false
	}
	gate.uploading[slot] = struct{}{}
	gate.uploadBytes += weight
	gate.ownerBytes[owner] += weight
	return func() {
		gate.mu.Lock()
		defer gate.mu.Unlock()
		delete(gate.uploading, slot)
		gate.uploadBytes -= weight
		if gate.ownerBytes[owner] <= weight {
			delete(gate.ownerBytes, owner)
			return
		}
		gate.ownerBytes[owner] -= weight
	}, true
}

func (gate *transferGate) ownerDownloadLimit() int {
	return max(gate.downloadLimit/2, 1)
}

func (gate *transferGate) beginDownload(owner string) (func(), bool) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.downloads >= gate.downloadLimit || gate.downloading[owner] >= gate.ownerDownloadLimit() {
		return nil, false
	}
	gate.downloads++
	gate.downloading[owner]++
	return func() {
		gate.mu.Lock()
		defer gate.mu.Unlock()
		gate.downloads--
		if gate.downloading[owner] <= 1 {
			delete(gate.downloading, owner)
			return
		}
		gate.downloading[owner]--
	}, true
}
