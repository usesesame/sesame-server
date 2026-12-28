package mailhealth

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

const (
	MaxBodyBytes = 4096
	FreshFor     = 90 * time.Second
	KeepHours    = 30 * 24 * time.Hour

	maxAge   = time.Minute
	maxAhead = 5 * time.Second

	overdueLimitSeconds   = 30 * 60
	diskLimitPercent      = 85
	backupLimitSeconds    = 26 * 60 * 60
	certificateLimitDays  = 14
	largestCount          = 1<<53 - 1
	largestAgeSeconds     = 10 * 365 * 24 * 60 * 60
	largestCertificateAge = 10 * 365
)

var (
	ErrInvalid = errors.New("the mail health reading is invalid")
	ErrStale   = errors.New("the mail health reading is not newer than the last one")
)

type Measurements struct {
	Queued                  *int64 `json:"queued,omitempty"`
	OverdueSeconds          *int64 `json:"overdueSeconds,omitempty"`
	MailboxBytes            *int64 `json:"mailboxBytes,omitempty"`
	DiskUsedBytes           *int64 `json:"diskUsedBytes,omitempty"`
	DiskTotalBytes          *int64 `json:"diskTotalBytes,omitempty"`
	BackupAgeSeconds        *int64 `json:"backupAgeSeconds,omitempty"`
	OffsiteBackupAgeSeconds *int64 `json:"offsiteBackupAgeSeconds,omitempty"`
	CertificateDaysLeft     *int64 `json:"certificateDaysLeft,omitempty"`
}

type Reading struct {
	SampledAt time.Time
	Measurements
}

type Problem string

const (
	ProblemSilent      Problem = "silent"
	ProblemIncomplete  Problem = "incomplete"
	ProblemOverdue     Problem = "overdue"
	ProblemDisk        Problem = "disk"
	ProblemBackup      Problem = "backup"
	ProblemCertificate Problem = "certificate"
)

type Current struct {
	SampledAt  time.Time `json:"sampledAt"`
	FreshForMS int64     `json:"freshForMs"`
	Problems   []Problem `json:"problems"`
	Measurements
}

type Hour struct {
	Hour               time.Time `json:"hour"`
	Readings           int       `json:"readings"`
	QueuedPeak         *int64    `json:"queuedPeak,omitempty"`
	OverdueSecondsPeak *int64    `json:"overdueSecondsPeak,omitempty"`
	MailboxBytes       *int64    `json:"mailboxBytes,omitempty"`
	DiskFreeBytesMin   *int64    `json:"diskFreeBytesMin,omitempty"`
}

type Deletions struct {
	Waiting          int    `json:"waiting"`
	OldestAgeSeconds *int64 `json:"oldestAgeSeconds,omitempty"`
}

type Report struct {
	Current   *Current  `json:"current"`
	Deletions Deletions `json:"deletions"`
	Hours     []Hour    `json:"hours"`
}

func Parse(body []byte, now time.Time) (Reading, error) {
	var input struct {
		SampledAt int64 `json:"sampledAt"`
		Measurements
	}
	if len(body) > MaxBodyBytes || json.Unmarshal(body, &input, json.RejectUnknownMembers(true)) != nil || input.SampledAt <= 0 || input.SampledAt > largestCount {
		return Reading{}, ErrInvalid
	}
	var fields map[string]jsontext.Value
	if json.Unmarshal(body, &fields) != nil {
		return Reading{}, ErrInvalid
	}
	for _, value := range fields {
		if value.Kind() == 'n' {
			return Reading{}, ErrInvalid
		}
	}
	reading := Reading{SampledAt: time.Unix(input.SampledAt, 0).UTC(), Measurements: input.Measurements}
	if !reading.plausible() {
		return Reading{}, ErrInvalid
	}
	if reading.SampledAt.Before(now.Add(-maxAge)) || reading.SampledAt.After(now.Add(maxAhead)) {
		return Reading{}, ErrStale
	}
	return reading, nil
}

func (m Measurements) plausible() bool {
	measured := 0
	for _, field := range []struct {
		value   *int64
		largest int64
	}{
		{m.Queued, largestCount}, {m.OverdueSeconds, largestAgeSeconds}, {m.MailboxBytes, largestCount},
		{m.DiskUsedBytes, largestCount}, {m.DiskTotalBytes, largestCount},
		{m.BackupAgeSeconds, largestAgeSeconds}, {m.OffsiteBackupAgeSeconds, largestAgeSeconds},
		{m.CertificateDaysLeft, largestCertificateAge},
	} {
		if field.value == nil {
			continue
		}
		if *field.value < 0 || *field.value > field.largest {
			return false
		}
		measured++
	}
	if measured == 0 || (m.DiskUsedBytes == nil) != (m.DiskTotalBytes == nil) {
		return false
	}
	if m.DiskTotalBytes != nil && (*m.DiskTotalBytes == 0 || *m.DiskUsedBytes > *m.DiskTotalBytes) {
		return false
	}
	return m.Queued == nil || m.OverdueSeconds == nil || *m.Queued > 0 || *m.OverdueSeconds == 0
}

func (m Measurements) problems() []Problem {
	problems := []Problem{}
	if m.OverdueSeconds != nil && *m.OverdueSeconds >= overdueLimitSeconds {
		problems = append(problems, ProblemOverdue)
	}
	if m.DiskTotalBytes != nil && *m.DiskUsedBytes*100 >= *m.DiskTotalBytes*diskLimitPercent {
		problems = append(problems, ProblemDisk)
	}
	if m.BackupAgeSeconds != nil && *m.BackupAgeSeconds > backupLimitSeconds {
		problems = append(problems, ProblemBackup)
	}
	if m.CertificateDaysLeft != nil && *m.CertificateDaysLeft < certificateLimitDays {
		problems = append(problems, ProblemCertificate)
	}
	if m.Queued == nil || m.OverdueSeconds == nil || m.MailboxBytes == nil || m.DiskTotalBytes == nil || m.BackupAgeSeconds == nil || m.CertificateDaysLeft == nil {
		problems = append(problems, ProblemIncomplete)
	}
	return problems
}

func currentAt(reading Reading, now time.Time) *Current {
	remaining := reading.SampledAt.Add(FreshFor).Sub(now)
	if remaining <= 0 {
		return &Current{SampledAt: reading.SampledAt, Problems: []Problem{ProblemSilent}}
	}
	return &Current{
		SampledAt:    reading.SampledAt,
		FreshForMS:   (remaining + time.Millisecond - 1).Milliseconds(),
		Problems:     reading.problems(),
		Measurements: reading.Measurements,
	}
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) Record(ctx context.Context, reading Reading) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record mail health: %w", err)
	}
	defer tx.Rollback()
	m := reading.Measurements
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_health_latest AS latest (
			sampled_at, queued, overdue_seconds, mailbox_bytes, disk_used_bytes, disk_total_bytes,
			backup_age_seconds, offsite_backup_age_seconds, certificate_days_left
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (single) DO UPDATE SET
			sampled_at = EXCLUDED.sampled_at, queued = EXCLUDED.queued, overdue_seconds = EXCLUDED.overdue_seconds,
			mailbox_bytes = EXCLUDED.mailbox_bytes, disk_used_bytes = EXCLUDED.disk_used_bytes,
			disk_total_bytes = EXCLUDED.disk_total_bytes, backup_age_seconds = EXCLUDED.backup_age_seconds,
			offsite_backup_age_seconds = EXCLUDED.offsite_backup_age_seconds,
			certificate_days_left = EXCLUDED.certificate_days_left
		WHERE latest.sampled_at < EXCLUDED.sampled_at
	`, reading.SampledAt, m.Queued, m.OverdueSeconds, m.MailboxBytes, m.DiskUsedBytes, m.DiskTotalBytes,
		m.BackupAgeSeconds, m.OffsiteBackupAgeSeconds, m.CertificateDaysLeft)
	if err != nil {
		return fmt.Errorf("record the latest mail health: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("record the latest mail health: %w", err)
	} else if changed == 0 {
		return ErrStale
	}
	var free *int64
	if m.DiskTotalBytes != nil {
		left := *m.DiskTotalBytes - *m.DiskUsedBytes
		free = &left
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_health_hours AS kept (hour, readings, queued_peak, overdue_seconds_peak, mailbox_bytes_last, disk_free_bytes_min)
		VALUES ($1, 1, $2, $3, $4, $5)
		ON CONFLICT (hour) DO UPDATE SET
			readings = kept.readings + 1,
			queued_peak = GREATEST(kept.queued_peak, EXCLUDED.queued_peak),
			overdue_seconds_peak = GREATEST(kept.overdue_seconds_peak, EXCLUDED.overdue_seconds_peak),
			mailbox_bytes_last = COALESCE(EXCLUDED.mailbox_bytes_last, kept.mailbox_bytes_last),
			disk_free_bytes_min = LEAST(kept.disk_free_bytes_min, EXCLUDED.disk_free_bytes_min)
	`, reading.SampledAt.Truncate(time.Hour), m.Queued, m.OverdueSeconds, m.MailboxBytes, free); err != nil {
		return fmt.Errorf("record the mail health hour: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record mail health: %w", err)
	}
	return nil
}

func (s *Store) Report(ctx context.Context, now time.Time) (Report, error) {
	report := Report{Hours: []Hour{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Report{}, fmt.Errorf("read mail health: %w", err)
	}
	defer tx.Rollback()
	var latest Reading
	m := &latest.Measurements
	err = tx.QueryRowContext(ctx, `
		SELECT sampled_at, queued, overdue_seconds, mailbox_bytes, disk_used_bytes, disk_total_bytes,
			backup_age_seconds, offsite_backup_age_seconds, certificate_days_left
		FROM sesame_mail_health_latest
	`).Scan(&latest.SampledAt, &m.Queued, &m.OverdueSeconds, &m.MailboxBytes, &m.DiskUsedBytes, &m.DiskTotalBytes,
		&m.BackupAgeSeconds, &m.OffsiteBackupAgeSeconds, &m.CertificateDaysLeft)
	switch {
	case err == nil:
		latest.SampledAt = latest.SampledAt.UTC()
		report.Current = currentAt(latest, now)
	case !errors.Is(err, sql.ErrNoRows):
		return Report{}, fmt.Errorf("read the latest mail health: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*), GREATEST(0, EXTRACT(EPOCH FROM $1::timestamptz - MIN(deleted_at)))::bigint
		FROM sesame_mail_deletions
	`, now).Scan(&report.Deletions.Waiting, &report.Deletions.OldestAgeSeconds); err != nil {
		return Report{}, fmt.Errorf("count waiting mail deletions: %w", err)
	}
	if report.Deletions.Waiting == 0 {
		report.Deletions.OldestAgeSeconds = nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT hour, readings, queued_peak, overdue_seconds_peak, mailbox_bytes_last, disk_free_bytes_min
		FROM sesame_mail_health_hours
		WHERE hour > $1 AND hour <= $2
		ORDER BY hour
	`, now.Add(-KeepHours), now.UTC().Truncate(time.Hour))
	if err != nil {
		return Report{}, fmt.Errorf("read mail health hours: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var hour Hour
		if err := rows.Scan(&hour.Hour, &hour.Readings, &hour.QueuedPeak, &hour.OverdueSecondsPeak, &hour.MailboxBytes, &hour.DiskFreeBytesMin); err != nil {
			return Report{}, fmt.Errorf("read a mail health hour: %w", err)
		}
		hour.Hour = hour.Hour.UTC()
		report.Hours = append(report.Hours, hour)
	}
	if err := rows.Err(); err != nil {
		return Report{}, fmt.Errorf("read mail health hours: %w", err)
	}
	return report, nil
}
