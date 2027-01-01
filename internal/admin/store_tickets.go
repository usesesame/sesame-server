package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/support"
)

const notClosedTicketCondition = "status IN ('open', 'in_progress', 'waiting')"

const pastFirstReplyDeadline = "first_response_at IS NULL AND created_at < NOW() - INTERVAL '24 hours'"
const activeQueueOrder = `CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END, t.updated_at DESC, t.id`

const unreadableSubject = "This subject cannot be read"

func (s *Store) Tickets(ctx context.Context, filter TicketListFilter, page, size int) ([]TicketSummary, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 25
	}
	conditions := []string{"TRUE"}
	args := make([]any, 0, 5)
	if filter.Status == TicketStatusFilterOverdue {
		conditions = append(conditions, notClosedTicketCondition, pastFirstReplyDeadline)
	} else if filter.Status == TicketStatusFilterNotClosed {
		conditions = append(conditions, "t."+notClosedTicketCondition)
	} else if filter.Status != "" {
		args = append(args, filter.Status)
		conditions = append(conditions, fmt.Sprintf("t.status = $%d", len(args)))
	}
	if filter.Priority != "" {
		args = append(args, filter.Priority)
		conditions = append(conditions, fmt.Sprintf("t.priority = $%d", len(args)))
	}
	if filter.Category != "" {
		args = append(args, filter.Category)
		conditions = append(conditions, fmt.Sprintf("t.category = $%d", len(args)))
	}
	if filter.Assigned == "unassigned" {
		conditions = append(conditions, "t.assigned_admin_id IS NULL")
	} else if filter.Assigned != "" {
		args = append(args, filter.Assigned)
		conditions = append(conditions, fmt.Sprintf("t.assigned_admin_id = $%d", len(args)))
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	if filter.Query != "" {
		matches, err := s.ticketsWithWords(ctx, tx, filter.Query, strings.Join(conditions, " AND "), args)
		if err != nil {
			return nil, 0, err
		}
		args = append(args, "%"+filter.Query+"%", matches)
		conditions = append(conditions, fmt.Sprintf("(t.id = ANY($%d) OR EXISTS (SELECT 1 FROM sesame_accounts a WHERE a.id = t.account_id AND a.username ILIKE $%d))", len(args), len(args)-1))
	}
	where := strings.Join(conditions, " AND ")
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sesame_support_requests t WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, size, (page-1)*size)
	query := fmt.Sprintf(`
		SELECT t.id, t.email, t.subject, t.text_encrypted, t.status, t.priority, t.category, t.app_version, t.diagnostic_code, t.browser_integration, t.request_id,
		       t.assigned_admin_id, t.created_at, t.updated_at, t.first_response_at, t.closed_at, NOW(),
		       (SELECT COUNT(*) FROM sesame_support_messages m WHERE m.ticket_id = t.id),
		       COALESCE((SELECT a.username FROM sesame_accounts a WHERE a.id = t.account_id), '')
		FROM sesame_support_requests t
		WHERE %s
		ORDER BY `+activeQueueOrder+`
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args))
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	tickets := []TicketSummary{}
	for rows.Next() {
		var t TicketSummary
		var encrypted bool
		var now time.Time
		var assigned sql.NullString
		var firstResponse, closedAt sql.NullTime
		if err := rows.Scan(&t.ID, s.text.ReadAddress(&t.Email), &t.Subject, &encrypted, &t.Status, &t.Priority, &t.Category, &t.AppVersion, &t.DiagnosticCode, &t.BrowserIntegration, &t.RequestID, &assigned, &t.CreatedAt, &t.UpdatedAt, &firstResponse, &closedAt, &now, &t.MessageCount, &t.AccountUsername); err != nil {
			return nil, 0, err
		}
		if t.Subject, err = s.text.Open(encrypted, accounts.TicketSubjectText, t.ID, t.Subject); err != nil {
			t.Subject = unreadableSubject
		}
		if assigned.Valid {
			id := assigned.String
			t.AssignedAdminID = &id
		}
		if firstResponse.Valid {
			fr := firstResponse.Time
			t.FirstResponseAt = &fr
		}
		if closedAt.Valid {
			cl := closedAt.Time
			t.ClosedAt = &cl
		}
		t.setFirstReplyDeadline(now)
		if filter == (TicketListFilter{Status: TicketStatusFilterNotClosed}) {
			t.QueuePosition = (page-1)*size + len(tickets) + 1
		}
		tickets = append(tickets, t)
	}
	return tickets, total, rows.Err()
}

func containsFold(text, words string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(words))
}

func (s *Store) ticketsWithWords(ctx context.Context, tx *sql.Tx, words, where string, args []any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT t.id, t.email, t.subject, t.text_encrypted FROM sesame_support_requests t WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := []string{}
	for rows.Next() {
		var id, email, subject string
		var encrypted bool
		if err := rows.Scan(&id, s.text.ReadAddress(&email), &subject, &encrypted); err != nil {
			return nil, err
		}
		if subject, err = s.text.Open(encrypted, accounts.TicketSubjectText, id, subject); err != nil {
			subject = ""
		}
		if containsFold(email, words) || containsFold(subject, words) {
			matches = append(matches, id)
		}
	}
	return matches, rows.Err()
}

func (t *TicketSummary) setFirstReplyDeadline(now time.Time) {
	t.SLADueAt = t.CreatedAt.Add(24 * time.Hour)
	t.FirstResponseLate = t.FirstResponseAt != nil && t.FirstResponseAt.After(t.SLADueAt)
	t.SLABreached = t.FirstResponseAt == nil && now.After(t.SLADueAt) && t.Status != TicketClosed
}

func (s *Store) Ticket(ctx context.Context, ticketID string) (TicketDetail, error) {
	var d TicketDetail
	var now time.Time
	var accountID, assigned, abuseOutcome sql.NullString
	var encrypted bool
	var firstResponse, closedAt, abuseDecidedAt, abuseReleasedAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT request.id, request.email, request.subject, request.text_encrypted, request.status, request.priority, request.category, request.app_version,
		       request.diagnostic_code, request.browser_integration, request.request_id,
		       request.account_id, request.assigned_admin_id, request.created_at, request.updated_at, request.first_response_at, request.closed_at, NOW(),
		       COALESCE((SELECT position FROM (
		         SELECT t.id, ROW_NUMBER() OVER (ORDER BY `+activeQueueOrder+`) AS position
		         FROM sesame_support_requests t WHERE `+notClosedTicketCondition+`
		       ) queue WHERE queue.id = request.id), 0),
		       COALESCE(report.report_code, ''), request.abuse_decision_outcome, request.abuse_decided_at, request.abuse_released_at,
		       COALESCE(account.username, '')
		FROM sesame_support_requests request
		LEFT JOIN sesame_diagnostics_reports report ON report.id = request.diagnostic_report_id AND report.expires_at > NOW()
		LEFT JOIN sesame_accounts account ON account.id = request.account_id
		WHERE request.id = $1
	`, ticketID).Scan(&d.ID, s.text.ReadAddress(&d.Email), &d.Subject, &encrypted, &d.Status, &d.Priority, &d.Category, &d.AppVersion, &d.DiagnosticCode, &d.BrowserIntegration, &d.RequestID, &accountID, &assigned, &d.CreatedAt, &d.UpdatedAt, &firstResponse, &closedAt, &now, &d.QueuePosition, &d.DiagnosticReportCode, &abuseOutcome, &abuseDecidedAt, &abuseReleasedAt, &d.AccountUsername)
	if errors.Is(err, sql.ErrNoRows) {
		return TicketDetail{}, ErrNotFound
	}
	if err != nil {
		return TicketDetail{}, err
	}
	if d.Subject, err = s.text.Open(encrypted, accounts.TicketSubjectText, d.ID, d.Subject); err != nil {
		return TicketDetail{}, err
	}
	if accountID.Valid {
		d.AccountID = accountID.String
		devices, err := s.db.QueryContext(ctx, `SELECT device_id, device_name, created_at, expires_at FROM sesame_desktop_connections WHERE account_id = $1 AND expires_at > NOW() ORDER BY created_at DESC`, d.AccountID)
		if err != nil {
			return TicketDetail{}, err
		}
		defer devices.Close()
		d.LinkedDevices = []Device{}
		for devices.Next() {
			var device Device
			if err := devices.Scan(&device.ID, &device.Name, &device.ConnectedAt, &device.ExpiresAt); err != nil {
				return TicketDetail{}, err
			}
			d.LinkedDevices = append(d.LinkedDevices, device)
		}
		if err := devices.Err(); err != nil {
			return TicketDetail{}, err
		}
	}
	if assigned.Valid {
		id := assigned.String
		d.AssignedAdminID = &id
	}
	if firstResponse.Valid {
		fr := firstResponse.Time
		d.FirstResponseAt = &fr
	}
	if closedAt.Valid {
		cl := closedAt.Time
		d.ClosedAt = &cl
	}
	if abuseOutcome.Valid {
		d.AbuseDecisionOutcome = abuseOutcome.String
	}
	if abuseDecidedAt.Valid {
		ad := abuseDecidedAt.Time
		d.AbuseDecidedAt = &ad
	}
	if abuseReleasedAt.Valid {
		released := abuseReleasedAt.Time
		d.AbuseReleasedAt = &released
	}
	d.setFirstReplyDeadline(now)

	msgRows, err := s.db.QueryContext(ctx, `
		SELECT message.id, message.author_role, message.admin_email, message.body, message.text_encrypted, message.sent_via_email, message.created_at,
			COALESCE(email.status, ''), COALESCE(email.attempts, 0), email.next_attempt_at
		FROM sesame_support_messages message
		LEFT JOIN LATERAL (
			SELECT status, attempts, next_attempt_at FROM sesame_email_outbox
			WHERE support_message_id = message.id ORDER BY created_at DESC LIMIT 1
		) email ON TRUE
		WHERE message.ticket_id = $1 ORDER BY message.created_at
	`, ticketID)
	if err != nil {
		return TicketDetail{}, err
	}
	defer msgRows.Close()
	d.Messages = []TicketMessage{}
	for msgRows.Next() {
		var m TicketMessage
		var encrypted bool
		var emailStatus sql.NullString
		var nextAttempt sql.NullTime
		if err := msgRows.Scan(&m.ID, &m.AuthorRole, &m.AdminEmail, &m.Body, &encrypted, &m.SentViaEmail, &m.CreatedAt, &emailStatus, &m.EmailAttempts, &nextAttempt); err != nil {
			return TicketDetail{}, err
		}
		if m.Body, err = s.text.Open(encrypted, accounts.SupportMessageText, m.ID, m.Body); err != nil {
			return TicketDetail{}, err
		}
		if emailStatus.Valid && emailStatus.String != "" {
			m.EmailDeliveryStatus = emailStatus.String
		}
		if nextAttempt.Valid {
			value := nextAttempt.Time
			m.EmailNextAttemptAt = &value
		}
		d.Messages = append(d.Messages, m)
	}
	if err := msgRows.Err(); err != nil {
		return TicketDetail{}, err
	}

	noteRows, err := s.db.QueryContext(ctx, `
		SELECT id, admin_email, body, text_encrypted, created_at
		FROM sesame_support_notes WHERE ticket_id = $1 ORDER BY created_at
	`, ticketID)
	if err != nil {
		return TicketDetail{}, err
	}
	defer noteRows.Close()
	d.Notes = []TicketNote{}
	for noteRows.Next() {
		var n TicketNote
		var encrypted bool
		if err := noteRows.Scan(&n.ID, &n.AdminEmail, &n.Body, &encrypted, &n.CreatedAt); err != nil {
			return TicketDetail{}, err
		}
		if n.Body, err = s.text.Open(encrypted, accounts.SupportNoteText, n.ID, n.Body); err != nil {
			return TicketDetail{}, err
		}
		d.Notes = append(d.Notes, n)
	}
	return d, noteRows.Err()
}

type TicketReplyEmail struct {
	To              string
	Subject         string
	Body            string
	ActionURL       string
	ExpiresAt       time.Time
	AccessTokenHash []byte
}

type TicketReplyEmailHook func(context.Context, *sql.Tx, string) error

func (s *Store) ReplyTicket(ctx context.Context, actor Account, ticketID, body string, email *TicketReplyEmail, enqueue TicketReplyEmailHook, ipHash string) (TicketDetail, error) {
	if (email == nil) != (enqueue == nil) {
		return TicketDetail{}, errors.New("reply email content and enqueue hook must be provided together")
	}
	sendEmail := email != nil
	msgID, err := newID()
	if err != nil {
		return TicketDetail{}, err
	}
	err = s.mutate(ctx, actor, "ticket.reply", "ticket", ticketID, ipHash, map[string]any{
		"sentViaEmail": sendEmail,
		"bodyLength":   len(body),
	}, func(tx *sql.Tx) error {
		var status, requesterEmail string
		var accountID sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT status, email, account_id FROM sesame_support_requests WHERE id = $1 FOR UPDATE`, ticketID).Scan(&status, s.text.ReadAddress(&requesterEmail), &accountID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == string(TicketClosed) {
			return errors.New("this ticket is closed; reopen it before replying")
		}
		if err := s.addStaffMessage(ctx, tx, actor, msgID, ticketID, body, sendEmail); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sesame_support_requests
			SET status = 'waiting', updated_at = NOW(),
			    first_response_at = COALESCE(first_response_at, NOW())
			WHERE id = $1
		`, ticketID); err != nil {
			return err
		}
		if email != nil && len(email.AccessTokenHash) > 0 && !accountID.Valid {
			if err := support.IssueAccessLink(ctx, tx, ticketID, s.text.StoredAddress(requesterEmail), email.AccessTokenHash, email.ExpiresAt, time.Now().UTC()); err != nil {
				return err
			}
		}
		if enqueue != nil {
			if err := enqueue(ctx, tx, msgID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return TicketDetail{}, err
	}
	return s.Ticket(ctx, ticketID)
}

func (s *Store) addStaffMessage(ctx context.Context, tx *sql.Tx, actor Account, messageID, ticketID, body string, sentViaEmail bool) error {
	sealed, err := s.text.Seal(accounts.SupportMessageText, messageID, body)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_support_messages (id, ticket_id, author_role, admin_id, admin_email, body, sent_via_email, text_encrypted)
		VALUES ($1, $2, 'staff', $3, $4, $5, $6, $7)
	`, messageID, ticketID, actor.ID, actor.Email, sealed, sentViaEmail, s.text.Encrypts())
	return err
}

func (s *Store) AddTicketNote(ctx context.Context, actor Account, ticketID, body string, ipHash string) (TicketNote, error) {
	noteID, err := newID()
	if err != nil {
		return TicketNote{}, err
	}
	sealed, err := s.text.Seal(accounts.SupportNoteText, noteID, body)
	if err != nil {
		return TicketNote{}, err
	}
	note := TicketNote{Body: body}
	err = s.mutate(ctx, actor, "ticket.note", "ticket", ticketID, ipHash, map[string]any{
		"bodyLength": len(body),
	}, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_support_requests WHERE id = $1`, ticketID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO sesame_support_notes (id, ticket_id, admin_id, admin_email, body, text_encrypted)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING id, admin_email, created_at
		`, noteID, ticketID, actor.ID, actor.Email, sealed, s.text.Encrypts()).Scan(&note.ID, &note.AdminEmail, &note.CreatedAt); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return TicketNote{}, err
	}
	return note, nil
}

func (s *Store) AssignTicket(ctx context.Context, actor Account, ticketID, adminID string, ipHash string) error {
	return s.mutate(ctx, actor, "ticket.assign", "ticket", ticketID, ipHash, map[string]any{
		"to": adminID,
	}, func(tx *sql.Tx) error {
		if adminID == "" {
			if _, err := tx.ExecContext(ctx, `UPDATE sesame_support_requests SET assigned_admin_id = NULL, updated_at = NOW() WHERE id = $1`, ticketID); err != nil {
				return err
			}
			return nil
		}
		var role string
		if err := tx.QueryRowContext(ctx, `SELECT role FROM sesame_admin_accounts WHERE id = $1 AND suspended = FALSE`, adminID).Scan(&role); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("the selected admin is not available")
			}
			return err
		}
		if role != string(RoleSuper) && role != string(RoleSupport) {
			return ErrNotAllowed
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sesame_support_requests
			SET assigned_admin_id = $2, updated_at = NOW(),
			    status = CASE WHEN status = 'open' THEN 'in_progress' ELSE status END
			WHERE id = $1
		`, ticketID, adminID); err != nil {
			return err
		}
		return nil
	})
}

func (s *Store) SetTicketStatus(ctx context.Context, actor Account, ticketID string, status TicketStatus, ipHash string) error {
	return s.mutate(ctx, actor, "ticket.status", "ticket", ticketID, ipHash, map[string]any{
		"to": string(status),
	}, func(tx *sql.Tx) error {
		var oldStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM sesame_support_requests WHERE id = $1 FOR UPDATE`, ticketID).Scan(&oldStatus); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == TicketClosed {
			_, err := support.Close(ctx, tx, ticketID, actor.ID, time.Now().UTC(), "")
			return err
		}
		_, err := support.SetOpenStatus(ctx, tx, ticketID, string(status), time.Now().UTC(), "")
		return err
	})
}

func (s *Store) SetTicketPriority(ctx context.Context, actor Account, ticketID string, priority TicketPriority, ipHash string) error {
	return s.mutate(ctx, actor, "ticket.priority", "ticket", ticketID, ipHash, map[string]any{
		"to": string(priority),
	}, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE sesame_support_requests SET priority = $2, updated_at = NOW() WHERE id = $1`, ticketID, string(priority))
		if err != nil {
			return err
		}
		return affected(result, nil)
	})
}
