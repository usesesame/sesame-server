package accounts

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestEveryWayToRevokeAllSessionsRaisesTheSecurityGeneration(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	rotation := func(seed byte) TokenSessionRotation {
		return TokenSessionRotation{TokenHash: bytes.Repeat([]byte{seed}, 32), SessionTokenHash: bytes.Repeat([]byte{seed + 1}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now}
	}
	paths := []struct {
		name     string
		verified bool
		run      func(accountID string) error
	}{
		{"revoke every session", true, func(accountID string) error { return store.RevokeAllSessions(ctx, accountID) }},
		{"delete the account's sessions", true, func(accountID string) error { return store.DeleteAccountSessions(ctx, accountID) }},
		{"change the password", true, func(accountID string) error {
			return store.ChangePasswordAndRotateSession(ctx, PasswordRotation{AccountID: accountID, ExpectedPasswordHash: "fictional-test-hash", PasswordHash: "fictional-new-hash", SessionTokenHash: bytes.Repeat([]byte{31}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now})
		}},
		{"reset the password", true, func(accountID string) error {
			if _, _, err := store.CreatePasswordRecovery(ctx, accountID+"@example.invalid", bytes.Repeat([]byte{41}, 32), now.Add(time.Hour)); err != nil {
				return err
			}
			_, err := store.ResetPasswordAndRotateSession(ctx, TokenPasswordRotation{TokenHash: bytes.Repeat([]byte{41}, 32), PasswordHash: "fictional-new-hash", SessionTokenHash: bytes.Repeat([]byte{42}, 32), SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now})
			return err
		}},
		{"confirm an email change", true, func(accountID string) error {
			generation := securityGenerationOf(t, db, accountID)
			if err := store.CreateEmailChange(ctx, accountID, generation, accountID+"-new@example.invalid", bytes.Repeat([]byte{51}, 32), now.Add(time.Hour)); err != nil {
				return err
			}
			_, err := store.ConfirmEmailChangeAndRotateSession(ctx, rotation(51))
			return err
		}},
		{"verify an unverified email", false, func(accountID string) error {
			if err := store.CreateEmailVerification(ctx, accountID, bytes.Repeat([]byte{61}, 32), now.Add(time.Hour)); err != nil {
				return err
			}
			_, err := store.VerifyEmail(ctx, rotation(61))
			return err
		}},
		{"verify an already verified email", true, func(accountID string) error {
			if err := store.CreateEmailVerification(ctx, accountID, bytes.Repeat([]byte{71}, 32), now.Add(time.Hour)); err != nil {
				return err
			}
			_, err := store.VerifyEmail(ctx, rotation(71))
			return err
		}},
	}
	for index, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			accountID := "acct-generation-" + string(rune('a'+index))
			clearFixtureAccount(t, db, accountID)
			verifiedAt := sql.NullTime{Time: now.Add(-time.Hour), Valid: path.verified}
			if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at) VALUES ($1, $2, 'fictional-test-hash', $3)`, accountID, accountID+"@example.invalid", verifiedAt); err != nil {
				t.Fatalf("seed account: %v", err)
			}
			before := securityGenerationOf(t, db, accountID)
			if err := store.CreateSession(ctx, accountID, before, bytes.Repeat([]byte{byte(90 + index)}, 32), now.Add(time.Hour), "Browser"); err != nil {
				t.Fatalf("seed session: %v", err)
			}
			if err := path.run(accountID); err != nil {
				t.Fatalf("%s: %v", path.name, err)
			}
			if after := securityGenerationOf(t, db, accountID); after <= before {
				t.Fatalf("%s left the security generation at %d", path.name, after)
			}
			if err := store.CreateSession(ctx, accountID, before, bytes.Repeat([]byte{byte(120 + index)}, 32), now.Add(time.Hour), "Browser"); err == nil {
				t.Fatalf("a sign-in that read the generation before %s still got a session", path.name)
			}
		})
	}
}
