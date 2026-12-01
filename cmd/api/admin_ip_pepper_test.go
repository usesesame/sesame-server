package main

import (
	"strings"
	"testing"
)

func TestTheAdminIPPepperMustBeLongEnoughToKeepHashedAddressesSecret(t *testing.T) {
	for _, pepper := range []string{"", "short", strings.Repeat("a", minimumAdminIPPepperLength-1)} {
		if err := checkAdminIPPepper(pepper); err == nil {
			t.Fatalf("a pepper of %d characters was accepted", len(pepper))
		}
	}
	if err := checkAdminIPPepper(strings.Repeat("a", minimumAdminIPPepperLength)); err != nil {
		t.Fatalf("a pepper of %d characters = %v", minimumAdminIPPepperLength, err)
	}
}
