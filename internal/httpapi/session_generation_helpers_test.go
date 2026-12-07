package httpapi

import (
	"context"
	"testing"

	"usesesame.app/backend/internal/accounts"
)

func sessionGeneration(t *testing.T, store *accounts.PostgresStore, accountID string) int64 {
	t.Helper()
	user, _, err := store.FindByID(context.Background(), accountID)
	if err != nil {
		t.Fatalf("read the security generation of %s: %v", accountID, err)
	}
	return user.SecurityGeneration
}
