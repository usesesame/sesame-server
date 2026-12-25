package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

type mailRetryState struct {
	mu             sync.Mutex
	pending        *mailRetryPreview
	reconcileAfter time.Time
}

type mailRetryPreview struct {
	conn         *net.UnixConn
	challenge    [32]byte
	confirmation string
	actor        string
	session      []byte
	deadline     time.Time
}

type retryInput struct {
	Action       string `json:"action"`
	Environment  string `json:"environment"`
	Confirmation string `json:"confirmation,omitempty"`
}

func (in *retryInput) UnmarshalJSON(data []byte) error {
	type payload retryInput
	return json.Unmarshal(data, (*payload)(in), json.RejectUnknownMembers(true))
}

func (c Config) canRetry(actor adminstore.Account, report *OperationalMail) bool {
	return c.DeploymentProfile == DeploymentProfileProject && c.MailRetrySocket != "" && c.MailDir != nil &&
		c.mailTestEnabled() && adminstore.Allowed(actor.Role, adminstore.PermissionMailRetry) &&
		report != nil && !report.Stale && report.SampledAt != nil && report.Environment == "mail-test" &&
		report.Checks["mailboxDelivery"] == OperationalReady && report.Queued != nil && *report.Queued == 1
}

func (a *api) retryAvailable(actor adminstore.Account, report *OperationalMail) bool {
	if !a.mailRetry.mu.TryLock() {
		return false
	}
	defer a.mailRetry.mu.Unlock()
	return a.retryEligibleLocked(actor, report)
}

func (a *api) retryEligibleLocked(actor adminstore.Account, report *OperationalMail) bool {
	return a.config.canRetry(actor, report) && report.SampledAt.After(a.mailRetry.reconcileAfter)
}

func (a *api) adminMailRetry(w http.ResponseWriter, r *http.Request) {
	actor, ok := a.requireAdminStepUp(w, r, adminstore.PermissionMailRetry)
	if !ok {
		return
	}
	var input retryInput
	if !decodeAdminJSON(w, r, &input) {
		return
	}
	if input.Environment != "mail-test" || !((input.Action == "preview" && input.Confirmation == "") || ((input.Action == "confirm" || input.Action == "cancel") && input.Confirmation != "")) {
		writeError(w, 400, "invalid_retry", "Check the retry request.")
		return
	}
	cookie, err := r.Cookie(adminSessionCookie)
	if err != nil || !a.mailRetry.mu.TryLock() {
		retryUnavailable(w)
		return
	}
	defer a.mailRetry.mu.Unlock()
	state := &a.mailRetry
	session := adminstore.HashToken(cookie.Value)
	if input.Action != "cancel" {
		report := a.config.readMailHealth(time.Now())
		if !a.retryEligibleLocked(actor, report) {
			retryUnavailable(w)
			return
		}
	}
	if input.Action == "preview" {
		if state.pending != nil {
			retryUnavailable(w)
			return
		}
		state.preview(w, r, a.config.MailRetrySocket, actor.ID, session)
		return
	}
	p := state.pending
	if p == nil || p.actor != actor.ID || subtle.ConstantTimeCompare(p.session, session) != 1 || subtle.ConstantTimeCompare([]byte(p.confirmation), []byte(input.Confirmation)) != 1 {
		retryUnavailable(w)
		return
	}
	state.pending = nil
	defer p.conn.Close()
	if input.Action == "cancel" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ref := rand.Text()
	log := func(ctx context.Context, result string) error {
		return a.config.Admin.RecordMailRetry(ctx, actor, ref, result, a.adminIPHash(r))
	}
	if !time.Now().Before(p.deadline) || log(r.Context(), "requested") != nil {
		retryUnavailable(w)
		return
	}
	result := "refused"
	if r.Context().Err() == nil && time.Now().Before(p.deadline) {
		result = p.submit()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	if log(ctx, result) != nil {
		result = "unknown"
	}
	if result == "unknown" {
		state.reconcileAfter = time.Now()
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": result, "reference": ref})
}

func retryUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "mail_retry_unavailable", "Check the queue again.")
}

func (s *mailRetryState) preview(w http.ResponseWriter, r *http.Request, path, actor string, session []byte) {
	d := net.Dialer{Timeout: time.Second}
	conn, err := d.DialContext(r.Context(), "unix", path)
	if err != nil {
		retryUnavailable(w)
		return
	}
	p := &mailRetryPreview{conn: conn.(*net.UnixConn), actor: actor, session: session, confirmation: rand.Text(), deadline: time.Now().Add(45 * time.Second)}
	if conn.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		conn.Close()
		retryUnavailable(w)
		return
	}
	if _, err = io.ReadFull(conn, p.challenge[:]); err != nil {
		conn.Close()
		retryUnavailable(w)
		return
	}
	s.pending = p
	time.AfterFunc(time.Until(p.deadline), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pending == p {
			s.pending = nil
			p.conn.Close()
		}
	})
	writeJSON(w, http.StatusOK, map[string]any{"confirmation": p.confirmation, "environment": "mail-test", "count": 1})
}

func (p *mailRetryPreview) submit() string {
	if p.conn.SetDeadline(time.Now().Add(4*time.Second)) != nil {
		return "refused"
	}
	if _, err := p.conn.Write(p.challenge[:]); err != nil || p.conn.CloseWrite() != nil {
		return "unknown"
	}
	data, err := io.ReadAll(io.LimitReader(p.conn, 10))
	if err == nil {
		switch string(data) {
		case "scheduled", "refused", "busy":
			return string(data)
		}
	}
	return "unknown"
}
