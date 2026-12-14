package httpapi

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
)

type unreachableConnector struct{}

func (unreachableConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("fictional database outage")
}

func (unreachableConnector) Driver() driver.Driver { return unreachableDriver{} }

type unreachableDriver struct{}

func (unreachableDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("fictional database outage")
}

func bootstrapMailField(t *testing.T, handler http.Handler, cookies []*http.Cookie) (map[string]any, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/account/bootstrap", nil)
	req.Header.Set("Origin", "https://account.example.invalid")
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	mail, present := body["mail"].(map[string]any)
	return mail, present
}

func mailHandlerWith(store *accounts.PostgresStore, mailSvc *maildir.Service, mailOrigin string) http.Handler {
	return New(Config{
		DeploymentProfile:  DeploymentProfileProject,
		AllowedOrigin:      "https://account.example.invalid",
		MailOrigin:         mailOrigin,
		WebBaseURL:         "https://account.example.invalid",
		SessionSecure:      true,
		Accounts:           store,
		MailDir:            mailSvc,
		MailInternalSecret: testMailInternalSecret,
	})
}

func TestBootstrapSaysWhetherTheAccountHasAMailbox(t *testing.T) {
	handler, store, _, _ := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "bootmail")
	bobID, _, bobCookies, bobCSRF := seedSessionCookies(t, handler, store, "bootmailbob")
	cleanupPrefsAccounts(t, store, aliceID, bobID)

	mail, present := bootstrapMailField(t, handler, aliceCookies)
	if !present || mail["hasMailbox"] != false || mail["url"] != "https://mail.example.invalid/" {
		t.Fatalf("before a mailbox, mail = %#v present=%v", mail, present)
	}

	bobToken := mintOIDCAccessTokenForClient(t, handler, bobCookies, bobCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, bobID, bobToken, "boot-bob")
	if mail, _ := bootstrapMailField(t, handler, aliceCookies); mail["hasMailbox"] != false {
		t.Fatalf("another account's mailbox shows for alice: %#v", mail)
	}
	if mail, _ := bootstrapMailField(t, handler, bobCookies); mail["hasMailbox"] != true {
		t.Fatalf("bob's own mailbox is missing: %#v", mail)
	}

	aliceToken := mintOIDCAccessTokenForClient(t, handler, aliceCookies, aliceCSRF, "sesame-mail", prefsMailClientSecret, prefsMailRedirect)
	activateMailboxForPrefs(t, handler, store, aliceID, aliceToken, "boot-alice")
	if mail, _ := bootstrapMailField(t, handler, aliceCookies); mail["hasMailbox"] != true {
		t.Fatalf("after activation, mail = %#v", mail)
	}
}

func TestBootstrapLeavesOutMailWhenItIsNotConfiguredOrCannotBeChecked(t *testing.T) {
	handler, store, _, mailSvc := newMailHTTPTestEnv(t)
	aliceID, _, aliceCookies, _ := seedSessionCookies(t, handler, store, "bootnomail")
	cleanupPrefsAccounts(t, store, aliceID)

	if _, present := bootstrapMailField(t, mailHandlerWith(store, mailSvc, ""), aliceCookies); present {
		t.Fatalf("mail shown without a Mail origin")
	}
	if _, present := bootstrapMailField(t, mailHandlerWith(store, nil, "https://mail.example.invalid"), aliceCookies); present {
		t.Fatalf("mail shown without the mail service")
	}

	broken, err := maildir.New(sql.OpenDB(unreachableConnector{}), maildir.Config{
		PrimaryDomain: "mail.example.test",
		OIDCClientID:  "sesame-mail",
		SubjectPepper: make([]byte, 32),
		Names:         &names.Claims{},
	})
	if err != nil {
		t.Fatalf("broken maildir: %v", err)
	}
	if _, present := bootstrapMailField(t, mailHandlerWith(store, broken, "https://mail.example.invalid"), aliceCookies); present {
		t.Fatalf("mail shown although the mailbox check failed")
	}
}
