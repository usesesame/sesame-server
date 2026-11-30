package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type sample struct {
	At           time.Time `json:"at"`
	Active       int       `json:"active"`
	LockWaits    int       `json:"lockWaits"`
	Connections  int       `json:"connections"`
	XactRollback int64     `json:"xactRollback"`
	Deadlocks    int64     `json:"deadlocks"`
}

const sampleQuery = `
SELECT
	(SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND pid <> pg_backend_pid()),
	(SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'),
	(SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()),
	xact_rollback, deadlocks
FROM pg_stat_database WHERE datname = current_database()`

func main() {
	if err := run(os.Getenv("DATABASE_URL")); err != nil {
		fmt.Fprintln(os.Stderr, "pgsample:", err)
		os.Exit(1)
	}
}

func run(databaseURL string) error {
	if databaseURL == "" {
		return fmt.Errorf("DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	encoder := json.NewEncoder(os.Stdout)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var current sample
		queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := db.QueryRowContext(queryCtx, sampleQuery).Scan(&current.Active, &current.LockWaits, &current.Connections, &current.XactRollback, &current.Deadlocks)
		cancel()
		if err == nil {
			current.At = time.Now().UTC()
			if err := encoder.Encode(current); err != nil {
				return err
			}
		} else if ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "pgsample: sample failed:", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
