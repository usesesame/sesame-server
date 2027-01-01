package authkit

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	SealedTextPrefix  = "sealed-v1:"
	textSealerKeyInfo = "sesame-stored-text-v1"
)

var ErrTextUnreadable = errors.New("stored text cannot be read with the configured key")

type TextSealer struct {
	key             []byte
	addresses       cipher.AEAD
	addressNonceKey []byte
	sealsAddresses  bool
}

func NewTextSealer(deploymentKey []byte) (*TextSealer, error) {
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
	return &TextSealer{key: key, addresses: addresses, addressNonceKey: nonceKey}, nil
}

func (s *TextSealer) Encrypts() bool { return s != nil }

func (s *TextSealer) Seal(column, owner, text string) (string, error) {
	if s == nil {
		return text, nil
	}
	sealed, err := Seal(s.key, []byte(text), textPlace(column, owner))
	if err != nil {
		return "", err
	}
	return SealedTextPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *TextSealer) Open(encrypted bool, column, owner, stored string) (string, error) {
	if !encrypted {
		return stored, nil
	}
	encoded, sealed := strings.CutPrefix(stored, SealedTextPrefix)
	if s == nil || !sealed {
		return "", ErrTextUnreadable
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", ErrTextUnreadable
	}
	text, err := Open(s.key, raw, textPlace(column, owner))
	if err != nil {
		return "", ErrTextUnreadable
	}
	return string(text), nil
}

func textPlace(column, owner string) []byte {
	return []byte(column + "\x00" + owner)
}
