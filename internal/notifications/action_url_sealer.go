package notifications

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"usesesame.app/backend/internal/authkit"
)

const (
	actionURLSealedPrefix  = "v1:"
	messageSealedPrefix    = "v2:"
	actionURLAADDomain     = "sesame-email-outbox-action-v1"
	messageAADDomain       = "sesame-email-outbox-message-v2"
	actionURLSealerKeyInfo = "sesame-email-outbox-action-url-sealer-v1"
)

type ActionURLSealer struct {
	aead cipher.AEAD
	text *authkit.TextSealer
}

type sealedMessage struct {
	ActionURL string `json:"actionUrl,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Body      string `json:"body,omitempty"`
}

func NewActionURLSealer(key []byte) (*ActionURLSealer, error) {
	if _, err := aes.NewCipher(key); err != nil {
		return nil, fmt.Errorf("action URL sealer: %w", err)
	}
	text, err := authkit.NewTextSealer(key)
	if err != nil {
		return nil, fmt.Errorf("action URL sealer: %w", err)
	}
	derived, err := hkdf.Key(sha256.New, key, nil, actionURLSealerKeyInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("action URL sealer: %w", err)
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, fmt.Errorf("action URL sealer: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("action URL sealer: %w", err)
	}
	return &ActionURLSealer{aead: aead, text: text}, nil
}

func (s *ActionURLSealer) UseTextSealer(sealer *authkit.TextSealer) {
	s.text = sealer
}

func (s *ActionURLSealer) Seal(kind, to, actionURL string) (string, error) {
	if actionURL == "" {
		return "", nil
	}
	return s.seal(actionURLSealedPrefix, actionURLAADDomain, kind, to, actionURL)
}

func (s *ActionURLSealer) SealMessage(kind, to string, message sealedMessage) (string, error) {
	encoded, err := json.Marshal(message)
	if err != nil {
		return "", fmt.Errorf("seal email: %w", err)
	}
	return s.seal(messageSealedPrefix, messageAADDomain, kind, to, string(encoded))
}

func (s *ActionURLSealer) OpenMessage(kind, to, sealed string) (sealedMessage, error) {
	encoded, err := s.open(messageSealedPrefix, messageAADDomain, kind, to, sealed)
	if err != nil {
		return sealedMessage{}, err
	}
	var message sealedMessage
	if err := json.Unmarshal([]byte(encoded), &message); err != nil {
		return sealedMessage{}, errors.New("sealed email is invalid")
	}
	return message, nil
}

func (s *ActionURLSealer) seal(prefix, domain, kind, to, text string) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("seal action URL: %w", err)
	}
	sealed := s.aead.Seal(nil, nonce, []byte(text), sealedAAD(domain, kind, to))
	return prefix + base64.RawURLEncoding.EncodeToString(append(nonce, sealed...)), nil
}

func (s *ActionURLSealer) Open(kind, to, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	return s.open(actionURLSealedPrefix, actionURLAADDomain, kind, to, sealed)
}

func (s *ActionURLSealer) open(prefix, domain, kind, to, sealed string) (string, error) {
	if s == nil {
		return "", errors.New("action URL sealer is not configured")
	}
	encoded, ok := strings.CutPrefix(sealed, prefix)
	if !ok {
		return "", errors.New("action URL is not sealed")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) <= s.aead.NonceSize() {
		return "", errors.New("action URL is not sealed")
	}
	text, err := s.aead.Open(nil, raw[:s.aead.NonceSize()], raw[s.aead.NonceSize():], sealedAAD(domain, kind, to))
	if err != nil {
		return "", errors.New("action URL cannot be decrypted")
	}
	return string(text), nil
}

func sealedAAD(domain, kind, to string) []byte {
	return []byte(domain + "\x00" + kind + "\x00" + to)
}
