package pgpcheck

import (
	"strings"
	"testing"
)

const sealedMessageFixture = `-----BEGIN PGP MESSAGE-----

wV4D65OrMHIRoGMSAQdAF4Ehp+iU4wHDZVf9m58hBws65yJU83AZwc0BT1HV
+Qww9oAKbQpNDdhzfs/BCZIzrUMfWHfl+NABJzKEdDxyywUoCYeGz0U1bgPb
JG4Y6X1C0sC/AfDMfDNF+KZ9odXNDHfGHfCK9zyDebkNIT4R3JReVKN6Bapq
QfNWnpCq6GHd+RD+RXgYfplKCcA8JFuPSrnzExDpkh84D4GW87qsDMaHINDf
DtUzp77GHdV3ncDKmQKURmJljPnv0escbVmMIMQ70NVtmv1utpzanYgYqKKp
6+730jC859FZ6aOhXhIL8OkRfszQwqMA9SrT7t3l/54I3vsxAeAHGoBNRQF7
iCvtyjGhOPCC39jL5YteMv39jTZxAmahzFwgChAl8X/qEVreApx//4YLGStL
6ke4gszp5p9Ft+WC6BMgSfKjlXL1Oq66mVhI1yNFg4NQwY3Zdy0ZBNx3hl7d
pv2vyf3Sh1pXNx68eWvgXvbsZnZeBNVfHVpRH2iGAlG/a3oQVABrwPYHZxOt
2zB3QA+pMuba7m1LGomJ5G9iUD8TAdPdFAoStYIDRwIRddYR06rnGoHS2Lsj
bcuLC2xV8zMBj+T2+C87+BrP49fzV0nOLh0ogx0QEjE=
=J/a2
-----END PGP MESSAGE-----`

func TestValidateEncryptedMessageAcceptsOneArmoredMessage(t *testing.T) {
	if err := ValidateEncryptedMessage(sealedMessageFixture); err != nil {
		t.Fatalf("fixture refused: %v", err)
	}
	if err := ValidateEncryptedMessage(strings.ReplaceAll(sealedMessageFixture, "\n", "\r\n") + "\r\n"); err != nil {
		t.Fatalf("CRLF fixture refused: %v", err)
	}
}

func TestValidateEncryptedMessageRefusesOtherInput(t *testing.T) {
	body := strings.TrimSuffix(strings.TrimPrefix(sealedMessageFixture, armorBeginMessage), armorEndMessage)
	publicKey := "-----BEGIN PGP PUBLIC KEY BLOCK-----" + body + "-----END PGP PUBLIC KEY BLOCK-----"
	crcAt := strings.LastIndex(sealedMessageFixture, "\n=")
	badChecksum := sealedMessageFixture[:crcAt] + "\n=AAAA\n" + armorEndMessage
	signed := armorBeginMessage + "\n\nygNQR1A=\n" + armorEndMessage
	cases := map[string]string{
		"empty":          "",
		"plain text":     "pins: lena",
		"public key":     publicKey,
		"two messages":   sealedMessageFixture + "\n" + sealedMessageFixture,
		"trailing text":  sealedMessageFixture + "\nmore",
		"leading text":   "note\n" + sealedMessageFixture,
		"non ascii":      strings.Replace(sealedMessageFixture, "\n\n", "\n\u00e9\n", 1),
		"control":        strings.Replace(sealedMessageFixture, "\n\n", "\n\x00\n", 1),
		"tab":            strings.Replace(sealedMessageFixture, "\n\n", "\n\t\n", 1),
		"bad base64":     armorBeginMessage + "\n\n!!!!\n" + armorEndMessage,
		"bad checksum":   badChecksum,
		"no session key": signed,
		"oversized":      armorBeginMessage + "\n\n" + strings.Repeat("wV4D65Or\n", MaxSealedMessageBytes/9+1) + armorEndMessage,
	}
	for name, input := range cases {
		if err := ValidateEncryptedMessage(input); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
