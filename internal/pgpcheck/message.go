package pgpcheck

import (
	"errors"
	"strings"
)

const (
	MaxSealedMessageBytes = 512 * 1024

	armorBeginMessage = "-----BEGIN PGP MESSAGE-----"
	armorEndMessage   = "-----END PGP MESSAGE-----"

	tagPublicKeySessionKey = 1
	tagPasswordSessionKey  = 3
)

var ErrInvalidMessage = errors.New("openpgp encrypted message is invalid")

func ValidateEncryptedMessage(armored string) error {
	if len(armored) == 0 || len(armored) > MaxSealedMessageBytes {
		return ErrInvalidMessage
	}
	for i := 0; i < len(armored); i++ {
		c := armored[i]
		if c == '\n' || c == '\r' {
			continue
		}
		if c < 0x20 || c > 0x7e {
			return ErrInvalidMessage
		}
	}
	normalized := strings.TrimSpace(strings.ReplaceAll(armored, "\r\n", "\n"))
	if strings.ContainsRune(normalized, '\r') {
		return ErrInvalidMessage
	}
	raw, _, err := decodeArmor(normalized, armorBeginMessage, armorEndMessage)
	if err != nil || !startsWithSessionKey(raw) {
		return ErrInvalidMessage
	}
	return nil
}

func startsWithSessionKey(raw []byte) bool {
	if len(raw) < 2 || raw[0]&0x80 == 0 {
		return false
	}
	tag := (raw[0] >> 2) & 0x0f
	if raw[0]&0x40 != 0 {
		tag = raw[0] & 0x3f
	}
	return tag == tagPublicKeySessionKey || tag == tagPasswordSessionKey
}
