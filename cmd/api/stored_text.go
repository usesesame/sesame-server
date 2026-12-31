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

func openStoredText(ctx context.Context, store *accounts.PostgresStore, key []byte, encryptAddresses string, changesRows bool) (*authkit.TextSealer, error) {
	setting := strings.TrimSpace(encryptAddresses)
	if setting != "" && setting != "on" && setting != "off" {
		return nil, fmt.Errorf("SESAME_ENCRYPT_ADDRESSES must be on or off, not %q", encryptAddresses)
	}
	if key == nil {
		if setting != "" {
			return nil, errors.New("SESAME_ENCRYPT_ADDRESSES needs SESAME_ADMIN_ENCRYPTION_KEY")
		}
		return nil, store.CheckAddressesReadable(ctx)
	}
	sealer, err := authkit.NewTextSealer(key)
	if err != nil {
		return nil, err
	}
	if setting == "on" {
		sealer.SealAddresses()
	}
	store.UseTextSealer(sealer)
	if !changesRows {
		return sealer, nil
	}
	if setting == "" {
		if err := store.CheckAddressesReadable(ctx); err != nil {
			return nil, fmt.Errorf("%w: set SESAME_ENCRYPT_ADDRESSES to on, or to off to make them readable again", err)
		}
		return sealer, nil
	}
	changed, err := store.ConvertStoredAddresses(ctx)
	if err != nil {
		return nil, fmt.Errorf("change stored email addresses: %w", err)
	}
	if changed > 0 {
		slog.Info("Sesame changed how email addresses are stored", "encrypted", setting == "on", "count", changed)
	}
	return sealer, nil
}
