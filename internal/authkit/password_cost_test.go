package authkit

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"

	"golang.org/x/crypto/argon2"
)

func recordPasswordWork(t *testing.T) *uint64 {
	t.Helper()
	var spent uint64
	original := deriveKey
	deriveKey = func(password, salt []byte, iterations, memory uint32, parallelism uint8, keyLength uint32) []byte {
		spent += uint64(iterations) * uint64(memory)
		return original(password, salt, iterations, memory, parallelism, keyLength)
	}
	t.Cleanup(func() { deriveKey = original })
	return &spent
}

func oldPasswordHash(password string) string {
	salt := []byte("fictional-salt-1")
	key := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, argonKeyLength)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=2,p=1$%s$%s", 19*1024, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func TestAnOldHashStillOpensAndIsReplaced(t *testing.T) {
	encoded := oldPasswordHash("fictional old password")
	if !VerifyPassword(encoded, "fictional old password") || VerifyPassword(encoded, "fictional wrong password") {
		t.Fatal("an old hash no longer gives the right verdict")
	}
	if !NeedsRehash(encoded) {
		t.Fatal("an old hash would be kept after a sign-in")
	}
}

func TestAnUnknownAccountCostsTheSameAsAnOldOrNewOne(t *testing.T) {
	ctx := context.Background()
	current, err := HashPasswordContext(ctx, "fictional new password")
	if err != nil {
		t.Fatal(err)
	}
	spent := recordPasswordWork(t)
	if err := DummyVerifyPasswordContext(ctx); err != nil {
		t.Fatal(err)
	}
	unknown := *spent
	for name, encoded := range map[string]string{"new": current, "old": oldPasswordHash("fictional old password")} {
		*spent = 0
		if _, err := VerifyPasswordContext(ctx, encoded, "fictional wrong password"); err != nil {
			t.Fatal(err)
		}
		if *spent != unknown {
			t.Errorf("a wrong password for an account with a %s hash costs %d, an unknown account %d", name, *spent, unknown)
		}
	}
}
