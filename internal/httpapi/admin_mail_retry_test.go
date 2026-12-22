package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

const retryPath = "/v1/admin/system/mail-retry"

func retrySample(t *testing.T, stamp int64) string {
	t.Helper()
	return mailSample(t, `{"environment":"mail-test","sampleUnixSeconds":`+strconv.FormatInt(stamp, 10)+`,"checks":{"mailboxDelivery":{"state":"ok","queued":1,"scheduled":1,"unpairedOrInvalid":0,"oldestOverdueSeconds":0}}}`)
}

func TestAdminMailRetry(t *testing.T) {
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "engine.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sample := retrySample(t, time.Now().Unix())
	refresh := func(stamp int64) {
		t.Helper()
		data, err := os.ReadFile(retrySample(t, stamp))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sample, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	env := newSupportTestEnv(t, func(c *Config) {
		c.DeploymentProfile = DeploymentProfileProject
		c.MailOrigin = "https://mail.example.test"
		c.MailDir = testMailDirectory(t, "mail.example.test")
		c.MailTestHealthFile = sample
		c.MailRetrySocket = listener.Addr().String()
	})
	actor := seedStepUpAdmin(t, env, "retry-super", "retry@example.invalid", adminstore.RoleSuper)
	viewer := seedStepUpAdmin(t, env, "retry-viewer", "read@example.invalid", adminstore.RoleOps)
	issue := func(account adminstore.Account, ago time.Duration) string {
		return stepUpSession(t, env, account, time.Now().Add(-ago), time.Now().UnixNano())
	}
	token := issue(actor, 0)
	other := issue(actor, 0)
	preview := map[string]string{"action": "preview", "environment": "mail-test"}
	post := func(session string, input map[string]string) *httptest.ResponseRecorder {
		return adminSessionRequest(t, env, session, http.MethodPost, retryPath, input)
	}
	if post(issue(viewer, 0), preview).Code != 403 || post(issue(actor, time.Hour), preview).Code != 403 {
		t.Fatal("permission or step-up")
	}
	if post(token, map[string]string{"action": "preview", "environment": "production"}).Code != 400 {
		t.Fatal("wrong deployment")
	}
	for _, origin := range []string{"https://other.invalid", supportTestAdminOrigin} {
		req := httptest.NewRequest(http.MethodPost, retryPath, strings.NewReader("{}"))
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: token})
		out := httptest.NewRecorder()
		env.handler.ServeHTTP(out, req)
		if out.Code != 403 {
			t.Fatal("origin or CSRF")
		}
	}
	available := func() bool {
		t.Helper()
		resp := adminSessionRequest(t, env, token, http.MethodGet, "/v1/admin/system/health", nil)
		var status OperationalSnapshot
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &status) != nil || status.Mail == nil {
			t.Fatal("missing mail health", resp.Code)
		}
		return status.Mail.RetryAvailable
	}
	if !available() {
		t.Fatal("missing initial retry")
	}
	for _, outcome := range []string{"cancel", "scheduled", "refused", "busy", ""} {
		delivered := make(chan bool, 1)
		go func() {
			c, err := listener.AcceptUnix()
			if err != nil {
				delivered <- false
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			nonce := bytes.Repeat([]byte{74}, 32)
			_, _ = c.Write(nonce)
			reply, err := io.ReadAll(io.LimitReader(c, 33))
			delivered <- err == nil && bytes.Equal(nonce, reply)
			_, _ = c.Write([]byte(outcome))
		}()
		resp := post(token, preview)
		var proposed struct {
			Confirmation string `json:"confirmation"`
		}
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &proposed) != nil || len(proposed.Confirmation) < 20 || strings.Contains(resp.Body.String(), "JJJJ") {
			t.Fatal("invalid preview", resp.Code)
		}
		confirm := map[string]string{"action": "confirm", "environment": "mail-test", "confirmation": proposed.Confirmation}
		if post(other, confirm).Code != 409 {
			t.Fatal("cross session")
		}
		if outcome == "cancel" {
			refresh(time.Now().Unix() - 90)
			if post(token, confirm).Code != 409 {
				t.Fatal("stale confirmation allowed")
			}
			confirm["action"] = "cancel"
			if post(other, confirm).Code != 409 {
				t.Fatal("cross session cancellation")
			}
			if post(token, confirm).Code != http.StatusNoContent || <-delivered {
				t.Fatal("stale cancellation failed or submitted delivery")
			}
			refresh(time.Now().Unix())
			continue
		}
		response := post(token, confirm)
		want := outcome
		if want == "" || want == "unexpected" {
			want = "unknown"
		}
		if !<-delivered || response.Code != 200 || !strings.Contains(response.Body.String(), `"result":"`+want+`"`) {
			t.Fatal("unexpected retry outcome", response.Code)
		}
		if post(token, confirm).Code != 409 {
			t.Fatal("replayed")
		}
		var n int
		if err := env.db.QueryRow("SELECT count(*) FROM sesame_admin_audit_log WHERE action='mail.retry' AND admin_id=$1 AND detail->>'result'=$2 AND target_type='mail-test' AND detail::text NOT LIKE $3", actor.ID, want, "%"+proposed.Confirmation+"%").Scan(&n); err != nil || n == 0 {
			t.Fatal("missing audit result", err)
		}
	}

	if post(token, preview).Code != 409 {
		t.Fatal("unreconciled retry")
	}
	if available() {
		t.Fatal("unreconciled retry offered in System")
	}
	next := time.Now().Truncate(time.Second).Add(time.Second)
	time.Sleep(time.Until(next))
	refresh(next.Unix())
	if !available() {
		t.Fatal("newer sample did not restore retry")
	}
}

func TestAdminMailRetryRequiresFreshSingleItem(t *testing.T) {
	actor := adminstore.Account{Role: adminstore.RoleSuper}
	c := Config{MailDir: testMailDirectory(t, "mail.example.test"), DeploymentProfile: DeploymentProfileProject,
		MailOrigin: "https://mail.example.test", MailRetrySocket: "/test/socket", MailTestHealthFile: retrySample(t, time.Now().Unix())}
	good := c.readMailHealth(time.Now())
	if !c.canRetry(actor, good) {
		t.Fatal("test queue should be available")
	}
	for _, change := range []func(*Config, *OperationalMail){
		func(c *Config, _ *OperationalMail) { c.MailRetrySocket = "" },
		func(c *Config, _ *OperationalMail) { c.MailOrigin = "https://mail.example.org" },
		func(c *Config, _ *OperationalMail) { c.DeploymentProfile = DeploymentProfileOperator },
		func(_ *Config, m *OperationalMail) { m.Stale = true },
		func(_ *Config, m *OperationalMail) { m.Queued = nil },
		func(_ *Config, m *OperationalMail) { *m.Queued = 2 },
		func(_ *Config, m *OperationalMail) { m.Checks["mailboxDelivery"] = OperationalDegraded },
	} {
		config := c
		report := c.readMailHealth(time.Now())
		change(&config, report)
		if config.canRetry(actor, report) {
			t.Fatal("unsafe retry preview")
		}
	}
	for _, role := range []adminstore.Role{adminstore.RoleSupport, adminstore.RoleReadonly, adminstore.RoleOps, adminstore.RoleBilling} {
		if c.canRetry(adminstore.Account{Role: role}, good) {
			t.Fatal("unprivileged retry")
		}
	}
}

func TestAdminMailRetryAuditBeforeWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	env := newSupportTestEnv(t, func(c *Config) {
		c.DeploymentProfile = DeploymentProfileProject
		c.MailOrigin = "https://mail.example.test"
		c.MailDir = testMailDirectory(t, "mail.example.test")
		c.MailTestHealthFile = retrySample(t, time.Now().Unix())
		c.MailRetrySocket = path
	})
	actor := seedStepUpAdmin(t, env, "retry-audit", "audit@example.invalid", adminstore.RoleSuper)
	session := stepUpSession(t, env, actor, time.Now(), 1)
	if _, err = env.db.Exec("ALTER TABLE sesame_admin_audit_log ADD CONSTRAINT test_retry_audit CHECK (action <> 'mail.retry')"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := env.db.Exec("ALTER TABLE sesame_admin_audit_log DROP CONSTRAINT test_retry_audit"); err != nil {
			t.Error(err)
		}
	}()
	result := make(chan bool, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			result <- false
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write(bytes.Repeat([]byte{25}, 32))
		got, err := io.ReadAll(io.LimitReader(conn, 33))
		result <- len(got) == 0 && err == nil
	}()
	input := map[string]string{"action": "preview", "environment": "mail-test"}
	preview := adminSessionRequest(t, env, session, "POST", retryPath, input)
	var proposal struct {
		Confirmation string `json:"confirmation"`
	}
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &proposal) != nil {
		t.Fatal("missing confirmation")
	}
	input["action"] = "confirm"
	input["confirmation"] = proposal.Confirmation
	if adminSessionRequest(t, env, session, "POST", retryPath, input).Code != 409 || !<-result {
		t.Fatal("unaudited retry")
	}
}
