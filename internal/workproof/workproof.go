package workproof

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

const (
	version    = "v1"
	TTL        = 10 * time.Minute
	clockSkew  = time.Minute
	MaxBits    = 32
	maxCounter = 20
	maxToken   = 256
	nonceBytes = 16
)

var (
	ErrMalformed = errors.New("work proof is malformed")
	ErrInvalid   = errors.New("work proof is invalid")
	ErrExpired   = errors.New("work proof has expired")
	ErrTooEasy   = errors.New("work proof is below the required difficulty")
)

type Key [32]byte

func DeriveKey(secret string) Key {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("sesame work challenge v1"))
	var key Key
	copy(key[:], mac.Sum(nil))
	return key
}

type Challenge struct {
	Token     string
	Bits      int
	ExpiresAt time.Time
}

type Spent struct {
	Digest    []byte
	ExpiresAt time.Time
}

func Issue(key Key, purpose string, difficulty int, now time.Time) (Challenge, error) {
	if !validPurpose(purpose) || difficulty < 1 || difficulty > MaxBits {
		return Challenge{}, ErrMalformed
	}
	nonce := make([]byte, nonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return Challenge{}, err
	}
	expiresAt := now.UTC().Add(TTL).Truncate(time.Second)
	payload := strings.Join([]string{
		version, purpose, strconv.FormatInt(expiresAt.Unix(), 10), strconv.Itoa(difficulty),
		base64.RawURLEncoding.EncodeToString(nonce),
	}, ".")
	return Challenge{Token: payload + "." + sign(key, payload), Bits: difficulty, ExpiresAt: expiresAt}, nil
}

func Verify(key Key, token, counter, purpose string, minimumBits int, now time.Time) (Spent, error) {
	if len(token) > maxToken || !tokenAlphabet(token) {
		return Spent{}, ErrMalformed
	}
	parts := strings.Split(token, ".")
	if len(parts) != 6 || parts[0] != version {
		return Spent{}, ErrMalformed
	}
	payload := strings.Join(parts[:5], ".")
	if !hmac.Equal([]byte(parts[5]), []byte(sign(key, payload))) {
		return Spent{}, ErrInvalid
	}
	if parts[1] != purpose {
		return Spent{}, ErrInvalid
	}
	expiresUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return Spent{}, ErrMalformed
	}
	expiresAt := time.Unix(expiresUnix, 0).UTC()
	if !now.Before(expiresAt) || expiresAt.After(now.Add(TTL+clockSkew)) {
		return Spent{}, ErrExpired
	}
	difficulty, err := strconv.Atoi(parts[3])
	if err != nil || difficulty > MaxBits {
		return Spent{}, ErrMalformed
	}
	if difficulty < minimumBits || difficulty < 1 {
		return Spent{}, ErrTooEasy
	}
	if !validCounter(counter) {
		return Spent{}, ErrMalformed
	}
	sum := sha256.Sum256([]byte(token + "." + counter))
	if leadingZeroBits(sum[:]) < difficulty {
		return Spent{}, ErrInvalid
	}
	digest := sha256.Sum256([]byte(payload))
	return Spent{Digest: digest[:], ExpiresAt: expiresAt}, nil
}

func sign(key Key, payload string) string {
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func validPurpose(purpose string) bool {
	return purpose == "register" || purpose == "username-check" || purpose == "abuse-report"
}

func tokenAlphabet(token string) bool {
	for _, char := range token {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return false
		}
	}
	return true
}

func validCounter(counter string) bool {
	if counter == "" || len(counter) > maxCounter || (len(counter) > 1 && counter[0] == '0') {
		return false
	}
	for _, char := range counter {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func leadingZeroBits(sum []byte) int {
	count := 0
	for _, value := range sum {
		if value == 0 {
			count += 8
			continue
		}
		return count + bits.LeadingZeros8(value)
	}
	return count
}
