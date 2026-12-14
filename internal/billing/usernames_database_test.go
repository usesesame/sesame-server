package billing

import (
	"context"
	"testing"
	"time"
)

func TestAccountLockReadsNoEmailForAUsernameAccount(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-username-account")
	if _, err := env.db.ExecContext(ctx, `UPDATE sesame_accounts SET username = 'fictional-billing-name', email = NULL WHERE id = $1`, account); err != nil {
		t.Fatalf("make a username account: %v", err)
	}
	lock, err := env.store.LockAccount(ctx, account, time.Minute)
	if err != nil {
		t.Fatalf("lock: %v", err)
	}
	defer lock.Release()
	email, err := lock.AccountEmail(ctx)
	if err != nil || email != "" {
		t.Fatalf("account email = %q, %v", email, err)
	}
}
