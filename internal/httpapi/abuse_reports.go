package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
)

type abuseReportInput struct {
	Name            string          `json:"name,omitempty"`
	Email           string          `json:"email,omitempty"`
	ReportedAddress string          `json:"reportedAddress"`
	Kind            string          `json:"kind"`
	Details         string          `json:"details"`
	Headers         string          `json:"headers,omitempty"`
	BonaFide        bool            `json:"bonaFide"`
	Work            *workProofInput `json:"work,omitempty"`
}

var abuseKinds = map[string]struct {
	label         string
	priority      adminstore.TicketPriority
	emailOptional bool
}{
	"danger":      {"Someone is in danger", adminstore.PriorityUrgent, true},
	"spam":        {"Spam", adminstore.PriorityNormal, false},
	"phishing":    {"Phishing", adminstore.PriorityHigh, false},
	"malware":     {"Malware", adminstore.PriorityHigh, false},
	"harassment":  {"Harassment", adminstore.PriorityHigh, false},
	"child_abuse": {"Child sexual abuse material", adminstore.PriorityUrgent, true},
	"other":       {"Other", adminstore.PriorityNormal, false},
}

const (
	abuseNameMax            = 120
	abuseDetailsMin         = 10
	abuseDetailsMax         = 4000
	abuseHeadersMax         = 3500
	abuseDecisionSummaryMin = 10
	abuseDecisionSummaryMax = 2000
	statementDetailsMax     = 1500
)

var errDecisionEmailUnavailable = errors.New("decision email sender unavailable")

var statementSources = map[string]bool{
	"":               true,
	"notice":         true,
	"own_initiative": true,
}

func (a *api) createAbuseReport(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "abuse-report", 5, time.Hour) {
		return
	}
	store, ok := a.accountSecurity(response)
	if !ok {
		return
	}
	var input abuseReportInput
	if !decodeJSONBodyWith(response, request, &input, "invalid_abuse_report", "The report could not be read.") {
		return
	}
	name := strings.TrimSpace(input.Name)
	validName := utf8.RuneCountInString(name) <= abuseNameMax && !hasControlRune(name)
	kindKey := strings.TrimSpace(input.Kind)
	kind, knownKind := abuseKinds[kindKey]
	rawEmail := strings.TrimSpace(input.Email)
	email := ""
	validEmail := false
	if rawEmail == "" {
		validEmail = kind.emailOptional
	} else {
		email, validEmail = normalizedEmail(rawEmail)
	}
	reported, validReported := normalizedEmail(input.ReportedAddress)
	details := strings.TrimSpace(input.Details)
	headers := strings.TrimSpace(input.Headers)
	detailsLength := utf8.RuneCountInString(details)
	hasNul := strings.ContainsRune(details, '\x00') || strings.ContainsRune(headers, '\x00')
	if !validName || !validEmail || !validReported || !knownKind || !input.BonaFide || hasNul || detailsLength < abuseDetailsMin || detailsLength > abuseDetailsMax || utf8.RuneCountInString(headers) > abuseHeadersMax {
		writeError(response, http.StatusBadRequest, "invalid_abuse_report", "Confirm the good-faith statement and add the address you are reporting, what happened, 10 to 4,000 characters of details, and your email unless someone is in danger or you are reporting child sexual abuse material. Name can be up to 120 characters and headers up to 3,500 characters.")
		return
	}
	if !a.spendWorkProof(response, request, "abuse-report", input.Work) {
		return
	}
	if email != "" && !a.allowIdentityFromClient(response, request, "abuse-report", email, 5, 24*time.Hour) {
		return
	}
	var messageBuilder strings.Builder
	if name != "" {
		messageBuilder.WriteString("Reporter name: ")
		messageBuilder.WriteString(name)
		messageBuilder.WriteString("\n")
	}
	messageBuilder.WriteString("Reported address: ")
	messageBuilder.WriteString(reported)
	messageBuilder.WriteString("\nKind: ")
	messageBuilder.WriteString(kind.label)
	messageBuilder.WriteString("\nGood-faith confirmation: confirmed\n\n")
	messageBuilder.WriteString(details)
	if headers != "" {
		messageBuilder.WriteString("\n\nHeaders:\n")
		messageBuilder.WriteString(headers)
	}
	subject := "Abuse report: " + kind.label
	id, err := store.CreateSupportRequest(request.Context(), accounts.SupportRequest{
		Email: email, Subject: subject, Message: messageBuilder.String(),
		Category: string(adminstore.CategoryAbuse), Priority: string(kind.priority),
	})
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "abuse_report_unavailable", "Reports are temporarily unavailable. Try again later.")
		return
	}
	receipt := email != "" && a.identityWithinBudget(request, "abuse-report-receipt", email, 5, 24*time.Hour)
	for _, message := range a.abuseReportEmails(id, email, receipt, kind.priority == adminstore.PriorityUrgent) {
		if err := a.config.EmailSender.SendAccountEmail(request.Context(), message); err != nil {
			requestLog(request.Context()).Error("Sesame abuse report email could not be queued", "kind", message.Kind, "error", err)
		}
	}
	writeJSON(response, http.StatusAccepted, map[string]any{"reference": id})
}

func (a *api) abuseReportEmails(reference, email string, receipt, urgent bool) []AccountEmail {
	if a.config.EmailSender == nil {
		return nil
	}
	var messages []AccountEmail
	if receipt && email != "" {
		messages = append(messages, AccountEmail{
			Kind:      "support-receipt",
			To:        email,
			Subject:   "Sesame received your abuse report",
			Body:      "Your report reference is " + reference + ". We review every report and will email you our decision.",
			ActionURL: strings.TrimRight(a.config.WebBaseURL, "/") + "/support",
			ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
		})
	}
	if notice, ok := a.supportStaffNotice(reference, string(adminstore.CategoryAbuse)); ok {
		if urgent {
			notice.Subject = "Urgent Sesame abuse report"
			notice.Body = "Abuse report " + reference + " is marked urgent. Read it first."
		}
		messages = append(messages, notice)
	}
	return messages
}

var warningSentences = map[string]string{
	"spam":       "We received reports that your Sesame account sent spam.",
	"phishing":   "We received reports that your Sesame account sent phishing mail.",
	"malware":    "We received reports that your Sesame account sent malware.",
	"harassment": "We received reports that your Sesame account was used to harass someone.",
	"terms":      "We found that your Sesame account broke the Sesame Terms of Use.",
}

func abuseWarningEmail(to, reason, webBaseURL string) AccountEmail {
	return AccountEmail{
		Kind:      "abuse-warning",
		To:        to,
		Subject:   "A warning about your Sesame account",
		Body:      warningSentences[reason] + " If it happens again, we may pause your outgoing mail or suspend the account. If you think this is a mistake, contact Sesame support.",
		ActionURL: strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
	}
}

var abuseDecisionHeadlines = map[string]string{
	"action_taken": "We took action after reviewing your abuse report.",
	"no_action":    "We reviewed your abuse report and did not take action on the reported account.",
	"referred":     "We reviewed your abuse report and referred the matter to the competent authorities.",
}

func abuseDecisionTicketBody(outcome, summary string) string {
	return "Decision: " + abuseDecisionHeadlines[outcome] + "\n\n" + summary
}

func singleLineEmailText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func abuseDecisionEmail(reference, to, outcome, summary, webBaseURL, messageID string) AccountEmail {
	parts := []string{
		"Report reference: " + reference + ". " + abuseDecisionHeadlines[outcome],
		singleLineEmailText(summary),
		"A person reviewed your report and made this decision without automated decision-making.",
		"How to seek redress: contact Sesame support at the link below and quote reference " + reference + " if you want us to review this decision again. " + statementRedress,
	}
	return AccountEmail{
		Kind:             "abuse-decision",
		To:               to,
		Subject:          "Decision on your Sesame abuse report " + reference,
		Body:             strings.Join(parts, "\n\n"),
		ActionURL:        strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt:        time.Now().UTC().Add(30 * 24 * time.Hour),
		SupportMessageID: messageID,
	}
}

var statementGrounds = map[string]string{
	"abuse":            "Ground: Sesame Terms of Use, prohibition on spam, phishing, malware, harassment and illegal use. Your account activity was found to be incompatible with these terms or applicable law.",
	"account_takeover": "Ground: Sesame Terms of Use, account security protection. Your account was restricted to protect it against suspected unauthorised access.",
	"payment_fraud":    "Ground: Sesame Terms of Use, payment integrity and fraud rules. Your account was restricted because of suspected payment fraud.",
	"person_asked":     "Ground: account holder request. This restriction was applied at your request.",
}

func statementOfReasonsEmail(to string, measure adminstore.Measure, reason, source, details, webBaseURL string) AccountEmail {
	subject := "Statement of reasons: your Sesame account was suspended"
	measureParagraph := "We have suspended your Sesame account and ended its active website sessions. This restriction applies worldwide and lasts until we review your account and lift it."
	if measure == adminstore.MeasureMailPause {
		subject = "Statement of reasons: outgoing mail was paused on your Sesame account"
		measureParagraph = "We have paused outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide and lasts until we review your account and lift it."
	}
	return statementEmail(to, subject, measureParagraph, reason, source, details, webBaseURL)
}

func statementEmail(to, subject, measureParagraph, reason, source, details, webBaseURL string) AccountEmail {
	sourceParagraph := "This decision followed our own review of account activity."
	if reason == "person_asked" {
		sourceParagraph = "This action followed a request from the account holder."
	} else if source == "notice" {
		sourceParagraph = "This decision followed an abuse notice submitted to Sesame under Article 16 of the Digital Services Act."
	}
	parts := []string{
		measureParagraph,
		statementGrounds[reason],
		sourceParagraph,
	}
	if cleanDetails := singleLineEmailText(details); cleanDetails != "" {
		parts = append(parts, "Facts and circumstances relied on: "+cleanDetails)
	}
	parts = append(parts,
		"A person reviewed this case and made this decision without automated decision-making.",
		"How to contest this decision: contact Sesame support at the link below to ask for a review. "+statementRedress,
	)
	return AccountEmail{
		Kind:      "statement-of-reasons",
		To:        to,
		Subject:   subject,
		Body:      strings.Join(parts, "\n\n"),
		ActionURL: strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
	}
}

const statementRedress = "You may also lodge a complaint with the Communications Regulatory Authority of the Republic of Lithuania (RRT), Lithuania's Digital Services Coordinator, or the Digital Services Coordinator in your EU Member State, and you have the right to seek judicial redress before a competent court."

func automatedPauseStatementEmail(to, limit, webBaseURL string) AccountEmail {
	return AccountEmail{
		Kind:    "statement-of-reasons",
		To:      to,
		Subject: "Statement of reasons: outgoing mail was paused on your Sesame account",
		Body: strings.Join([]string{
			"We have paused outgoing mail from your Sesame Mail address. Mail sent to you still arrives. This restriction applies worldwide and lasts until we review your account and lift it.",
			"Ground: Sesame Terms of Use, prohibition on spam and on mail that harms recipients or the mail service.",
			"Facts and circumstances relied on: " + limit,
			"This decision was made automatically by Sesame's sending limits. No person reviewed it before it took effect.",
			"How to contest this decision: contact Sesame support at the link below and a person will review it. " + statementRedress,
		}, "\n\n"),
		ActionURL: strings.TrimRight(webBaseURL, "/") + "/support",
		ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
	}
}

func (a *api) queueAutomatedPauseStatement(sender TransactionalEmailSender) maildir.PauseNotifier {
	return func(ctx context.Context, tx *sql.Tx, pause maildir.AutomatedPause) error {
		if strings.TrimSpace(pause.AccountID) == "" || strings.TrimSpace(pause.Limit) == "" {
			return errors.New("pause statement needs an account and a limit")
		}
		return sender.SendAccountEmailTx(ctx, tx, noticeFor(pause.AccountID, automatedPauseStatementEmail(pause.Email, pause.Limit, a.config.WebBaseURL)))
	}
}

func hasControlRune(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
