package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	DiagnosticsRetention          = 30 * 24 * time.Hour
	AnonymousDiagnosticsRetention = 7 * 24 * time.Hour
	DiagnosticsTiedByDesktop      = "desktop"
	DiagnosticsTiedBySession      = "session"
	DiagnosticsTiedByNone         = "none"
	diagnosticsReportCodeSymbols  = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	diagnosticsReportCodeTries    = 5

	MaxStoredAnonymousDiagnosticsReports       = 1000
	anonymousDiagnosticsRetryCeiling           = time.Hour
	anonymousDiagnosticsLockID           int64 = 0x5345534147444E
)

type DiagnosticsEvent struct {
	Timestamp int64   `json:"timestamp"`
	Session   string  `json:"session"`
	Operation string  `json:"operation"`
	Code      string  `json:"code"`
	Level     string  `json:"level"`
	CrashSite *uint64 `json:"crashSite,omitempty"`
}

type DiagnosticsReport struct {
	AccountID    string
	DeviceID     string
	TiedBy       string
	AppVersion   string
	Platform     string
	SyncState    string
	DroppedLines int64
	Events       []DiagnosticsEvent
}

type DiagnosticsReceipt struct {
	Code      string
	ExpiresAt time.Time
}

type DiagnosticsReportStore interface {
	CreateDiagnosticsReport(context.Context, DiagnosticsReport) (DiagnosticsReceipt, error)
}

var _ DiagnosticsReportStore = (*PostgresStore)(nil)

var errDiagnosticsReportCodeTaken = errors.New("diagnostics report code collided repeatedly")

type DiagnosticsCeilingError struct {
	RetryAfter time.Duration
}

func (e DiagnosticsCeilingError) Error() string {
	return "the server holds the most anonymous diagnostics reports it keeps"
}

func newDiagnosticsReportCode() (string, error) {
	random := make([]byte, 10)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	code := []byte("SD-XXXXX-XXXXX")
	positions := []int{3, 4, 5, 6, 7, 9, 10, 11, 12, 13}
	for index, position := range positions {
		code[position] = diagnosticsReportCodeSymbols[random[index]&31]
	}
	return string(code), nil
}

func (s *PostgresStore) CreateDiagnosticsReport(ctx context.Context, report DiagnosticsReport) (DiagnosticsReceipt, error) {
	events := report.Events
	if events == nil {
		events = []DiagnosticsEvent{}
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		return DiagnosticsReceipt{}, err
	}
	var account, device, syncState any
	if report.AccountID != "" {
		account = report.AccountID
	}
	if report.DeviceID != "" {
		device = report.DeviceID
	}
	if report.SyncState != "" {
		syncState = report.SyncState
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DiagnosticsReceipt{}, err
	}
	defer tx.Rollback()
	retention := DiagnosticsRetention
	if report.AccountID == "" {
		retention = AnonymousDiagnosticsRetention
		if err := anonymousDiagnosticsRoom(ctx, tx); err != nil {
			return DiagnosticsReceipt{}, err
		}
	}
	for range diagnosticsReportCodeTries {
		id, err := newID()
		if err != nil {
			return DiagnosticsReceipt{}, err
		}
		code, err := newDiagnosticsReportCode()
		if err != nil {
			return DiagnosticsReceipt{}, err
		}
		var expiresAt time.Time
		err = tx.QueryRowContext(ctx, `
			INSERT INTO sesame_diagnostics_reports
				(id, report_code, account_id, device_id, tied_by, app_version, platform, sync_state, dropped_lines, events, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW(), NOW() + make_interval(secs => $11))
			ON CONFLICT (report_code) DO NOTHING
			RETURNING expires_at
		`, id, code, account, device, report.TiedBy, report.AppVersion, report.Platform, syncState, report.DroppedLines, encoded,
			retention.Seconds()).Scan(&expiresAt)
		if err == nil {
			if err := tx.Commit(); err != nil {
				return DiagnosticsReceipt{}, err
			}
			return DiagnosticsReceipt{Code: code, ExpiresAt: expiresAt.UTC()}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return DiagnosticsReceipt{}, err
		}
	}
	return DiagnosticsReceipt{}, errDiagnosticsReportCodeTaken
}

func anonymousDiagnosticsRoom(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, anonymousDiagnosticsLockID); err != nil {
		return err
	}
	var stored int
	var untilOldest sql.NullFloat64
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*), EXTRACT(EPOCH FROM MIN(expires_at) - NOW())
		FROM sesame_diagnostics_reports
		WHERE account_id IS NULL AND expires_at > NOW()
	`).Scan(&stored, &untilOldest); err != nil {
		return err
	}
	if stored < MaxStoredAnonymousDiagnosticsReports {
		return nil
	}
	retryAfter := anonymousDiagnosticsRetryCeiling
	if untilOldest.Valid {
		retryAfter = min(retryAfter, time.Duration(untilOldest.Float64*float64(time.Second)))
	}
	return DiagnosticsCeilingError{RetryAfter: max(retryAfter, time.Second)}
}

func (s *PostgresStore) PurgeExpiredDiagnosticsReports(ctx context.Context, now time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM sesame_diagnostics_reports WHERE expires_at <= $1`, now.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
