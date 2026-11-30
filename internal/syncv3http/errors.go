package syncv3http

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"usesesame.app/backend/internal/syncsvc"
)

const (
	codeInvalid          = "sync_invalid"
	codeTooLarge         = "sync_too_large"
	codeSignatureInvalid = "sync_signature_invalid"
	codeForbidden        = "sync_forbidden"
	codeNotActivated     = "sync_not_activated"
	codeVaultNotFound    = "sync_vault_not_found"
	codeNotFound         = "sync_not_found"
	codeConflict         = "sync_conflict"
	codeReplayed         = "sync_replayed"
	codeVaultExists      = "sync_vault_exists"
	codeStorageLimit     = "sync_storage_limit_reached"
	codeUnavailable      = "sync_unavailable"
	codeServerFull       = "sync_server_full"
)

type errorSpec struct {
	status  int
	message string
}

var errorSpecs = map[string]errorSpec{
	codeInvalid:          {http.StatusBadRequest, "The sync request is invalid."},
	codeTooLarge:         {http.StatusRequestEntityTooLarge, "That sync request is too large."},
	codeSignatureInvalid: {http.StatusUnauthorized, "The sync request signature is invalid."},
	codeForbidden:        {http.StatusForbidden, "This device is not allowed to do that."},
	codeNotActivated:     {http.StatusForbidden, "This device has not activated its vault key yet."},
	codeVaultNotFound:    {http.StatusNotFound, "This account has no synced vault."},
	codeNotFound:         {http.StatusNotFound, "The requested sync record was not found."},
	codeConflict:         {http.StatusConflict, "Sync state changed. Fetch it again and retry."},
	codeReplayed:         {http.StatusConflict, "This sync request was already used."},
	codeVaultExists:      {http.StatusConflict, "This account already has a synced vault."},
	codeStorageLimit:     {http.StatusRequestEntityTooLarge, "This vault has reached its Sync storage limit."},
	codeUnavailable:      {http.StatusServiceUnavailable, "Sesame Sync is temporarily unavailable."},
	codeServerFull:       {http.StatusInsufficientStorage, "This server has run out of storage space."},
}

type errorResponse struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func serviceErrorCode(err error) string {
	switch {
	case errors.Is(err, syncsvc.ErrStorageFull):
		return codeServerFull
	case errors.Is(err, syncsvc.ErrSignature):
		return codeSignatureInvalid
	case errors.Is(err, syncsvc.ErrReplay):
		return codeReplayed
	case errors.Is(err, syncsvc.ErrNoVault):
		return codeVaultNotFound
	case errors.Is(err, syncsvc.ErrVaultExists):
		return codeVaultExists
	case errors.Is(err, syncsvc.ErrNotActivated):
		return codeNotActivated
	case errors.Is(err, syncsvc.ErrForbidden):
		return codeForbidden
	case errors.Is(err, syncsvc.ErrNotFound):
		return codeNotFound
	case errors.Is(err, syncsvc.ErrConflict):
		return codeConflict
	case errors.Is(err, syncsvc.ErrQuota):
		return codeStorageLimit
	case errors.Is(err, syncsvc.ErrInvalid):
		return codeInvalid
	default:
		return codeUnavailable
	}
}

func writeServiceError(response http.ResponseWriter, err error) {
	code := serviceErrorCode(err)
	if code == codeUnavailable || code == codeServerFull {
		slog.Error("sync request failed", "error", err)
	}
	writeError(response, code)
}

func WriteServerFull(response http.ResponseWriter) {
	writeError(response, codeServerFull)
}

func writeError(response http.ResponseWriter, code string) {
	spec, ok := errorSpecs[code]
	if !ok {
		code = codeUnavailable
		spec = errorSpecs[codeUnavailable]
	}
	writeJSON(response, spec.status, errorResponse{Error: errorBody{Code: code, Message: spec.message}})
}

var errNoTrailingField = errors.New("the response does not end with the expected empty string field")

func writeJSONWithTrailingBase64(response http.ResponseWriter, status int, value any, field string, trailing []byte) {
	encoded, err := json.Marshal(value)
	emptyField := `"` + field + `":""}`
	if err == nil && !bytes.HasSuffix(encoded, []byte(emptyField)) {
		err = errNoTrailingField
	}
	if err != nil {
		slog.Error("sync response encoding failed", "status", status, "error", err)
		writeError(response, codeUnavailable)
		return
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	encoder := base64.NewEncoder(base64.RawURLEncoding, response)
	_, err = response.Write(encoded[:len(encoded)-len(`"}`)])
	if err == nil {
		_, err = encoder.Write(trailing)
	}
	if err == nil {
		err = encoder.Close()
	}
	if err == nil {
		_, err = io.WriteString(response, "\"}\n")
	}
	if err != nil {
		slog.Error("sync response write failed", "status", status, "error", err)
	}
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(value); err != nil {
		slog.Error("sync response encoding failed", "status", status, "error", err)
	}
}
