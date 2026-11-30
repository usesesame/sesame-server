package selfhost_test

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"usesesame.app/backend/internal/selfhost"
	"usesesame.app/backend/internal/selfhost/storetest"
)

func TestStorageFullRecognisesTheDriverAndTheOperatingSystem(t *testing.T) {
	driverFull := storetest.SQLiteFullError(t)
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "sqlite full", err: driverFull, want: true},
		{name: "wrapped sqlite full", err: fmt.Errorf("sqlitestore: create member: %w", driverFull), want: true},
		{name: "no space", err: storetest.NoSpaceError(), want: true},
		{name: "wrapped no space", err: fmt.Errorf("backup failed: %w", fmt.Errorf("copy: %w", storetest.NoSpaceError())), want: true},
		{name: "joined no space", err: errors.Join(errors.New("first"), storetest.NoSpaceError()), want: true},
		{name: "input output error", err: fmt.Errorf("write: %w", syscall.EIO), want: false},
		{name: "text that mentions a full disk", err: errors.New("database or disk is full"), want: false},
		{name: "conflict", err: selfhost.ErrConflict, want: false},
		{name: "nil", err: nil, want: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := selfhost.IsStorageFull(testCase.err); got != testCase.want {
				t.Fatalf("IsStorageFull(%v) = %v, want %v", testCase.err, got, testCase.want)
			}
		})
	}
}
