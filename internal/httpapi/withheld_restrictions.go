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
	runningBody, undatedBody  string
	extendSubject, extendBody string
	endSubject, endBody       string
}

var withheldCopies = map[adminstore.Measure]withheldCopy{
	adminstore.MeasureSuspension: {
		startSubject:  "Your Sesame account is suspended until ",
		startBody:     "We have suspended your Sesame account and ended its active website sessions. This restriction applies worldwide and ends by itself on ",
		runningBody:   "We suspended your Sesame account on ",
		undatedBody:   "Your Sesame account is suspended, and we have no record of when that started",
		extendSubject: "Your Sesame account stays suspended until ",
		extendBody:    "We have extended the suspension of your Sesame account. This restriction applies worldwide",
		endSubject:    "Your Sesame account is no longer suspended",
		endBody:       "The suspension of your Sesame account has ended, and you can sign in again.",
	},
	adminstore.MeasureMailPause: {
		startSubject:  "Outgoing mail on your Sesame account is paused until ",
		startBody:     "We have paused outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide and ends by itself on ",
		runningBody:   "Mail sent to you still arrives, but we paused outgoing mail from your Sesame Mail address on ",
		undatedBody:   "Mail sent to you still arrives, but outgoing mail from your Sesame Mail address is paused, and we have no record of when that started",
		extendSubject: "Outgoing mail on your Sesame account stays paused until ",
		extendBody:    "We have extended the pause on outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide",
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

func withheldRunningEmail(measure adminstore.Measure, started, until time.Time, webBaseURL string) AccountEmail {
	text, end := withheldCopies[measure], withheldEndText(until)
	running := text.undatedBody
	if !started.IsZero() {
		running = text.runningBody + withheldEndText(started)
	}
	return withheldEmail(text.startSubject+end, webBaseURL, running+". This restriction applies worldwide and ends by itself on "+end+". If it has to last longer, we will tell you the new end.", withheldDecision, withheldContest)
}

func withheldExtendedEmail(measure adminstore.Measure, started, until time.Time, webBaseURL string) AccountEmail {
	text, end := withheldCopies[measure], withheldEndText(until)
	extended := text.extendBody
	if !started.IsZero() {
		extended += " and started on " + withheldEndText(started)
	}
	return withheldEmail(text.extendSubject+end, webBaseURL, extended+". It now ends by itself on "+end+". We can extend it more than once, and there is no fixed total limit.", withheldDecision, withheldContest)
}

func withheldEndedEmail(measure adminstore.Measure, webBaseURL string) AccountEmail {
	text := withheldCopies[measure]
	return withheldEmail(text.endSubject, webBaseURL, text.endBody, "You can still ask for a review of the decision through Sesame support at the link below. "+statementRedress)
}

func WithheldRestrictionNews(sender EmailSender, webBaseURL string) adminstore.RestrictionTeller {
	return func(ctx context.Context, tx *sql.Tx, accountID string, news adminstore.RestrictionNews) (bool, error) {
		message := withheldMessage(accountID, news.Measure, withheldRunningEmail(news.Measure, news.Started, news.Until, webBaseURL))
		if news.Ended {
			message = noticeFor(accountID, withheldEndedEmail(news.Measure, webBaseURL))
		}
		if transactional, ok := sender.(TransactionalEmailSender); ok {
			if err := transactional.SendAccountEmailTx(ctx, tx, message); err != nil {
				return false, err
			}
			addresses, err := accounts.NoticeAddresses(ctx, tx, accountID)
			return len(addresses) > 0, err
		}
		_, err := accounts.RecordNotice(ctx, tx, accounts.NoticeEntry{AccountID: accountID, Kind: message.Kind, Subject: message.Subject, Body: message.Body, SuspensionReason: message.SuspensionReason})
		return false, err
	}
}

func (a *api) withheldSender(response http.ResponseWriter) (TransactionalEmailSender, bool) {
	if !a.config.LiftsEndedRestrictions {
		writeError(response, http.StatusServiceUnavailable, "background_jobs_off", "Background jobs are off on this server, so nothing would end this restriction.")
		return nil, false
	}
	sender, transactional := a.config.EmailSender.(TransactionalEmailSender)
	if !transactional {
		writeError(response, http.StatusServiceUnavailable, "email_unavailable", "Email is not configured, so the person can't be told.")
	}
	return sender, transactional
}

func withheldMessage(accountID string, measure adminstore.Measure, email AccountEmail) AccountEmail {
	message := noticeFor(accountID, email)
	if measure == adminstore.MeasureSuspension {
		message.SuspensionReason = adminstore.ReasonWithheld
	}
	return message
}

func sendWithheld(ctx context.Context, tx *sql.Tx, sender TransactionalEmailSender, accountID string, measure adminstore.Measure, email AccountEmail) error {
	return sender.SendAccountEmailTx(ctx, tx, withheldMessage(accountID, measure, email))
}

func (a *api) withheldNotice(response http.ResponseWriter, request *http.Request, accountID string, measure adminstore.Measure, until time.Time) (adminstore.RestrictionNotice, bool) {
	sender, ok := a.withheldSender(response)
	if !ok {
		return adminstore.RestrictionNotice{}, false
	}
	until = until.UTC().Truncate(time.Minute)
	return adminstore.RestrictionNotice{Until: until, Send: func(tx *sql.Tx, _ string) error {
		return sendWithheld(request.Context(), tx, sender, accountID, measure, withheldStartEmail(measure, until, a.config.WebBaseURL))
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
		sender, ok := a.withheldSender(response)
		if !ok {
			return
		}
		until := input.EndsAt.UTC().Truncate(time.Minute)
		extension := adminstore.RestrictionExtension{Until: until, Send: func(tx *sql.Tx, started time.Time) error {
			return sendWithheld(request.Context(), tx, sender, accountID, measure, withheldExtendedEmail(measure, started, until, a.config.WebBaseURL))
		}}
		if err := a.config.Admin.ExtendWithheldRestriction(request.Context(), actor, accountID, measure, a.adminIPHash(request), extension); err != nil {
			adminStoreError(response, err)
			return
		}
		response.WriteHeader(http.StatusNoContent)
	}
}
