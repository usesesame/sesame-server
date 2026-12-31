package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/authkit"
)

func TestStaffFindPeopleAndTicketsByAnEncryptedAddress(t *testing.T) {
	env := newSupportTestEnv(t, func(config *Config) {
		config.StoredText.SealAddresses()
		config.Admin.UseTextSealer(config.StoredText)
	})
	env.seedAccount(t, "acct-sealed-address", supportTestOwnerEmail)
	support := env.seedAdmin(t, "admin-sealed-address", "sealed-address@example.invalid", adminstore.RoleSupport)
	env.seedTicket(t, "ticket-sealed-address", "", supportTestOtherEmail)
	ctx := context.Background()
	if _, err := env.accountStore.ConvertStoredAddresses(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		readable, err := authkit.NewTextSealer([]byte(strings.Repeat("\x09", 32)))
		if err != nil {
			t.Fatal(err)
		}
		env.accountStore.UseTextSealer(readable)
		if _, err := env.accountStore.ConvertStoredAddresses(ctx); err != nil {
			t.Error(err)
		}
	})

	for query, want := range map[string]string{
		"/v1/admin/users?query=" + url.QueryEscape(strings.ToUpper(supportTestOwnerEmail)): supportTestOwnerEmail,
		"/v1/admin/users/acct-sealed-address":                                              supportTestOwnerEmail,
		"/v1/admin/support?query=SUPPORT-other":                                            supportTestOtherEmail,
		"/v1/admin/support/ticket-sealed-address":                                          supportTestOtherEmail,
	} {
		response := env.adminRequest(t, support, http.MethodGet, query, nil)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"`+want+`"`) {
			t.Errorf("%s = %d %s", query, response.Code, response.Body.String())
		}
	}
	if missing := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query=support-owner", nil).Body.String(); strings.Contains(missing, "ticket-sealed-address") {
		t.Errorf("a search for another address found the ticket: %s", missing)
	}
}
