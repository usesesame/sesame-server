package httpapi

import (
	"net/http"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

type syncLicenceGrantRequest struct {
	ExpiresAt *time.Time `json:"expiresAt"`
}

func (a *api) adminGrantSyncLicence(response http.ResponseWriter, request *http.Request) {
	accountID := request.PathValue("accountID")
	if accountID == "" || len(accountID) > 128 {
		a.notFound(response, request)
		return
	}
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionLicencesWrite)
	if !ok {
		return
	}
	var input syncLicenceGrantRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if input.ExpiresAt != nil {
		ends := input.ExpiresAt.UTC().Truncate(time.Second)
		if !ends.After(time.Now().UTC()) {
			writeError(response, http.StatusBadRequest, "invalid_licence_end", "A licence must end in the future, or leave the end date out.")
			return
		}
		input.ExpiresAt = &ends
	}
	if err := a.config.Admin.GrantSyncLicence(request.Context(), actor, accountID, input.ExpiresAt, a.adminIPHash(request)); err != nil {
		adminStoreError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (a *api) adminEndSyncLicence(response http.ResponseWriter, request *http.Request) {
	accountID := request.PathValue("accountID")
	if accountID == "" || len(accountID) > 128 {
		a.notFound(response, request)
		return
	}
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionLicencesWrite)
	if !ok {
		return
	}
	if err := a.config.Admin.EndSyncLicence(request.Context(), actor, accountID, a.adminIPHash(request)); err != nil {
		adminStoreError(response, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}
