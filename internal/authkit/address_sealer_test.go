package authkit

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func addressSealer(t *testing.T, key byte) *TextSealer {
	t.Helper()
	sealer, err := NewTextSealer(bytes.Repeat([]byte{key}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	sealer.SealAddresses()
	return sealer
}

func TestTheSameAddressIsAlwaysStoredTheSameWay(t *testing.T) {
	sealer := addressSealer(t, 7)
	stored := sealer.StoredAddress("ada@example.invalid")
	if stored != addressSealer(t, 7).StoredAddress("ada@example.invalid") {
		t.Fatal("one address is stored in two ways, so nobody could be found by it")
	}
	if strings.Contains(stored, "ada") || strings.EqualFold(stored, sealer.StoredAddress("adb@example.invalid")) {
		t.Fatalf("stored = %s", stored)
	}
	if address, err := sealer.OpenAddress(stored); err != nil || address != "ada@example.invalid" {
		t.Fatalf("opened = %q, %v", address, err)
	}
	if sealer.StoredAddress("") != "" {
		t.Fatal("a missing address was encrypted")
	}
}

func TestAnAddressThatCannotBeOpenedIsAnError(t *testing.T) {
	sealer := addressSealer(t, 7)
	stored := sealer.StoredAddress("ada@example.invalid")
	var missing *TextSealer
	last := map[bool]string{true: "B", false: "A"}[strings.HasSuffix(stored[:len(stored)-4], "A")]
	changed := stored[:len(stored)-5] + last + stored[len(stored)-4:]
	for name, open := range map[string]func() (string, error){
		"another key":     func() (string, error) { return addressSealer(t, 8).OpenAddress(stored) },
		"no key":          func() (string, error) { return missing.OpenAddress(stored) },
		"a changed value": func() (string, error) { return sealer.OpenAddress(changed) },
		"a cut value":     func() (string, error) { return sealer.OpenAddress(SealedAddressPrefix + "AAAA") },
	} {
		if address, err := open(); !errors.Is(err, ErrTextUnreadable) || address != "" {
			t.Errorf("%s opened as %q, %v", name, address, err)
		}
	}
}

func TestAddressesStayReadableUntilTheSettingIsOn(t *testing.T) {
	sealer, err := NewTextSealer(bytes.Repeat([]byte{7}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	if stored := sealer.StoredAddress("ada@example.invalid"); stored != "ada@example.invalid" {
		t.Fatalf("stored = %s", stored)
	}
}
