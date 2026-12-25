package pgpcheck

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
)

const (
	keyBackupFixture = `-----BEGIN PGP MESSAGE-----

wzcECQTMUMBgndNCl8Nr/fRrftO7AwQQuHX0U3dFMyfk/yJOmb3g9lBkX2bC
6fy5DGyujhMgrU790kUBcdhOBA5FdTI0FukET6rBexwUgSjrP/VW3koG9HDD
UP5WGEiWG71i5leu6BcoK44MMUV9qH/JrchO9xDp4HxttN8Tby4=
=IXds
-----END PGP MESSAGE-----`
	keyBackupOtherVersion = `-----BEGIN PGP MESSAGE-----

w1UGIwkDFAQyXIicF7FYSG+0XGRjVOfkAwQQPmJY12ZVUNBA/5nZHfHsu1Nl
ciPfFY//IgV47fqdXuZYuZN/pg8+cHQTpnLXmNtQ3L4aHlv0CK6MKKCy0mAC
CQMMh/N/oDYCEj2InaV4aLEgTnT+H4G280PygHu8U5FYj/FawzoYZPEr0vTR
pmrrBQftMD+VOQd5zmKlU445UeejU69s5qKB4CuN9W4ixghU2QW7vxzoToeE
hUdvu3U=
-----END PGP MESSAGE-----`
	keyBackupIterated = `-----BEGIN PGP MESSAGE-----

wy4ECQMIH+Fur8qlQELgs2yqZ/Wrdf9Lc300HarqASxH1E4ZetQj0pz+QULG
5t8Z0kUBu72/1SsKtHyCUjv74VcMN83+x0Q1M8TKanrnatXNmHgGQYtLsM3/
OCPbWWVNdPtdIX57s6u/kI2IWPQr2MDTVcpWD1A=
=y+Uk
-----END PGP MESSAGE-----`
	keyBackupLowMemory = `-----BEGIN PGP MESSAGE-----

wzcECQQqDggn6jBliuk0nyO8G7KTAwQPMNesgbZXsBc/e10zOonQr2DtFONf
HkcRG9bAI6uAunYv0kUByke0xBWyh/YXddjBBWgTiiDN/G46kBoIalCRDtn/
O7k49j5IxMulWGvytz5bpchQWCp49GLrS9QFrHviiIKkXkQ8iIE=
=NG8H
-----END PGP MESSAGE-----`
	keyBackupOnePass = `-----BEGIN PGP MESSAGE-----

wzcECQS79UJxQOiZpWM8lX17RI1hAQQQgfhHgHACh2H7qZOX/end6ZVFTRQ1
ShM4RlJmVunrNzd30kUB8nBQCVn0mt0wVXAAzHl27UhAzaG7NC1JU/aZRB5A
787uOCYrIannXM0UtqardrguC8k1BvmmFDY0uajT2pf+9lAYXL0=
=Rcrh
-----END PGP MESSAGE-----`
	keyBackupWithPublicKey = `-----BEGIN PGP MESSAGE-----

wV4Dl4Tf292e3lASAQdAG7Nfj2Mo+ZkSLlwmv7TFZHhbve6Y7jVaDOaXZkjw
rBow6sKR9X31LZMv4VxpfBxTWUpRHMFhkxHX7JoHzQH6S2F+F9iYpMbdBpcs
WcpS2BGswzcECQTahOlSJXk5X1MRkm3ocy2KAwQQYpc8/6W0qLIvrhauiBC2
nPMCAyVu28d+pMaGvKYd4COw0kUB/FH+8Bzmk7wtDd0PEeiHiMoSHoSAJCZI
UPGVDeDkV/uoIzfXiSkHZJA/AtFizy/1QFitU8b9t8hP3btCiIpXsZ8Y6AI=
=qdoN
-----END PGP MESSAGE-----`
	keyBackupTwoPasswords = `-----BEGIN PGP MESSAGE-----

wzcECQRJKVAevnlV4JzY+YFHi1SMAwQQ3EHnLLUb/u7Vnt7fBpCTmnR7sidu
sQU/RuzTnDqHRpZRwzcECQSee6bSK3XHUpBFjj0MozPvAwQQKAK3BOOHYgAG
53j9NY0isxIBMRgeN2jcYjOfUi0Y+sdP0jIBczqnPyvjVg2+n0vtV0J2ZJsV
Knwp0VszhtErgdtM+eQt/2FY+cfAu/wHSkjVh5UxRA==
=yjTP
-----END PGP MESSAGE-----`
)

func TestValidatePassphraseSealedKeyAcceptsTheMailEnvelope(t *testing.T) {
	for name, sealed := range map[string]string{
		"lf":   keyBackupFixture,
		"crlf": strings.ReplaceAll(keyBackupFixture, "\n", "\r\n"),
	} {
		if err := ValidatePassphraseSealedKey(sealed); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestValidatePassphraseSealedKeyRefusesWeakerOrOtherContent(t *testing.T) {
	for name, sealed := range map[string]string{
		"empty":                        "",
		"text":                         "fictional sealed key",
		"private key":                  strings.ReplaceAll(keyBackupFixture, "PGP MESSAGE", "PGP PRIVATE KEY BLOCK"),
		"private key in message armor": strings.Replace(keyBackupFixture, "\n\nwzc", "\n\nxTc", 1),
		"iterated derivation":          keyBackupIterated,
		"half the memory":              keyBackupLowMemory,
		"one pass":                     keyBackupOnePass,
		"also for a public key":        keyBackupWithPublicKey,
		"two passphrases":              keyBackupTwoPasswords,
		"other packet version":         keyBackupOtherVersion,
		"two messages":                 keyBackupFixture + "\n" + keyBackupFixture,
		"key after the message":        keyBackupFixture + "\n" + strings.ReplaceAll(keyBackupFixture, "PGP MESSAGE", "PGP PRIVATE KEY BLOCK"),
		"cut short":                    armorBeginMessage + "\n\nwzc=\n" + armorEndMessage,
		"oversized":                    armorBeginMessage + "\n\n" + strings.Repeat("wzcECQS4\n", MaxSealedKeyBytes/9+1) + armorEndMessage,
	} {
		if err := ValidatePassphraseSealedKey(sealed); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func keyBackupBytes(t *testing.T, armored string) []byte {
	t.Helper()
	raw, _, err := decodeArmor(armored, armorBeginMessage, armorEndMessage)
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return raw
}

func armorKeyBackup(raw []byte) string {
	encoded := base64.StdEncoding.EncodeToString(raw)
	var lines []string
	for chunk := range slices.Chunk([]byte(encoded), 64) {
		lines = append(lines, string(chunk))
	}
	return armorBeginMessage + "\n\n" + strings.Join(lines, "\n") + "\n" + armorEndMessage
}

func TestValidatePassphraseSealedKeyChecksEveryLockSetting(t *testing.T) {
	good := keyBackupBytes(t, keyBackupFixture)
	if err := ValidatePassphraseSealedKey(armorKeyBackup(good)); err != nil {
		t.Fatalf("rebuilt fixture: %v", err)
	}
	iterated := keyBackupBytes(t, keyBackupIterated)
	copy(iterated[21:24], []byte{3, 4, 16})
	if err := ValidatePassphraseSealedKey(armorKeyBackup(iterated)); err == nil {
		t.Fatal("an iterated derivation with matching later bytes was accepted")
	}
	for name, change := range map[string]struct {
		index int
		value byte
	}{
		"packet version":    {2, 5},
		"no cipher":         {3, 0},
		"triple DES":        {3, 2},
		"salted derivation": {4, 3},
		"two passes":        {21, 2},
		"no lanes":          {22, 0},
		"32 MiB":            {23, 15},
		"2 GiB":             {23, 21},
		"data version":      {59, 2},
	} {
		changed := slices.Clone(good)
		changed[change.index] = change.value
		if err := ValidatePassphraseSealedKey(armorKeyBackup(changed)); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestValidatePassphraseSealedKeyRefusesPartialAndExtraPackets(t *testing.T) {
	good := keyBackupBytes(t, keyBackupFixture)
	session := good[:2+int(good[1])]
	for name, raw := range map[string][]byte{
		"key after the encrypted part": slices.Concat(good, []byte{0xc0 | 5, 3, 4, 0, 0}),
		"second message":               slices.Concat(good, good),
		"cut encrypted part":           good[:len(good)-4],
		"encrypted tag only":           slices.Concat(session, []byte{0xc0 | tagEncryptedData}),
		"empty encrypted part":         slices.Concat(session, []byte{0xc0 | tagEncryptedData, 0}),
		"short encrypted part":         slices.Concat(session, []byte{0xc0 | tagEncryptedData, 2, 1, 0}),
		"session key only":             session,
		"encrypted part only":          good[len(session):],
	} {
		if err := ValidatePassphraseSealedKey(armorKeyBackup(raw)); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestValidatePassphraseSealedKeyLimitsTheSize(t *testing.T) {
	good := keyBackupBytes(t, keyBackupFixture)
	session := good[:2+int(good[1])]
	build := func(size int) string {
		body := make([]byte, size)
		body[0] = encryptedDataVersion
		return armorKeyBackup(slices.Concat(session, []byte{0xc0 | tagEncryptedData, 0xff, byte(size >> 24), byte(size >> 16), byte(size >> 8), byte(size)}, body))
	}
	if sealed := build(90 * 1024); len(sealed) > MaxSealedKeyBytes || ValidatePassphraseSealedKey(sealed) != nil {
		t.Fatalf("a %d byte envelope was refused", len(sealed))
	}
	if sealed := build(100 * 1024); len(sealed) <= MaxSealedKeyBytes || ValidatePassphraseSealedKey(sealed) == nil {
		t.Fatalf("a %d byte envelope was accepted", len(sealed))
	}
}
