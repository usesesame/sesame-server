package authkit

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
)

const (
	SealedAddressPrefix = SealedTextPrefix + "address:"
	addressKeyInfo      = "sesame-stored-address-v1"
	addressNonceInfo    = "sesame-stored-address-nonce-v1"
)

func (s *TextSealer) SealAddresses() {
	s.sealsAddresses = true
}

func (s *TextSealer) SealsAddresses() bool {
	return s != nil && s.sealsAddresses
}

func (s *TextSealer) StoredAddress(address string) string {
	if !s.SealsAddresses() || address == "" {
		return address
	}
	return s.SealAddress(address)
}

func (s *TextSealer) SealAddress(address string) string {
	nonce := s.addressNonce(address)
	sealed := s.addresses.Seal(nonce, nonce, []byte(address), []byte(SealedAddressPrefix))
	return SealedAddressPrefix + base64.RawURLEncoding.EncodeToString(sealed)
}

func (s *TextSealer) OpenAddress(stored string) (string, error) {
	encoded, sealed := strings.CutPrefix(stored, SealedAddressPrefix)
	if !sealed {
		return stored, nil
	}
	if s == nil {
		return "", ErrTextUnreadable
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) <= s.addresses.NonceSize() {
		return "", ErrTextUnreadable
	}
	nonce := raw[:s.addresses.NonceSize()]
	address, err := s.addresses.Open(nil, nonce, raw[len(nonce):], []byte(SealedAddressPrefix))
	if err != nil || !hmac.Equal(nonce, s.addressNonce(string(address))) {
		return "", ErrTextUnreadable
	}
	return string(address), nil
}

func (s *TextSealer) addressNonce(address string) []byte {
	mac := hmac.New(sha256.New, s.addressNonceKey)
	mac.Write([]byte(address))
	return mac.Sum(nil)[:s.addresses.NonceSize()]
}

func (s *TextSealer) ReadAddress(target *string) sql.Scanner {
	return addressReader{sealer: s, target: target}
}

type addressReader struct {
	sealer *TextSealer
	target *string
}

func (r addressReader) Scan(value any) error {
	var stored sql.NullString
	if err := stored.Scan(value); err != nil {
		return err
	}
	if !stored.Valid {
		return errors.New("stored address is empty")
	}
	address, err := r.sealer.OpenAddress(stored.String)
	if err != nil {
		return err
	}
	*r.target = address
	return nil
}
