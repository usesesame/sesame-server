package stripe

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const SignatureTolerance = 300 * time.Second

var (
	ErrInvalidSignature = errors.New("the webhook signature is not valid")
	ErrInvalidEvent     = errors.New("the webhook event could not be read")
	eventTypePattern    = regexp.MustCompile(`^[a-z0-9_.]{1,128}$`)
	objectKindPattern   = regexp.MustCompile(`^[a-z_.]{1,64}$`)
)

func VerifySignature(header string, body []byte, secret string, now time.Time) error {
	var timestamp string
	var signatures [][]byte
	for _, part := range strings.Split(header, ",") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch name {
		case "t":
			if timestamp != "" {
				return ErrInvalidSignature
			}
			timestamp = value
		case "v1":
			decoded, err := hex.DecodeString(value)
			if err == nil && len(decoded) == sha256.Size {
				signatures = append(signatures, decoded)
			}
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || len(signatures) == 0 {
		return ErrInvalidSignature
	}
	skew := now.Sub(time.Unix(seconds, 0))
	if skew > SignatureTolerance || skew < -SignatureTolerance {
		return ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := mac.Sum(nil)
	matched := 0
	for _, candidate := range signatures {
		matched |= subtle.ConstantTimeCompare(expected, candidate)
	}
	if matched != 1 {
		return ErrInvalidSignature
	}
	return nil
}

type WebhookEvent struct {
	ID         string
	Type       string
	Livemode   bool
	ObjectID   string
	ObjectKind string
}

func ParseEvent(body []byte) (WebhookEvent, error) {
	var raw struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Livemode bool   `json:"livemode"`
		Data     struct {
			Object struct {
				ID     string `json:"id"`
				Object string `json:"object"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return WebhookEvent{}, ErrInvalidEvent
	}
	if !idPattern.MatchString(raw.ID) || !eventTypePattern.MatchString(raw.Type) {
		return WebhookEvent{}, ErrInvalidEvent
	}
	if raw.Data.Object.ID == "" {
		return WebhookEvent{ID: raw.ID, Type: raw.Type, Livemode: raw.Livemode}, nil
	}
	if !idPattern.MatchString(raw.Data.Object.ID) || !objectKindPattern.MatchString(raw.Data.Object.Object) {
		return WebhookEvent{}, ErrInvalidEvent
	}
	return WebhookEvent{ID: raw.ID, Type: raw.Type, Livemode: raw.Livemode, ObjectID: raw.Data.Object.ID, ObjectKind: raw.Data.Object.Object}, nil
}
