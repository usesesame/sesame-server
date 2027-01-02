package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

func prepareStoredAddresses(ctx context.Context, store *accounts.PostgresStore, sealer *authkit.TextSealer, encryptAddresses string, changesRows bool) error {
	setting := strings.TrimSpace(encryptAddresses)
	if setting != "" && setting != "on" && setting != "off" {
		return fmt.Errorf("SESAME_ENCRYPT_ADDRESSES must be on or off, not %q", encryptAddresses)
	}
	if sealer == nil && setting != "" {
		return errors.New("SESAME_ENCRYPT_ADDRESSES needs SESAME_ADMIN_ENCRYPTION_KEY")
	}
	if setting == "on" {
		sealer.SealAddresses()
	}
	if !changesRows {
		return nil
	}
	encrypted := store.CheckAddressesReadable(ctx)
	if encrypted != nil && !errors.Is(encrypted, accounts.ErrAddressesEncrypted) {
		return encrypted
	}
	if setting == "" {
		if encrypted != nil {
			return fmt.Errorf("%w: set SESAME_ENCRYPT_ADDRESSES to on, or to off to make them readable again", encrypted)
		}
		return nil
	}
	if setting == "on" && encrypted == nil && !sealer.CanSeal(ctx) {
		return errors.New("SESAME_ENCRYPT_ADDRESSES stays off until every admin account confirms that SESAME_ADMIN_ENCRYPTION_KEY is the right key")
	}
	changed, err := store.ConvertStoredAddresses(ctx)
	if err != nil {
		return fmt.Errorf("change stored email addresses: %w", err)
	}
	if changed > 0 {
		slog.Info("Sesame changed how email addresses are stored", "encrypted", setting == "on", "count", changed)
	}
	return nil
}
