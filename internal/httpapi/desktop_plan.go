package httpapi

import (
	"context"
	"net/http"
	"time"

	"usesesame.app/backend/internal/accounts"
)

type desktopAccountStore interface {
	FindByID(context.Context, string) (accounts.User, string, error)
	SyncAllowed(context.Context, string) (bool, error)
}

type desktopSyncPlan struct {
	State string `json:"state"`
}

func (a *api) desktopAccount(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "desktop-account", 60, time.Minute) {
		return
	}
	connection, ok := a.desktopConnectionForRequest(response, request)
	if !ok {
		return
	}
	store, ok := a.config.Accounts.(desktopAccountStore)
	if !ok {
		writeDesktopAccountUnavailable(response)
		return
	}
	ctx := request.Context()
	user, _, err := store.FindByID(ctx, connection.AccountID)
	if err != nil {
		writeDesktopAccountUnavailable(response)
		return
	}
	allowed, err := store.SyncAllowed(ctx, connection.AccountID)
	if err != nil {
		writeDesktopAccountUnavailable(response)
		return
	}
	sync := "included"
	if !allowed {
		sync = "email_unverified"
	}
	answer := map[string]any{
		"billing": a.billingAvailable(),
		"email":   user.Email,
		"sync":    desktopSyncPlan{State: sync},
	}
	if user.Username != "" {
		answer["username"] = user.Username
		if !user.EmailVerified {
			answer["email"] = ""
		}
	}
	writeJSON(response, http.StatusOK, answer)
}

func writeDesktopAccountUnavailable(response http.ResponseWriter) {
	writeTemporarilyUnavailable(response, "desktop_account_unavailable", "The account details could not be read. Try again shortly.")
}
