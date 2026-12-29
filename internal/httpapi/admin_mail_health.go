package httpapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/mailhealth"
)

const mailHealthAuthHeader = "X-Sesame-Mail-Health-Secret"

func (c Config) recordsMailHealth() bool {
	return c.DeploymentProfile == DeploymentProfileProject && c.MailDir != nil && c.MailHealth != nil && c.MailHealthSecret != ""
}

func (a *api) mailInternalRecordHealth(response http.ResponseWriter, request *http.Request) {
	if !a.config.recordsMailHealth() {
		writeError(response, http.StatusNotFound, "mail_health_off", "Mail health readings are not switched on.")
		return
	}
	if !secretMatches(a.config.MailHealthSecret, request.Header.Get(mailHealthAuthHeader)) {
		writeError(response, http.StatusUnauthorized, "unauthorized", "Mail health credentials are invalid.")
		return
	}
	if mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeError(response, http.StatusUnsupportedMediaType, "json_required", "Send the reading as JSON.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, mailhealth.MaxBodyBytes))
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_mail_health", "The reading could not be read.")
		return
	}
	reading, err := mailhealth.Parse(body, time.Now())
	if err == nil {
		err = a.config.MailHealth.Record(request.Context(), reading)
	}
	switch {
	case err == nil:
		response.WriteHeader(http.StatusNoContent)
	case errors.Is(err, mailhealth.ErrInvalid):
		writeError(response, http.StatusBadRequest, "invalid_mail_health", "The reading is not in the expected form.")
	case errors.Is(err, mailhealth.ErrStale):
		writeError(response, http.StatusConflict, "stale_mail_health", "The reading is not newer than the last one or its clock is wrong.")
	default:
		requestLog(request.Context()).Error("Sesame could not record a mail health reading", "error", err)
		writeError(response, http.StatusServiceUnavailable, "mail_health_unavailable", "The reading could not be saved.")
	}
}

func (a *api) adminMailHealth(response http.ResponseWriter, request *http.Request) {
	if _, ok := a.requireAdminPermission(response, request, adminstore.PermissionSystemRead); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 2*time.Second)
	defer cancel()
	answer := map[string]any{"configured": false}
	if a.config.MailDir != nil {
		pause, err := a.config.MailDir.OutgoingPause(ctx)
		if err != nil {
			requestLog(request.Context()).Error("Sesame admin could not read the pause on outgoing mail", "error", err)
			writeError(response, http.StatusServiceUnavailable, "mail_health_unavailable", "Mail health could not be loaded.")
			return
		}
		answer["outgoingPause"] = pause
	}
	if !a.config.recordsMailHealth() {
		writeJSON(response, http.StatusOK, answer)
		return
	}
	report, err := a.config.MailHealth.Report(ctx, time.Now())
	if err != nil {
		requestLog(request.Context()).Error("Sesame admin could not read the mail health", "error", err)
		writeError(response, http.StatusServiceUnavailable, "mail_health_unavailable", "Mail health could not be loaded.")
		return
	}
	answer["configured"], answer["current"], answer["deletions"], answer["hours"] = true, report.Current, report.Deletions, report.Hours
	writeJSON(response, http.StatusOK, answer)
}
