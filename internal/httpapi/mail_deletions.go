package httpapi

import (
	"net/http"

	"usesesame.app/backend/internal/maildir"
)

const maxMailLeftoversBodyBytes = 192 * 1024

type mailLeftoversRequest struct {
	Addresses []string `json:"addresses"`
}

func (a *api) mailInternalListDeletions(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	page, err := a.config.MailDir.ListDeletions(request.Context(), request.URL.Query().Get("after"))
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	writeJSON(response, http.StatusOK, page)
}

func (a *api) mailInternalForgetDeletion(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	if err := a.config.MailDir.ForgetDeletion(request.Context(), request.PathValue("deletionID")); err != nil {
		writeMailDirError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) mailInternalCountLeftovers(response http.ResponseWriter, request *http.Request) {
	if !a.requireMailInternalSecret(response, request) {
		return
	}
	var input mailLeftoversRequest
	if !decodeJSONBodyLimited(response, request, &input, "invalid_mail_request", "The mailbox list could not be read.", maxMailLeftoversBodyBytes) {
		return
	}
	if len(input.Addresses) > maildir.MaxLeftoverAddresses {
		writeMailDirError(response, maildir.ErrInvalidInput)
		return
	}
	counts, err := a.config.MailDir.CountLeftovers(request.Context(), input.Addresses)
	if err != nil {
		writeMailDirError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, counts)
}
