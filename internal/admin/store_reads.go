package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"time"

	"usesesame.app/backend/internal/accounts"
)

var searchAuditWindow = time.Minute

var diagnosticsReportCodePattern = regexp.MustCompile(`^SD-[0-9A-HJKMNP-TV-Z]{5}-[0-9A-HJKMNP-TV-Z]{5}$`)

type DiagnosticsEventView struct {
	Timestamp int64  `json:"timestamp"`
	Session   string `json:"session"`
	Operation string `json:"operation"`
	Code      string `json:"code"`
	Level     string `json:"level"`
	CrashSite string `json:"crashSite,omitempty"`
}

type DiagnosticsReportView struct {
	ReportCode   string                 `json:"reportCode"`
	TiedBy       string                 `json:"tiedBy"`
	AccountID    string                 `json:"accountId,omitempty"`
	AccountEmail string                 `json:"accountEmail,omitempty"`
	DeviceID     string                 `json:"deviceId,omitempty"`
	AppVersion   string                 `json:"appVersion"`
	Platform     string                 `json:"platform"`
	SyncState    string                 `json:"syncState,omitempty"`
	DroppedLines int64                  `json:"droppedLines"`
	Events       []DiagnosticsEventView `json:"events"`
	CreatedAt    time.Time              `json:"createdAt"`
	ExpiresAt    time.Time              `json:"expiresAt"`
}

func ValidDiagnosticsReportCode(code string) bool {
	return diagnosticsReportCodePattern.MatchString(code)
}

func (s *Store) recordRead(ctx context.Context, actor Account, action, targetType, targetID, ipHash string) error {
	return s.mutate(ctx, actor, action, targetType, targetID, ipHash, map[string]any{}, func(*sql.Tx) error { return nil })
}

func (s *Store) ReadUser(ctx context.Context, actor Account, accountID, ipHash string) (UserDetail, error) {
	user, err := s.User(ctx, accountID)
	if err != nil {
		return UserDetail{}, err
	}
	if err := s.recordRead(ctx, actor, "user.read", "account", user.ID, ipHash); err != nil {
		return UserDetail{}, err
	}
	return user, nil
}

func (s *Store) recordSearch(ctx context.Context, actor Account, action, targetType string, detail map[string]any, ipHash string) error {
	encoded, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "sesame-admin-search:"+actor.ID+":"+action); err != nil {
		return err
	}
	var recent bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_admin_audit_log
			WHERE admin_id = $1 AND action = $2 AND detail = $3::jsonb AND created_at > NOW() - make_interval(secs => $4)
		)`, actor.ID, action, encoded, searchAuditWindow.Seconds()).Scan(&recent); err != nil {
		return err
	}
	if !recent {
		if err := insertAudit(ctx, tx, actor, action, targetType, "", detail, ipHash); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SearchUsers(ctx context.Context, actor Account, query, termKey string, page, size int, ipHash string) ([]UserSummary, int, error) {
	users, total, err := s.Users(ctx, query, page, size)
	if err != nil {
		return nil, 0, err
	}
	detail := map[string]any{"page": page, "size": size}
	if query == "" {
		err = s.mutate(ctx, actor, "user.list", "account", "", ipHash, detail, func(*sql.Tx) error { return nil })
	} else {
		detail["termKey"] = termKey
		err = s.recordSearch(ctx, actor, "user.search", "account", detail, ipHash)
	}
	if err != nil {
		return nil, 0, err
	}
	return users, total, nil
}

func (s *Store) SearchTickets(ctx context.Context, actor Account, filter TicketListFilter, termKey string, page, size int, ipHash string) ([]TicketSummary, int, error) {
	tickets, total, err := s.Tickets(ctx, filter, page, size)
	if err != nil {
		return nil, 0, err
	}
	detail := map[string]any{
		"status": filter.Status, "priority": filter.Priority, "category": filter.Category, "assigned": filter.Assigned,
		"page": page, "size": size,
	}
	if filter.Query == "" {
		err = s.mutate(ctx, actor, "ticket.list", "ticket", "", ipHash, detail, func(*sql.Tx) error { return nil })
	} else {
		detail["termKey"] = termKey
		err = s.recordSearch(ctx, actor, "ticket.search", "ticket", detail, ipHash)
	}
	if err != nil {
		return nil, 0, err
	}
	return tickets, total, nil
}

func (s *Store) ReadTicket(ctx context.Context, actor Account, ticketID, ipHash string) (TicketDetail, error) {
	ticket, err := s.Ticket(ctx, ticketID)
	if err != nil {
		return TicketDetail{}, err
	}
	if err := s.recordRead(ctx, actor, "ticket.read", "ticket", ticket.ID, ipHash); err != nil {
		return TicketDetail{}, err
	}
	return ticket, nil
}

func (s *Store) ReadDiagnosticsReport(ctx context.Context, actor Account, code, ipHash string) (DiagnosticsReportView, error) {
	if !ValidDiagnosticsReportCode(code) {
		return DiagnosticsReportView{}, ErrNotFound
	}
	var view DiagnosticsReportView
	var events string
	err := s.db.QueryRowContext(ctx, `
		SELECT report.report_code, report.tied_by, COALESCE(report.account_id, ''), COALESCE(account.email, ''),
		       COALESCE(report.device_id, ''), report.app_version, report.platform, COALESCE(report.sync_state, ''),
		       report.dropped_lines, report.events::text, report.created_at, report.expires_at
		FROM sesame_diagnostics_reports report
		LEFT JOIN sesame_accounts account ON account.id = report.account_id
		WHERE report.report_code = $1 AND report.expires_at > NOW()
	`, code).Scan(&view.ReportCode, &view.TiedBy, &view.AccountID, &view.AccountEmail, &view.DeviceID, &view.AppVersion,
		&view.Platform, &view.SyncState, &view.DroppedLines, &events, &view.CreatedAt, &view.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DiagnosticsReportView{}, ErrNotFound
	}
	if err != nil {
		return DiagnosticsReportView{}, err
	}
	var stored []accounts.DiagnosticsEvent
	if err := json.Unmarshal([]byte(events), &stored); err != nil {
		return DiagnosticsReportView{}, err
	}
	view.Events = make([]DiagnosticsEventView, 0, len(stored))
	for _, event := range stored {
		shown := DiagnosticsEventView{Timestamp: event.Timestamp, Session: event.Session, Operation: event.Operation, Code: event.Code, Level: event.Level}
		if event.CrashSite != nil {
			shown.CrashSite = strconv.FormatUint(*event.CrashSite, 10)
		}
		view.Events = append(view.Events, shown)
	}
	if err := s.recordRead(ctx, actor, "diagnostics.read", "diagnostics", view.ReportCode, ipHash); err != nil {
		return DiagnosticsReportView{}, err
	}
	return view, nil
}
