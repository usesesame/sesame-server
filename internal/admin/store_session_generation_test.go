package admin

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestAdminSessionRevocationsRaiseTheSecurityGeneration(t *testing.T) {
	store, accountStore := inviteTestStores(t)
	db := accountStore.DB()
	ctx := context.Background()
	adminID := fmt.Sprintf("admin-generation-%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'fictional-unused-hash', 'super', TRUE)`, adminID, adminID+"@example.invalid"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = $1`, adminID)
	})
	actor := Account{ID: adminID, Email: adminID + "@example.invalid", Role: RoleSuper}
	for name, revoke := range map[string]func(string) error{
		"suspend": func(accountID string) error {
			return store.SetSuspended(ctx, actor, accountID, true, "fictional reason", "")
		},
		"revoke sessions": func(accountID string) error { return store.RevokeUserSessions(ctx, actor, accountID, "") },
	} {
		t.Run(name, func(t *testing.T) {
			accountID := fmt.Sprintf("acct-admin-generation-%d", time.Now().UnixNano())
			if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, $2, 'fictional-test-hash')`, accountID, accountID+"@example.invalid"); err != nil {
				t.Fatalf("seed account: %v", err)
			}
			t.Cleanup(func() {
				_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
			})
			var before, after int64
			if err := db.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			if err := revoke(accountID); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if err := db.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if after <= before {
				t.Fatalf("%s left the security generation at %d", name, after)
			}
		})
	}
	if err := store.RevokeUserSessions(ctx, actor, "acct-admin-generation-missing", ""); err == nil {
		t.Fatal("revoking the sessions of a missing account succeeded")
	}
}
