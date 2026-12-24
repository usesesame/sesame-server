package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

type extendRestrictionRequest struct {
	EndsAt time.Time `json:"endsAt"`
}

var withheldRefusals = []struct {
	err     error
	status  int
	code    string
	message string
}{
	{adminstore.ErrOwnerOnly, http.StatusForbidden, "owner_only_restriction", "Only the owner can set, change, extend or lift this restriction."},
	{adminstore.ErrRestrictionEnd, http.StatusBadRequest, "invalid_restriction_end", "Choose a later end, at most 48 hours from now at first and 30 days from now when you extend it."},
	{adminstore.ErrRestrictionActive, http.StatusConflict, "restriction_active", "This account already has this restriction. Lift it first, or extend it if its reason is withheld."},
	{adminstore.ErrNoWithheldToExtend, http.StatusConflict, "nothing_to_extend", "No restriction without a reason is active here, so there is nothing to extend."},
}

const (
	withheldDecision = "A person made this decision, and we can't give you the reason now. A reason is sometimes withheld for a security check, someone's safety or a legal duty."
	withheldContest  = "How to contest this decision: contact Sesame support at the link below to ask for a review. " + statementRedress
)

type withheldCopy struct {
	startSubject, startBody   string
	extendSubject, extendBody string
	endSubject, endBody       string
}

var withheldCopies = map[adminstore.Measure]withheldCopy{
	adminstore.MeasureSuspension: {
		startSubject:  "Your Sesame account is suspended until ",
		startBody:     "We have suspended your Sesame account and ended its active website sessions. This restriction applies worldwide and ends by itself on ",
		extendSubject: "Your Sesame account stays suspended until ",
		extendBody:    "We have extended the suspension of your Sesame account. This restriction applies worldwide and now ends by itself on ",
		endSubject:    "Your Sesame account is no longer suspended",
		endBody:       "The suspension of your Sesame account has ended, and you can sign in again.",
	},
	adminstore.MeasureMailPause: {
		startSubject:  "Outgoing mail on your Sesame account is paused until ",
		startBody:     "We have paused outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide and ends by itself on ",
		extendSubject: "Outgoing mail on your Sesame account stays paused until ",
		extendBody:    "We have extended the pause on outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide and now ends by itself on ",
		endSubject:    "Outgoing mail on your Sesame account is no longer paused",
		endBody:       "The pause on outgoing mail from your Sesame Mail address has ended.",
	},
}

func withheldEndText(until time.Time) string {
	return until.UTC().Format("2 January 2006 at 15:04 UTC")
}

func withheldEmail(subject, webBaseURL string, paragraphs ...string) AccountEmail {
	return AccountEmail{
		Kind:      "statement-of-reasons",
		Subject:   subject,
		Body:      strings.Join(paragraphs, "\n\n"),
		ActionURL: strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
	}
}

func withheldStartEmail(measure adminstore.Measure, until time.Time, webBaseURL string) AccountEmail {
	text, end := withheldCopies[measure], withheldEndText(until)
	return withheldEmail(text.startSubject+end, webBaseURL, text.startBody+end+". If it has to last longer, we will tell you the new end.", withheldDecision, withheldContest)
}

func withheldExtendedEmail(measure adminstore.Measure, until time.Time, webBaseURL string) AccountEmail {
	text, end := withheldCopies[measure], withheldEndText(until)
	return withheldEmail(text.extendSubject+end, webBaseURL, text.extendBody+end+".", withheldDecision, withheldContest)
}

func withheldEndedEmail(measure adminstore.Measure, webBaseURL string) AccountEmail {
	text := withheldCopies[measure]
	return withheldEmail(text.endSubject, webBaseURL, text.endBody, "You can still ask for a review of the decision through Sesame support at the link below. "+statementRedress)
}

func WithheldRestrictionEnded(sender EmailSender, webBaseURL string) adminstore.RestrictionTeller {
	return func(ctx context.Context, tx *sql.Tx, accountID string, measure adminstore.Measure) error {
		message := noticeFor(accountID, withheldEndedEmail(measure, webBaseURL))
		if transactional, ok := sender.(TransactionalEmailSender); ok {
			return transactional.SendAccountEmailTx(ctx, tx, message)
		}
		_, err := accounts.RecordNotice(ctx, tx, accounts.NoticeEntry{AccountID: accountID, Kind: message.Kind, Subject: message.Subject, Body: message.Body})
		return err
	}
}

func (a *api) liftNotice(request *http.Request, accountID string, measure adminstore.Measure) adminstore.RestrictionNotice {
	tell := WithheldRestrictionEnded(a.config.EmailSender, a.config.WebBaseURL)
	return adminstore.RestrictionNotice{Send: func(tx *sql.Tx, _ string) error {
		return tell(request.Context(), tx, accountID, measure)
	}}
}

func (a *api) withheldNotice(response http.ResponseWriter, request *http.Request, accountID string, measure adminstore.Measure, until time.Time, write func(adminstore.Measure, time.Time, string) AccountEmail) (adminstore.RestrictionNotice, bool) {
	sender, transactional := a.config.EmailSender.(TransactionalEmailSender)
	if !transactional {
		writeError(response, http.StatusServiceUnavailable, "email_unavailable", "Email is not configured, so the person can't be told.")
		return adminstore.RestrictionNotice{}, false
	}
	until = until.UTC().Truncate(time.Minute)
	return adminstore.RestrictionNotice{Until: until, Send: func(tx *sql.Tx, _ string) error {
		message := noticeFor(accountID, write(measure, until, a.config.WebBaseURL))
		if measure == adminstore.MeasureSuspension {
			message.SuspensionReason = adminstore.ReasonWithheld
		}
		return sender.SendAccountEmailTx(request.Context(), tx, message)
	}}, true
}

func (a *api) adminExtendRestriction(measure adminstore.Measure) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		accountID := request.PathValue("accountID")
		actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionUsersManage)
		if !ok {
			return
		}
		var input extendRestrictionRequest
		if !decodeAdminJSON(response, request, &input) {
			return
		}
		notice, ok := a.withheldNotice(response, request, accountID, measure, input.EndsAt, withheldExtendedEmail)
		if !ok {
			return
		}
		if err := a.config.Admin.ExtendWithheldRestriction(request.Context(), actor, accountID, measure, a.adminIPHash(request), notice); err != nil {
			adminStoreError(response, err)
			return
		}
		response.WriteHeader(http.StatusNoContent)
	}
}
