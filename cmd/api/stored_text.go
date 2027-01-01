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

func openStoredText(ctx context.Context, store *accounts.PostgresStore, key []byte, environment, encryptAddresses string, changesRows bool, keyConfirmed func(context.Context) (bool, error)) (*authkit.TextSealer, error) {
	setting := strings.TrimSpace(encryptAddresses)
	if setting != "" && setting != "on" && setting != "off" {
		return nil, fmt.Errorf("SESAME_ENCRYPT_ADDRESSES must be on or off, not %q", encryptAddresses)
	}
	sealer, err := storedTextSealer(key, environment)
	if err != nil {
		return nil, err
	}
	if sealer == nil {
		if setting != "" {
			return nil, errors.New("SESAME_ENCRYPT_ADDRESSES needs SESAME_ADMIN_ENCRYPTION_KEY")
		}
		return nil, store.CheckAddressesReadable(ctx)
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
	if setting == "on" && !errors.Is(store.CheckAddressesReadable(ctx), accounts.ErrAddressesEncrypted) {
		if confirmed, err := keyConfirmed(ctx); err != nil || !confirmed {
			return nil, errors.Join(errors.New("SESAME_ENCRYPT_ADDRESSES stays off until an admin account confirms that SESAME_ADMIN_ENCRYPTION_KEY is the right key"), err)
		}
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
