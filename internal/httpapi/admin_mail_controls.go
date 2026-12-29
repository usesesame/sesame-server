package httpapi

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
)

type sendingLimitRequest struct {
	Hour    int64  `json:"hour"`
	Day     int64  `json:"day"`
	Days    int    `json:"days"`
	Reason  string `json:"reason"`
	Source  string `json:"source,omitempty"`
	Details string `json:"details,omitempty"`
}

type outgoingPauseRequest struct {
	Hours int `json:"hours"`
}

func (a *api) requireMail(response http.ResponseWriter) bool {
	if a.config.MailDir == nil {
		writeError(response, http.StatusNotFound, "mail_off", "Mail is not switched on.")
		return false
	}
	return true
}

func sendingLimitError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, adminstore.ErrUsualLimit):
		writeError(response, http.StatusConflict, "usual_limit", "That is already this person's usual limit.")
	case errors.Is(err, adminstore.ErrRaiseReason):
		writeError(response, http.StatusBadRequest, "invalid_limit_reason", "Raise a limit only when the person asked for it.")
	case errors.Is(err, adminstore.ErrRaiseWhilePaused):
		writeError(response, http.StatusConflict, "mail_paused", "Resume this person's outgoing mail before you raise the limit.")
	default:
		adminStoreError(response, err)
	}
}

func (a *api) adminSetSendingLimit(response http.ResponseWriter, request *http.Request) {
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionMailControl)
	if !ok || !a.requireMail(response) {
		return
	}
	var input sendingLimitRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if input.Hour < 1 || input.Hour > adminstore.SendingLimitHourMax || input.Day < input.Hour || input.Day > adminstore.SendingLimitDayMax {
		writeError(response, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("Choose 1 to %d people an hour, and at least as many a day, up to %d.", adminstore.SendingLimitHourMax, adminstore.SendingLimitDayMax))
		return
	}
	if input.Days < 1 || input.Days > adminstore.SendingLimitDaysMax {
		writeError(response, http.StatusBadRequest, "invalid_limit_length", fmt.Sprintf("Choose 1 to %d days.", adminstore.SendingLimitDaysMax))
		return
	}
	if !adminstore.SendingLimitReasons[input.Reason] {
		writeError(response, http.StatusBadRequest, "invalid_limit_reason", "Choose a reason from the list.")
		return
	}
	source, details, ok := checkStatement(response, input.Reason, input.Source, input.Details)
	if !ok {
		return
	}
	sender, ok := a.restrictionSender()
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "email_unavailable", "Email is not configured.")
		return
	}
	accountID := request.PathValue("accountID")
	err := a.config.Admin.SetSendingLimit(request.Context(), actor, accountID, a.adminIPHash(request), a.config.MailDir, adminstore.SendingLimitChange{
		Limit: maildir.RecipientLimits{Hour: input.Hour, Day: input.Day}, Days: input.Days,
		Reason: input.Reason, Source: source, HasDetails: details != "", StoredOnly: a.config.EmailSender == nil,
		Send: func(tx *sql.Tx, email string, news adminstore.SendingLimitNews) error {
			message := raisedLimitEmail(email, news, a.config.WebBaseURL)
			if news.Lowered {
				message = loweredLimitEmail(email, news, input.Reason, source, details, a.config.WebBaseURL)
			}
			return sender.SendAccountEmailTx(request.Context(), tx, noticeFor(accountID, message))
		},
	})
	if err != nil {
		sendingLimitError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) adminClearSendingLimit(response http.ResponseWriter, request *http.Request) {
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionMailControl)
	if !ok || !a.requireMail(response) {
		return
	}
	sender, ok := a.restrictionSender()
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "email_unavailable", "Email is not configured.")
		return
	}
	accountID := request.PathValue("accountID")
	if err := a.config.Admin.ClearSendingLimit(request.Context(), actor, accountID, a.adminIPHash(request), a.config.EmailSender == nil, func(tx *sql.Tx, email string) error {
		return sender.SendAccountEmailTx(request.Context(), tx, noticeFor(accountID, usualLimitEmail(email, a.config.WebBaseURL)))
	}); err != nil {
		adminStoreError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) adminPauseOutgoingMail(response http.ResponseWriter, request *http.Request) {
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionMailControl)
	if !ok || !a.requireMail(response) {
		return
	}
	var input outgoingPauseRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if !adminstore.OutgoingPauseHours[input.Hours] {
		writeError(response, http.StatusBadRequest, "invalid_pause_length", "Choose 1, 3, 12 or 24 hours.")
		return
	}
	if err := a.config.Admin.PauseOutgoingMail(request.Context(), actor, input.Hours, a.adminIPHash(request)); err != nil {
		adminStoreError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) adminResumeOutgoingMail(response http.ResponseWriter, request *http.Request) {
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionMailControl)
	if !ok || !a.requireMail(response) {
		return
	}
	if err := a.config.Admin.ResumeOutgoingMail(request.Context(), actor, a.adminIPHash(request)); err != nil {
		adminStoreError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) adminPeopleHeldBack(response http.ResponseWriter, request *http.Request) {
	actor, ok := a.requireAdminPermission(response, request, adminstore.PermissionUsersRead)
	if !ok || !a.requireMail(response) {
		return
	}
	page := 1
	if value := request.URL.Query().Get("page"); value != "" {
		number, err := strconv.Atoi(value)
		if err != nil || number < 1 || number > adminstore.HeldBackPagesMax {
			writeError(response, http.StatusBadRequest, "invalid_page", "Choose a page from the list.")
			return
		}
		page = number
	}
	people, more, err := a.config.Admin.PeopleHeldBack(request.Context(), actor, page, a.adminIPHash(request))
	if err != nil {
		adminReadError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"people": people, "more": more})
}

func recipientsText(limit maildir.RecipientLimits) string {
	return fmt.Sprintf("%d recipients outside Sesame in 60 minutes and %d in 24 hours", limit.Hour, limit.Day)
}

func loweredLimitEmail(to string, news adminstore.SendingLimitNews, reason, source, details, webBaseURL string) AccountEmail {
	return statementEmail(to, "Statement of reasons: your Sesame sending limit",
		"Your Sesame Mail address can now send to at most "+recipientsText(news.Limit)+". At least one of these numbers is below your usual limit. The limit covers outgoing mail only, applies worldwide and ends by itself on "+withheldEndText(news.Until)+". Any other restriction on your account stays in place.",
		reason, source, details, webBaseURL)
}

func sendingLimitEmail(to, subject, body, webBaseURL string) AccountEmail {
	return AccountEmail{
		Kind: "statement-of-reasons", To: to, Subject: subject, Body: body,
		ActionURL: strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
	}
}

func raisedLimitEmail(to string, news adminstore.SendingLimitNews, webBaseURL string) AccountEmail {
	return sendingLimitEmail(to, "Your Sesame sending limit until "+withheldEndText(news.Until),
		"Your Sesame Mail address has a sending limit of "+recipientsText(news.Limit)+". After "+withheldEndText(news.Until)+" your usual limit applies again. Any other restriction on your account stays in place, and an unconfirmed account cannot send outside Sesame.", webBaseURL)
}

func usualLimitEmail(to, webBaseURL string) AccountEmail {
	return sendingLimitEmail(to, "Your usual Sesame sending limit applies again",
		"The temporary sending limit on your Sesame Mail address has ended early, and your usual limit applies again. Any other restriction on your account stays in place. If you have a question, contact Sesame support at the link below.", webBaseURL)
}
