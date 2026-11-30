package server_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/selfhost/server"
	"usesesame.app/backend/internal/selfhost/sqlitestore"
	"usesesame.app/backend/internal/selfhost/storetest"
	"usesesame.app/backend/internal/syncsvc"
)

const storageFullBody = `{"error":{"code":"%s","message":"This server has run out of storage space."}}` + "\n"

type failingSyncStorage struct {
	inner syncsvc.Storage
	mu    sync.Mutex
	fail  error
}

func (s *failingSyncStorage) failWith(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = err
}

func (s *failingSyncStorage) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail
}

func (s *failingSyncStorage) Update(ctx context.Context, fn func(syncsvc.Tx) error) error {
	return s.inner.Update(ctx, func(tx syncsvc.Tx) error {
		if failure := s.failure(); failure != nil {
			return failure
		}
		return fn(tx)
	})
}

func (s *failingSyncStorage) View(ctx context.Context, fn func(syncsvc.Tx) error) error {
	return s.inner.View(ctx, fn)
}

func withFailingSyncStorage(t *testing.T, storage *failingSyncStorage) option {
	return func(cfg *server.Config) {
		store, err := sqlitestore.Open(t.Context(), sqlitestore.Options{
			Path:     filepath.Join(t.TempDir(), "sync.db"),
			AdminKey: bytes.Repeat([]byte{9}, 32),
			Now:      cfg.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		storage.inner = store.SyncStorage()
		service, err := syncsvc.New(storage, syncsvc.Config{ReceiptKey: cfg.SigningKey, Now: cfg.Now})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Sync = service
	}
}

func expectStorageFull(t *testing.T, recorder *httptest.ResponseRecorder, code string) {
	t.Helper()
	if recorder.Code != http.StatusInsufficientStorage {
		t.Fatalf("status = %d, want 507: %s", recorder.Code, recorder.Body.String())
	}
	if want := fmt.Sprintf(storageFullBody, code); recorder.Body.String() != want {
		t.Fatalf("body = %q, want %q", recorder.Body.String(), want)
	}
	if strings.Contains(recorder.Body.String(), "/srv/") || strings.Contains(recorder.Body.String(), "sesame-fictional") {
		t.Fatalf("the answer leaks a path: %s", recorder.Body.String())
	}
	if retry := recorder.Header().Get("Retry-After"); retry != "" {
		t.Fatalf("a full disk asked for a retry after %q", retry)
	}
}

func fullDiskFailures(t *testing.T) map[string]error {
	return map[string]error{
		"sqlite full": fmt.Errorf("sqlitestore: write /srv/sesame-fictional/data/sesame.db: %w", storetest.SQLiteFullError(t)),
		"no space":    fmt.Errorf("sqlitestore: commit: %w", storetest.NoSpaceError()),
	}
}

func TestAnOrdinaryWriteOnAFullDiskAnswersStorageFull(t *testing.T) {
	for name, failure := range fullDiskFailures(t) {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			o := e.createFirstOwner("Dana")
			e.store.memberErr = failure
			expectStorageFull(t, o.do(req{method: http.MethodPost, path: "/v1/owner/members", body: map[string]string{"name": "Ana"}}), "storage_full")
		})
	}
}

func TestAnOrdinaryWriteFailingForAnotherReasonStillAnswersUnavailable(t *testing.T) {
	e := newEnv(t)
	o := e.createFirstOwner("Dana")
	e.store.memberErr = errors.New("fictional locked database at /srv/sesame-fictional/data/sesame.db")
	recorder := o.do(req{method: http.MethodPost, path: "/v1/owner/members", body: map[string]string{"name": "Ana"}})
	expectError(t, recorder, http.StatusServiceUnavailable, "unavailable")
	if strings.Contains(recorder.Body.String(), "/srv/") {
		t.Fatalf("the answer leaks a path: %s", recorder.Body.String())
	}
}

func TestARateLimitWriteOnAFullDiskAnswersByRoute(t *testing.T) {
	for name, failure := range fullDiskFailures(t) {
		t.Run(name, func(t *testing.T) {
			storage := &failingSyncStorage{}
			e := newEnv(t, withFailingSyncStorage(t, storage))
			o := e.createFirstOwner("Dana")
			token, _ := e.pairedDevice(o)
			e.setSyncFlag(true, nil)
			e.store.rateLimitErr = failure
			expectStorageFull(t, e.do(req{path: "/v1/sync/state", header: bearer(token)}), "sync_server_full")
			expectStorageFull(t, e.do(req{path: "/v1/desktop/config", header: bearer(token)}), "storage_full")
		})
	}
	e := newEnv(t)
	o := e.createFirstOwner("Dana")
	token, _ := e.pairedDevice(o)
	e.store.rateLimitErr = errors.New("fictional locked database")
	expectError(t, e.do(req{path: "/v1/desktop/config", header: bearer(token)}), http.StatusServiceUnavailable, "rate_limit_unavailable")
}

func TestASyncUploadOnAFullDiskAnswersSyncServerFull(t *testing.T) {
	for name, failure := range fullDiskFailures(t) {
		t.Run(name, func(t *testing.T) {
			storage := &failingSyncStorage{}
			e := newEnv(t, withFailingSyncStorage(t, storage))
			o := e.createFirstOwner("Dana")
			token, tokenID := e.pairedDevice(o)
			e.setSyncFlag(true, nil)
			laptop := e.newSyncDevice(token, tokenID, "laptop")
			laptop.createVault()

			storage.failWith(failure)
			code, body := laptop.upload(1)
			if code != http.StatusInsufficientStorage {
				t.Fatalf("upload = %d %v", code, body)
			}
			if got := fmt.Sprint(body["error"]); got != "map[code:sync_server_full message:This server has run out of storage space.]" {
				t.Fatalf("upload error = %s", got)
			}

			storage.failWith(nil)
			if code, body := laptop.upload(1); code != http.StatusCreated {
				t.Fatalf("upload after space was freed = %d %v", code, body)
			}
		})
	}
}

func TestASyncUploadFailingForAnotherReasonStillAnswersUnavailable(t *testing.T) {
	storage := &failingSyncStorage{}
	e := newEnv(t, withFailingSyncStorage(t, storage))
	o := e.createFirstOwner("Dana")
	token, tokenID := e.pairedDevice(o)
	e.setSyncFlag(true, nil)
	laptop := e.newSyncDevice(token, tokenID, "laptop")
	laptop.createVault()

	storage.failWith(errors.New("fictional locked database at /srv/sesame-fictional/data/sesame.db"))
	code, body := laptop.upload(1)
	if code != http.StatusServiceUnavailable || fmt.Sprint(body["error"]) != "map[code:sync_unavailable message:Sesame Sync is temporarily unavailable.]" {
		t.Fatalf("upload = %d %v", code, body)
	}
}

func TestTheConsoleNamesAFullDiskUntilItClears(t *testing.T) {
	e := newEnv(t, withPublicURL("https://vault.example.test"))
	o := e.createFirstOwner("Dana")
	at := e.clock.Now()
	e.store.backupAt = &at
	writeText := "The server could not write to its database because the disk is full."
	backupText := "The last backup failed because the disk is full."

	e.store.storageFullOnWrite = true
	system := decodeBody(t, o.do(req{path: "/v1/owner/system"}))
	if !equalStrings(anyStrings(system["warnings"]), []string{writeText}) || !equalStrings(anyStrings(system["warningCodes"]), []string{"storage"}) {
		t.Fatalf("system after a full disk write = %v %v", system["warnings"], system["warningCodes"])
	}

	e.store.storageFullOnBackup = true
	system = decodeBody(t, o.do(req{path: "/v1/owner/system"}))
	if !equalStrings(anyStrings(system["warnings"]), []string{writeText, backupText}) || !equalStrings(anyStrings(system["warningCodes"]), []string{"storage", "storage"}) {
		t.Fatalf("system after a full disk backup = %v %v", system["warnings"], system["warningCodes"])
	}

	e.store.storageFullOnWrite = false
	e.store.storageFullOnBackup = false
	system = decodeBody(t, o.do(req{path: "/v1/owner/system"}))
	if warnings := anyStrings(system["warnings"]); len(warnings) != 0 {
		t.Fatalf("warnings after the disk cleared = %v", warnings)
	}
}

func TestTheConsoleNamesAFullDiskFromTheSQLiteStore(t *testing.T) {
	storage := &failingSyncStorage{}
	e := newSQLiteEnv(t)
	issue, err := e.setupStore.StartFirstSetup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o := e.completeSetup(issue.Token, "Dana")
	store := e.cfg.Store.(*sqlitestore.Store)
	storage.inner = store.SyncStorage()
	storage.failWith(storetest.NoSpaceError())
	if err := storage.Update(t.Context(), func(syncsvc.Tx) error { return nil }); !errors.Is(err, syncsvc.ErrStorageFull) {
		t.Fatalf("update = %v", err)
	}
	writeText := "The server could not write to its database because the disk is full."
	if warnings := anyStrings(decodeBody(t, o.do(req{path: "/v1/owner/system"}))["warnings"]); !containsString(warnings, writeText) {
		t.Fatalf("warnings after a full disk write = %v", warnings)
	}
	expectStatus(t, o.do(req{method: http.MethodPost, path: "/v1/owner/members", body: map[string]string{"name": "Ana"}}), http.StatusCreated)
	if warnings := anyStrings(decodeBody(t, o.do(req{path: "/v1/owner/system"}))["warnings"]); !containsString(warnings, writeText) {
		t.Fatalf("a later write that succeeded cleared the warning = %v", warnings)
	}
	e.clock.Advance(15 * time.Minute)
	if warnings := anyStrings(decodeBody(t, o.do(req{path: "/v1/owner/system"}))["warnings"]); containsString(warnings, writeText) {
		t.Fatalf("warnings fifteen minutes after the last failure = %v", warnings)
	}
}
