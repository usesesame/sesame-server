package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/workproof"
)

type workProofInput struct {
	Challenge string `json:"challenge"`
	Counter   string `json:"counter"`
}

type workChallengeRequest struct {
	Purpose string `json:"purpose"`
}

type workChallengeSpender interface {
	SpendWorkChallenge(context.Context, []byte, time.Time) error
}

const (
	DefaultRegisterWorkBits    = 18
	DefaultAbuseReportWorkBits = 16
	WorkProofOff               = -1
)

func (a *api) workBits(purpose string) int {
	switch purpose {
	case "register", "username-check":
		return configuredWorkBits(a.config.RegisterWorkBits, DefaultRegisterWorkBits)
	case "abuse-report":
		return configuredWorkBits(a.config.AbuseReportWorkBits, DefaultAbuseReportWorkBits)
	default:
		return -1
	}
}

func configuredWorkBits(configured, fallback int) int {
	switch {
	case configured == 0:
		return fallback
	case configured < 0:
		return 0
	default:
		return configured
	}
}

func (a *api) issueWorkChallenge(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "work-challenge", 30, time.Minute) {
		return
	}
	var input workChallengeRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_work_challenge", "The check could not be started.") {
		return
	}
	bits := a.workBits(input.Purpose)
	if bits < 0 {
		writeError(response, http.StatusBadRequest, "invalid_work_challenge", "The check could not be started.")
		return
	}
	if bits == 0 {
		writeJSON(response, http.StatusOK, map[string]any{"required": false})
		return
	}
	challenge, err := workproof.Issue(workproof.DeriveKey(a.config.AdminIPPepper), input.Purpose, bits, time.Now())
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "work_challenge_unavailable", "The check is temporarily unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"required":  true,
		"challenge": challenge.Token,
		"bits":      challenge.Bits,
		"expiresAt": challenge.ExpiresAt,
	})
}

func (a *api) spendWorkProof(response http.ResponseWriter, request *http.Request, purpose string, input *workProofInput) bool {
	bits := a.workBits(purpose)
	if bits == 0 {
		return true
	}
	if bits < 0 || input == nil || input.Challenge == "" || input.Counter == "" {
		writeError(response, http.StatusBadRequest, "work_required", "The check did not finish. Try again.")
		return false
	}
	spent, err := workproof.Verify(workproof.DeriveKey(a.config.AdminIPPepper), input.Challenge, input.Counter, purpose, bits, time.Now())
	if err != nil {
		writeError(response, http.StatusBadRequest, "work_required", "The check did not finish. Try again.")
		return false
	}
	store, ok := a.config.Accounts.(workChallengeSpender)
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "work_challenge_unavailable", "The check is temporarily unavailable.")
		return false
	}
	if err := store.SpendWorkChallenge(request.Context(), spent.Digest, spent.ExpiresAt); err != nil {
		if errors.Is(err, accounts.ErrWorkChallengeSpent) {
			writeError(response, http.StatusBadRequest, "work_required", "The check did not finish. Try again.")
			return false
		}
		writeError(response, http.StatusServiceUnavailable, "work_challenge_unavailable", "The check is temporarily unavailable.")
		return false
	}
	return true
}
