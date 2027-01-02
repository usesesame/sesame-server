package authkit

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

const (
	UnreadableText    = "This text cannot be read"
	textSealerKeyInfo = "sesame-stored-text-v1"
)

var ErrTextUnreadable = errors.New("stored text cannot be read with the configured key")

type TextSealer struct {
	key             []byte
	keyConfirmed    func(context.Context) (bool, error)
	addresses       cipher.AEAD
	addressNonceKey []byte
	sealsAddresses  bool
}

func NewTextSealer(deploymentKey []byte, keyConfirmed func(context.Context) (bool, error)) (*TextSealer, error) {
	if len(deploymentKey) != 32 {
		return nil, errors.New("text sealer: the deployment key must be 32 bytes")
	}
	key, err := hkdf.Key(sha256.New, deploymentKey, nil, textSealerKeyInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("text sealer: %w", err)
	}
	addressKey, err := hkdf.Key(sha256.New, deploymentKey, nil, addressKeyInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("text sealer: %w", err)
	}
	addresses, err := newGCM(addressKey)
	if err != nil {
		return nil, fmt.Errorf("text sealer: %w", err)
	}
	nonceKey, err := hkdf.Key(sha256.New, deploymentKey, nil, addressNonceInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("text sealer: %w", err)
	}
	return &TextSealer{key: key, keyConfirmed: keyConfirmed, addresses: addresses, addressNonceKey: nonceKey}, nil
}

func (s *TextSealer) CanSeal(ctx context.Context) bool {
	if s == nil {
		return false
	}
	confirmed, err := s.keyConfirmed(ctx)
	if confirmed && err == nil {
		return true
	}
	slog.Warn("Sesame keeps support messages readable in the database",
		"reason", "no admin account confirms SESAME_ADMIN_ENCRYPTION_KEY, or one cannot be read with it",
		"fix", "restore the original key, or run `adminctl reset <email>` for each admin account that cannot be read",
		"error", err)
	return false
}

func (s *TextSealer) Seal(encrypt bool, place, text string) (string, error) {
	if !encrypt {
		return text, nil
	}
	sealed, err := Seal(s.key, []byte(text), []byte(place))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *TextSealer) Open(encrypted bool, place, stored string) (string, error) {
	if !encrypted {
		return stored, nil
	}
	if s == nil {
		return "", ErrTextUnreadable
	}
	raw, err := base64.RawURLEncoding.DecodeString(stored)
	if err != nil {
		return "", ErrTextUnreadable
	}
	text, err := Open(s.key, raw, []byte(place))
	if err != nil {
		return "", ErrTextUnreadable
	}
	return string(text), nil
}

func (s *TextSealer) Show(encrypted bool, place, stored string) string {
	text, err := s.Open(encrypted, place, stored)
	if err != nil {
		slog.Error("Sesame shows a support text as unreadable", "text", strings.ReplaceAll(place, "\x00", " "), "error", err)
		return UnreadableText
	}
	return text
}
