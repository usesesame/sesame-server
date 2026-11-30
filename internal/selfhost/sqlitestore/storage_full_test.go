package sqlitestore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/selfhost"
	"usesesame.app/backend/internal/selfhost/storetest"
	"usesesame.app/backend/internal/syncsvc"
)

type steppedClock struct{ now time.Time }

func (c *steppedClock) read() time.Time { return c.now }

func openFullDiskStore(t *testing.T, path string, clock *steppedClock) *Store {
	t.Helper()
	store, err := Open(context.Background(), Options{Path: path, AdminKey: bytes.Repeat([]byte{3}, adminKeyLength), Now: clock.read})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func systemOf(t *testing.T, store *Store) selfhost.SystemInfo {
	t.Helper()
	info, err := store.System(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func capDatabase(t *testing.T, store *Store) {
	t.Helper()
	var pages int64
	if err := store.db.QueryRowContext(t.Context(), `PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), fmt.Sprintf(`PRAGMA max_page_count = %d`, pages)); err != nil {
		t.Fatal(err)
	}
}

func uncapDatabase(t *testing.T, store *Store) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(), `PRAGMA max_page_count = 1073741823`); err != nil {
		t.Fatal(err)
	}
}

func fillUntilFull(t *testing.T, store *Store, prefix string) {
	t.Helper()
	var failure error
	for attempt := 0; attempt < 400 && failure == nil; attempt++ {
		_, failure = store.RateLimit(t.Context(), fmt.Sprintf("%s-%04d-%s", prefix, attempt, strings.Repeat("k", 200)), 5, time.Minute)
	}
	if !selfhost.IsStorageFull(failure) {
		t.Fatalf("the capped database failed with %v, not a full disk", failure)
	}
}

func TestAFullDatabaseIsReportedForFifteenMinutesAfterTheLastFailure(t *testing.T) {
	clock := &steppedClock{now: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	store := openFullDiskStore(t, filepath.Join(t.TempDir(), "sesame.db"), clock)
	ctx := t.Context()
	if systemOf(t, store).StorageFullOnWrite {
		t.Fatal("a fresh store reported a full disk")
	}
	capDatabase(t, store)
	fillUntilFull(t, store, "fictional")
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the full disk write was not reported")
	}
	if err := store.write(ctx, func(*sql.Tx) error { return errors.New("fictional unrelated failure") }); err == nil {
		t.Fatal("the failing write succeeded")
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("an unrelated failure cleared the full disk report")
	}

	uncapDatabase(t, store)
	if _, err := store.RateLimit(ctx, "fictional-after-space-was-freed", 5, time.Minute); err != nil {
		t.Fatal(err)
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("a successful write cleared the report before fifteen minutes had passed")
	}
	clock.now = clock.now.Add(15*time.Minute - time.Second)
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the report cleared before fifteen minutes had passed")
	}
	clock.now = clock.now.Add(time.Second)
	if systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the report did not clear fifteen minutes after the last failure")
	}
}

func TestASmallWriteBetweenFailingLargeWritesKeepsTheReport(t *testing.T) {
	clock := &steppedClock{now: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	store := openFullDiskStore(t, filepath.Join(t.TempDir(), "sesame.db"), clock)
	ctx := t.Context()
	existing := "fictional-heartbeat-row"
	if _, err := store.RateLimit(ctx, existing, 1000, time.Minute); err != nil {
		t.Fatal(err)
	}
	capDatabase(t, store)
	fillUntilFull(t, store, "fictional-upload-one")

	clock.now = clock.now.Add(10 * time.Minute)
	if _, err := store.RateLimit(ctx, existing, 1000, time.Minute); err != nil {
		t.Fatalf("the small update of an existing row failed: %v", err)
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("a small successful write cleared the report")
	}
	fillUntilFull(t, store, "fictional-upload-two")

	clock.now = clock.now.Add(10 * time.Minute)
	if _, err := store.RateLimit(ctx, existing, 1000, time.Minute); err != nil {
		t.Fatalf("the small update of an existing row failed: %v", err)
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the report did not count from the latest failure")
	}
	clock.now = clock.now.Add(5 * time.Minute)
	if systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the report did not clear fifteen minutes after the latest failure")
	}
}

func TestSyncStorageNamesAFullDisk(t *testing.T) {
	clock := &steppedClock{now: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	store := openFullDiskStore(t, filepath.Join(t.TempDir(), "sesame.db"), clock)
	ctx := t.Context()
	storage := store.SyncStorage()

	err := storage.Update(ctx, func(syncsvc.Tx) error { return fmt.Errorf("store header: %w", storetest.NoSpaceError()) })
	if !errors.Is(err, syncsvc.ErrStorageFull) || !selfhost.IsStorageFull(err) {
		t.Fatalf("update = %v", err)
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the full disk Sync write was not reported")
	}
	err = storage.Update(ctx, func(syncsvc.Tx) error { return storetest.SQLiteFullError(t) })
	if !errors.Is(err, syncsvc.ErrStorageFull) {
		t.Fatalf("update with SQLITE_FULL = %v", err)
	}
	err = storage.View(ctx, func(syncsvc.Tx) error { return storetest.NoSpaceError() })
	if !errors.Is(err, syncsvc.ErrStorageFull) {
		t.Fatalf("view = %v", err)
	}
	other := errors.New("fictional unrelated failure")
	err = storage.Update(ctx, func(syncsvc.Tx) error { return other })
	if !errors.Is(err, other) || errors.Is(err, syncsvc.ErrStorageFull) {
		t.Fatalf("unrelated update = %v", err)
	}
	if err := storage.Update(ctx, func(syncsvc.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !systemOf(t, store).StorageFullOnWrite {
		t.Fatal("a successful Sync write cleared the report before fifteen minutes had passed")
	}
	clock.now = clock.now.Add(15 * time.Minute)
	if systemOf(t, store).StorageFullOnWrite {
		t.Fatal("the Sync report did not clear fifteen minutes after the last failure")
	}
}

func TestAFailedBackupRecordsAFullDiskAsItsCause(t *testing.T) {
	clock := &steppedClock{now: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), "sesame.db")
	store := openFullDiskStore(t, path, clock)
	ctx := t.Context()

	store.RecordBackupFailure(fmt.Errorf("database snapshot failed: %w", storetest.NoSpaceError()))
	if !systemOf(t, store).StorageFullOnBackup {
		t.Fatal("the full disk backup failure was not recorded")
	}
	store.RecordBackupFailure(errors.New("fictional unrelated backup failure"))
	if systemOf(t, store).StorageFullOnBackup {
		t.Fatal("a backup that failed for another reason still names a full disk")
	}
	store.RecordBackupFailure(storetest.SQLiteFullError(t))
	if !systemOf(t, store).StorageFullOnBackup {
		t.Fatal("a SQLITE_FULL backup failure was not recorded")
	}
	clock.now = clock.now.Add(time.Minute)
	if err := store.RecordBackup(ctx, clock.now); err != nil {
		t.Fatal(err)
	}
	if systemOf(t, store).StorageFullOnBackup {
		t.Fatal("a successful backup did not clear the cause")
	}

	store.RecordBackupFailure(storetest.NoSpaceError())
	clock.now = clock.now.Add(time.Minute)
	other := openFullDiskStore(t, path, clock)
	if err := other.RecordBackup(ctx, clock.now); err != nil {
		t.Fatal(err)
	}
	if systemOf(t, store).StorageFullOnBackup {
		t.Fatal("a newer backup made by another process did not clear the cause")
	}
}
