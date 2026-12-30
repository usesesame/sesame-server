package authkit

import (
	"strings"
	"testing"
)

func TestCommonPasswordsAreRecognisedThroughSmallChanges(t *testing.T) {
	for _, password := range []string{
		"password1234", "PASSWORD1234", "Password123!", "Password 2024", "passwordpassword",
		"qwerty123456", "123456789012", "aaaaaaaaaaaa", "P@ssw0rd2025", "iloveyou12345678", "!!!!!!!!!!!!", "Sunshine_1999", "welcome-2024!!",
		"n8zgt5p0shw=", "!qaz2wsx!qaz2wsx",
	} {
		if !CommonPassword(password) {
			t.Errorf("%q was accepted", password)
		}
	}
}

func TestUnusualPasswordsAreAccepted(t *testing.T) {
	for _, password := range []string{
		"correct horse battery staple", "violet kettle harbour", "xK9mQ2vL7pRt", "T7#qLw!9zVb$2", "fictional-start-pw-123456",
		"žalias arbatinukas uoste", strings.Repeat("long words ", 90),
	} {
		if CommonPassword(password) {
			t.Errorf("%q was refused", password)
		}
	}
}
