package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/testdb"
)

func TestAddressEncryptionFollowsTheSetting(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx, key := context.Background(), bytes.Repeat([]byte{9}, 32)
	openWith := func(key []byte, setting string, changesRows bool, confirmed func(context.Context) (bool, error)) error {
		var sealer *authkit.TextSealer
		if key != nil {
			var err error
			if sealer, err = authkit.NewTextSealer(key, confirmed); err != nil {
				return err
			}
			store.UseTextSealer(sealer)
		}
		return prepareStoredAddresses(ctx, store, sealer, setting, changesRows)
	}
	open := func(key []byte, setting string, changesRows bool) error {
		return openWith(key, setting, changesRows, func(context.Context) (bool, error) { return true, nil })
	}
	stored := func() string {
		t.Helper()
		var email string
		if err := store.DB().QueryRowContext(ctx, `SELECT email FROM sesame_accounts WHERE id = 'acct-address-setting'`).Scan(&email); err != nil {
			t.Fatal(err)
		}
		return email
	}
	const address = "address-setting@example.invalid"
	t.Cleanup(func() {
		if err := open(key, "off", true); err != nil {
			t.Error(err)
		}
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = 'acct-address-setting'`); err != nil {
			t.Error(err)
		}
	})
	if err := open(key, "off", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ('acct-address-setting', $1, 'fictional-hash')`, address); err != nil {
		t.Fatal(err)
	}

	for name, change := range map[string]func() error{
		"the update without the setting": func() error { return open(key, "", true) },
		"the check before an update":     func() error { return open(key, "on", false) },
	} {
		if err := change(); err != nil || stored() != address {
			t.Fatalf("%s: %v, stored %q", name, err, stored())
		}
	}
	for name, check := range map[string]func(context.Context) (bool, error){
		"a key nobody confirmed":     func(context.Context) (bool, error) { return false, nil },
		"a check that could not run": func(context.Context) (bool, error) { return true, errors.New("fictional outage") },
	} {
		if err := openWith(key, "on", true, check); err == nil || stored() != address {
			t.Fatalf("%s: %v, stored %q", name, err, stored())
		}
	}
	if err := open(key, " on ", true); err != nil || !strings.HasPrefix(stored(), authkit.SealedAddressPrefix) {
		t.Fatalf("turning it on: %v, stored %q", err, stored())
	}
	sealed := stored()
	for name, refused := range map[string]error{
		"a lost setting": open(key, "", true),
		"a lost key":     open(nil, "", true),
	} {
		if !errors.Is(refused, accounts.ErrAddressesEncrypted) {
			t.Errorf("%s started anyway: %v", name, refused)
		}
	}
	if err := open(bytes.Repeat([]byte{8}, 32), "on", true); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Errorf("another key started anyway: %v", err)
	}
	if err := open(key, "off", false); err != nil {
		t.Error(err)
	}
	if stored() != sealed {
		t.Fatalf("a refused start or a check changed the address to %q", stored())
	}
	if err := open(key, "off", true); err != nil || stored() != address {
		t.Fatalf("turning it off: %v, stored %q", err, stored())
	}
	for _, setting := range []string{"yes", "true"} {
		if err := open(key, setting, true); err == nil {
			t.Errorf("%q was accepted", setting)
		}
	}
	if err := open(nil, "on", true); err == nil {
		t.Error("encryption without a key was accepted")
	}
}
