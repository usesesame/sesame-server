package storetest

import (
	"bytes"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	_ "modernc.org/sqlite"
)

func SQLiteFullError(t testing.TB) error {
	t.Helper()
	location := url.URL{Path: filepath.Join(t.TempDir(), "full.db")}
	db, err := sql.Open("sqlite", "file:"+location.EscapedPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE filler (data BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA max_page_count = 8`); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 64; attempt++ {
		if _, err := db.Exec(`INSERT INTO filler (data) VALUES (?)`, bytes.Repeat([]byte{0x5a}, 4096)); err != nil {
			return err
		}
	}
	t.Fatal("the capped database never reported that it was full")
	return nil
}

func NoSpaceError() error {
	return &os.PathError{Op: "write", Path: "/srv/sesame-fictional/data/sesame.db-wal", Err: syscall.ENOSPC}
}
