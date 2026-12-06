package main

import (
	"testing"

	"usesesame.app/backend/internal/httpapi"
)

func TestWorkBitsSettingKeepsTheDefaultUnlessTurnedOffOnPurpose(t *testing.T) {
	if bits, err := workBitsSetting("SESAME_SIGNUP_WORK_BITS", ""); err != nil || bits != 0 {
		t.Fatalf("unset: got %d %v", bits, err)
	}
	if bits, err := workBitsSetting("SESAME_SIGNUP_WORK_BITS", " 0 "); err != nil || bits != httpapi.WorkProofOff {
		t.Fatalf("explicit zero: got %d %v", bits, err)
	}
	if bits, err := workBitsSetting("SESAME_SIGNUP_WORK_BITS", "20"); err != nil || bits != 20 {
		t.Fatalf("twenty: got %d %v", bits, err)
	}
	for _, raw := range []string{"-1", "29", "18.5", "eighteen", "0x10"} {
		if _, err := workBitsSetting("SESAME_SIGNUP_WORK_BITS", raw); err == nil {
			t.Fatalf("%q should be refused", raw)
		}
	}
}
