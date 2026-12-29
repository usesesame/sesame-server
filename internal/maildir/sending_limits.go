package maildir

import (
	"errors"
	"fmt"
	"time"
)

type RecipientLimits struct {
	Hour int64 `json:"hour"`
	Day  int64 `json:"day"`
}

type SendingLimits struct {
	NewFree, EstablishedFree, NewPlus, EstablishedPlus RecipientLimits
}

func DefaultSendingLimits() SendingLimits {
	return SendingLimits{
		NewFree:         RecipientLimits{Hour: 15, Day: 50},
		EstablishedFree: RecipientLimits{Hour: 30, Day: 150},
		NewPlus:         RecipientLimits{Hour: 30, Day: 150},
		EstablishedPlus: RecipientLimits{Hour: 60, Day: 500},
	}
}

func (limits SendingLimits) validate() error {
	for _, pair := range []RecipientLimits{limits.NewFree, limits.EstablishedFree, limits.NewPlus, limits.EstablishedPlus} {
		if pair.Hour < 1 || pair.Day < pair.Hour || pair.Day > 2147483647 {
			return errors.New("mail limits require a positive hourly limit and a daily limit at least as large, up to 2147483647")
		}
	}
	return nil
}

func (limits SendingLimits) forAccount(plus, established bool) RecipientLimits {
	switch {
	case plus && established:
		return limits.EstablishedPlus
	case plus:
		return limits.NewPlus
	case established:
		return limits.EstablishedFree
	default:
		return limits.NewFree
	}
}

func recipientLimitResponse(limit int64, window string) MTAHookResponse {
	return rejectHook(550, "5.7.1", fmt.Sprintf("Limit of %d external recipients in %s. Try later or ask Support for a higher limit.", limit, window))
}

const establishedAge = 7 * 24 * time.Hour
