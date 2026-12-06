package httpapi

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

type abuseReportInput struct {
	Email           string          `json:"email"`
	ReportedAddress string          `json:"reportedAddress"`
	Kind            string          `json:"kind"`
	Details         string          `json:"details"`
	Headers         string          `json:"headers,omitempty"`
	Work            *workProofInput `json:"work,omitempty"`
}

var abuseKinds = map[string]struct {
	label    string
	priority adminstore.TicketPriority
}{
	"spam":        {"Spam", adminstore.PriorityNormal},
	"phishing":    {"Phishing", adminstore.PriorityHigh},
	"malware":     {"Malware", adminstore.PriorityHigh},
	"harassment":  {"Harassment", adminstore.PriorityHigh},
	"child_abuse": {"Child sexual abuse material", adminstore.PriorityUrgent},
	"other":       {"Other", adminstore.PriorityNormal},
}

const (
	abuseDetailsMin = 10
	abuseDetailsMax = 4000
	abuseHeadersMax = 3500
)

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
	email, validEmail := normalizedEmail(input.Email)
	reported, validReported := normalizedEmail(input.ReportedAddress)
	kind, knownKind := abuseKinds[strings.TrimSpace(input.Kind)]
	details := strings.TrimSpace(input.Details)
	headers := strings.TrimSpace(input.Headers)
	detailsLength := utf8.RuneCountInString(details)
	if !validEmail || !validReported || !knownKind || detailsLength < abuseDetailsMin || detailsLength > abuseDetailsMax || utf8.RuneCountInString(headers) > abuseHeadersMax {
		writeError(response, http.StatusBadRequest, "invalid_abuse_report", "Add your email, the address you are reporting, what happened and 10 to 4,000 characters of details. Headers can be up to 3,500 characters.")
		return
	}
	if !a.spendWorkProof(response, request, "abuse-report", input.Work) {
		return
	}
	if !a.allowIdentityFromClient(response, request, "abuse-report", email, 5, 24*time.Hour) {
		return
	}
	message := "Reported address: " + reported + "\nKind: " + kind.label + "\n\n" + details
	if headers != "" {
		message += "\n\nHeaders:\n" + headers
	}
	subject := "Abuse report: " + kind.label
	id, err := store.CreateSupportRequest(request.Context(), accounts.SupportRequest{
		Email: email, Subject: subject, Message: message,
		Category: string(adminstore.CategoryAbuse), Priority: string(kind.priority),
	})
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "abuse_report_unavailable", "Reports are temporarily unavailable. Try again later.")
		return
	}
	receipt := a.identityWithinBudget(request, "abuse-report-receipt", email, 5, 24*time.Hour)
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
	if receipt {
		messages = append(messages, AccountEmail{
			Kind:      "support-receipt",
			To:        email,
			Subject:   "Sesame received your abuse report",
			Body:      "Your report reference is " + reference + ". We review every report and may contact you if we need more detail.",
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
