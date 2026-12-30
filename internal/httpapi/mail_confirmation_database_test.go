package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
)

const mailOwnerPassword = "fictional-http-oidc-pw-1234"

type mailOwner struct {
	env       signedInEnv
	emails    *recordingEmailSender
	accountID string
	cookies   []*http.Cookie
	csrf      string
}

type mailTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

func newMailOwner(t *testing.T, name string) *mailOwner {
	t.Helper()
	emails := &recordingEmailSender{}
	handler, store, _, _ := newMailHTTPTestEnv(t, func(config *Config) { config.EmailSender = emails })
	accountID, _, cookies, csrf := seedSessionCookies(t, handler, store, name)
	cleanupPrefsAccounts(t, store, accountID)
	owner := &mailOwner{env: signedInEnv{handler: handler, store: store}, emails: emails, accountID: accountID, cookies: cookies, csrf: csrf}
	activateMailboxForPrefs(t, handler, store, accountID, owner.openMail(t).Access, name+"-box")
	return owner
}

func (o *mailOwner) change(t *testing.T, statement string) {
	t.Helper()
	if _, err := o.env.store.DB().ExecContext(context.Background(), statement, o.accountID); err != nil {
		t.Fatalf("change account: %v", err)
	}
}

func (o *mailOwner) signedInAWhileAgo(t *testing.T) {
	t.Helper()
	o.change(t, `UPDATE sesame_sessions SET authenticated_at = NOW() - INTERVAL '6 minutes' WHERE account_id = $1`)
}

func (o *mailOwner) account(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(encoded)))
	request.RemoteAddr = prefsClientAddr(t)
	request.Header.Set("Origin", "https://account.example.invalid")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Sesame-CSRF", o.csrf)
	for _, cookie := range o.cookies {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	o.env.handler.ServeHTTP(recorder, request)
	return recorder
}

func (o *mailOwner) grant(t *testing.T, form url.Values) mailTokens {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.SetBasicAuth("sesame-mail", prefsMailClientSecret)
	recorder := httptest.NewRecorder()
	o.env.handler.ServeHTTP(recorder, request)
	var tokens mailTokens
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &tokens) != nil || tokens.Access == "" {
		t.Fatalf("token status = %d: %s", recorder.Code, recorder.Body.String())
	}
	return tokens
}

func (o *mailOwner) enter(t *testing.T, callback *url.URL) mailTokens {
	t.Helper()
	back, err := url.Parse(o.env.get(callback.RequestURI(), o.cookies).Header().Get("Location"))
	if err != nil || back.Query().Get("code") == "" {
		t.Fatalf("callback went to %q: %v", back, err)
	}
	return o.grant(t, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {back.Query().Get("code")},
		"redirect_uri":  {signedInMailRedirect},
		"code_verifier": {signedInVerifier},
	})
}

func (o *mailOwner) openMail(t *testing.T) mailTokens {
	t.Helper()
	return o.enter(t, o.env.destination(t, nil, o.cookies))
}

func (o *mailOwner) askToConfirm(t *testing.T) string {
	t.Helper()
	location := o.env.destination(t, url.Values{"prompt": {"login"}}, o.cookies)
	if location.Path != "/oauth/login" {
		t.Fatalf("sent to %s, want the account page", location)
	}
	return location.Query().Get("id")
}

func (o *mailOwner) approve(t *testing.T, requestID string) *httptest.ResponseRecorder {
	t.Helper()
	return o.account(t, "/v1/account/oidc/approve", map[string]string{"requestId": requestID})
}

func (o *mailOwner) enterApproved(t *testing.T, approval *httptest.ResponseRecorder) mailTokens {
	t.Helper()
	var approved struct {
		RedirectURL string `json:"redirectUrl"`
	}
	if approval.Code != http.StatusOK || json.Unmarshal(approval.Body.Bytes(), &approved) != nil {
		t.Fatalf("approve = %d %s", approval.Code, approval.Body.String())
	}
	callback, err := url.Parse(approved.RedirectURL)
	if err != nil {
		t.Fatalf("parse callback: %v", err)
	}
	return o.enter(t, callback)
}

func (o *mailOwner) confirmWithPassword(t *testing.T) {
	t.Helper()
	if answer := o.account(t, "/v1/account/reauthenticate", map[string]string{"password": mailOwnerPassword}); answer.Code != http.StatusNoContent {
		t.Fatalf("confirm = %d %s", answer.Code, answer.Body.String())
	}
}

func (o *mailOwner) makeAppPassword(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	return backupRequest(t, o.env.handler, http.MethodPost, "/v1/mail/app-passwords", token, mailOriginForPins, map[string]string{"label": "Fictional phone"})
}

func (o *mailOwner) appPasswords(t *testing.T) int {
	t.Helper()
	var count int
	if err := o.env.store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_mail_app_passwords WHERE account_id = $1`, o.accountID).Scan(&count); err != nil {
		t.Fatalf("count app passwords: %v", err)
	}
	return count
}

func (o *mailOwner) expectNoAppPassword(t *testing.T, name, token string) {
	t.Helper()
	before := o.appPasswords(t)
	if answer := o.makeAppPassword(t, token); answer.Code != http.StatusForbidden || errorCode(t, answer) != "confirmation_required" {
		t.Fatalf("%s: app password = %d %s", name, answer.Code, answer.Body.String())
	}
	if after := o.appPasswords(t); after != before {
		t.Fatalf("%s: %d app passwords, want %d", name, after, before)
	}
}

func TestAnOpenMailSessionCannotMakeAnAppPasswordWithoutConfirming(t *testing.T) {
	owner := newMailOwner(t, "confirmapp")
	owner.signedInAWhileAgo(t)
	open := owner.openMail(t)
	owner.expectNoAppPassword(t, "open session", open.Access)

	requestID := owner.askToConfirm(t)
	if answer := owner.approve(t, requestID); answer.Code != http.StatusForbidden || errorCode(t, answer) != "confirmation_required" {
		t.Fatalf("clicking through = %d %s", answer.Code, answer.Body.String())
	}
	if owner.env.skipsConfirm(t, requestID, owner.cookies) {
		t.Fatal("the account page would continue without asking")
	}
	owner.confirmWithPassword(t)
	if !owner.env.skipsConfirm(t, requestID, owner.cookies) {
		t.Fatal("the account page would ask twice")
	}
	confirmed := owner.enterApproved(t, owner.approve(t, requestID))

	owner.expectNoAppPassword(t, "a window that was already open", open.Access)
	if answer := owner.makeAppPassword(t, confirmed.Access); answer.Code != http.StatusCreated {
		t.Fatalf("confirmed app password = %d %s", answer.Code, answer.Body.String())
	}
	told := slices.ContainsFunc(owner.emails.sent, func(email AccountEmail) bool {
		return email.Kind == "security-mail-app-password" && email.AccountID == owner.accountID
	})
	if !told {
		t.Fatal("nobody was told about the new app password")
	}
}

func TestAMailConfirmationEndsAfterFiveMinutesEvenWhenRenewed(t *testing.T) {
	for name, statement := range map[string]string{
		"old":     `UPDATE sesame_oidc_auth_requests SET auth_time = NOW() - INTERVAL '6 minutes' WHERE account_id = $1`,
		"cleaned": `DELETE FROM sesame_oidc_auth_requests WHERE account_id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			owner := newMailOwner(t, "confirmend"+name)
			tokens := owner.openMail(t)
			owner.change(t, statement)
			owner.expectNoAppPassword(t, "same token", tokens.Access)
			renewed := owner.grant(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tokens.Refresh}})
			owner.expectNoAppPassword(t, "renewed token", renewed.Access)
		})
	}
}

func TestSigningInForMailIsTheConfirmation(t *testing.T) {
	owner := newMailOwner(t, "confirmsignin")
	owner.signedInAWhileAgo(t)
	requestID := owner.askToConfirm(t)

	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := owner.env.store.CreateSession(context.Background(), owner.accountID, 0, tokenHash, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("sign in: %v", err)
	}
	owner.cookies = append([]*http.Cookie{{Name: owner.cookies[0].Name, Value: token}}, owner.cookies[1:]...)

	if !owner.env.skipsConfirm(t, requestID, owner.cookies) {
		t.Fatal("a person who just signed in is asked again")
	}
	tokens := owner.enterApproved(t, owner.approve(t, requestID))
	if answer := owner.makeAppPassword(t, tokens.Access); answer.Code != http.StatusCreated {
		t.Fatalf("app password = %d %s", answer.Code, answer.Body.String())
	}
}

func TestAnotherAppStillAsksAfterThePersonConfirms(t *testing.T) {
	owner := newMailOwner(t, "confirmother")
	location := owner.env.destination(t, url.Values{"prompt": {"login"}, "client_id": {"sesame-other"}, "redirect_uri": {"https://other.example.invalid/auth/callback"}}, owner.cookies)
	owner.confirmWithPassword(t)
	if owner.env.skipsConfirm(t, location.Query().Get("id"), owner.cookies) {
		t.Fatal("another app opens without a press")
	}
}

func TestAMailConfirmationIsNotLeftOverForAccountChanges(t *testing.T) {
	owner := newMailOwner(t, "confirmleft")
	requestID := owner.askToConfirm(t)
	owner.confirmWithPassword(t)
	owner.enterApproved(t, owner.approve(t, requestID))
	left, err := owner.env.store.ConsumeSessionConfirmation(context.Background(), accounts.HashSessionToken(owner.cookies[0].Value), time.Now().UTC(), sessionConfirmationTTL)
	if err != nil || left {
		t.Fatalf("confirmation left over = %v err=%v", left, err)
	}
}

func TestAnOpenMailSessionSeesThatAKeyBackupExistsButNotTheBackup(t *testing.T) {
	owner := newMailOwner(t, "confirmkey")
	fresh := owner.openMail(t).Access
	publishBackupKey(t, owner.env.handler, fresh, backupPublicA)
	owner.signedInAWhileAgo(t)
	open := owner.openMail(t).Access

	needsConfirmation := func(token string) bool {
		t.Helper()
		answer := callBackup(t, owner.env.handler, http.MethodGet, token, nil)
		var reply struct {
			NeedsConfirmation *bool `json:"needsConfirmation"`
		}
		if answer.Code != http.StatusOK || json.Unmarshal(answer.Body.Bytes(), &reply) != nil || reply.NeedsConfirmation == nil {
			t.Fatalf("key backup = %d %s", answer.Code, answer.Body.String())
		}
		if strings.Contains(answer.Body.String(), "PGP MESSAGE") == *reply.NeedsConfirmation {
			t.Fatalf("key backup = %s", answer.Body.String())
		}
		return *reply.NeedsConfirmation
	}

	wantBackup(t, callBackup(t, owner.env.handler, http.MethodGet, open, nil), 0, "")
	wantBackup(t, callBackup(t, owner.env.handler, http.MethodPut, open, putBody(0, backupPrintA, backupSealed)), 1, backupPrintA)
	if !needsConfirmation(open) {
		t.Fatal("an open session got the backup")
	}
	var held keyBackupReply
	decodeBody(t, callBackup(t, owner.env.handler, http.MethodGet, open, nil), &held)
	if held.Version != 1 || held.Fingerprint == nil || *held.Fingerprint != backupPrintA || held.Sealed != nil {
		t.Fatalf("held back reply = %+v", held)
	}
	wantBackup(t, callBackup(t, owner.env.handler, http.MethodPut, open, putBody(held.Version, backupPrintA, backupSealed)), 2, backupPrintA)
	if needsConfirmation(fresh) {
		t.Fatal("a person who just signed in is asked to confirm")
	}
	wantBackup(t, callBackup(t, owner.env.handler, http.MethodGet, fresh, nil), 2, backupPrintA)
}

func TestTheAccountWebsiteSessionIsNoWayAroundTheMailConfirmation(t *testing.T) {
	owner := newMailOwner(t, "confirmweb")
	owner.signedInAWhileAgo(t)
	answer := owner.account(t, "/v1/mail/app-passwords", map[string]string{"label": "Fictional phone"})
	if answer.Code != http.StatusForbidden || errorCode(t, answer) != "confirmation_required" || owner.appPasswords(t) != 0 {
		t.Fatalf("app password = %d %s", answer.Code, answer.Body.String())
	}
}
