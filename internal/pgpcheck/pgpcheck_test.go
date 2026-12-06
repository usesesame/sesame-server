package pgpcheck

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/big"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wrapNewPacket(tag byte, body []byte) []byte {
	var out bytes.Buffer
	out.WriteByte(0xC0 | tag)
	n := len(body)
	switch {
	case n < 192:
		out.WriteByte(byte(n))
	case n <= 8383:
		adj := n - 192
		out.WriteByte(byte((adj >> 8) + 192))
		out.WriteByte(byte(adj & 0xFF))
	default:
		out.WriteByte(255)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		out.Write(b[:])
	}
	out.Write(body)
	return out.Bytes()
}

func encodeMPI(raw []byte) []byte {
	trimmed := raw
	for len(trimmed) > 0 && trimmed[0] == 0 {
		trimmed = trimmed[1:]
	}
	if len(trimmed) == 0 {
		return []byte{0, 0}
	}
	bitLen := (len(trimmed)-1)*8 + bits.Len8(trimmed[0])
	out := make([]byte, 2+len(trimmed))
	binary.BigEndian.PutUint16(out[:2], uint16(bitLen))
	copy(out[2:], trimmed)
	return out
}

func encodeArmored(raw []byte, includeCRC bool) string {
	b64 := base64.StdEncoding.EncodeToString(raw)
	var lines []string
	for len(b64) > 64 {
		lines = append(lines, b64[:64])
		b64 = b64[64:]
	}
	if len(b64) > 0 {
		lines = append(lines, b64)
	}
	var out strings.Builder
	out.WriteString(armorBeginPublic)
	out.WriteString("\n\n")
	for _, line := range lines {
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if includeCRC {
		crc := crc24(raw)
		crcBytes := []byte{byte(crc >> 16), byte(crc >> 8), byte(crc)}
		out.WriteByte('=')
		out.WriteString(base64.StdEncoding.EncodeToString(crcBytes))
		out.WriteByte('\n')
	}
	out.WriteString(armorEndPublic)
	out.WriteByte('\n')
	return out.String()
}

func makeSubpacket(subType byte, payload []byte) []byte {
	var out bytes.Buffer
	n := 1 + len(payload)
	out.WriteByte(byte(n))
	out.WriteByte(subType)
	out.Write(payload)
	return out.Bytes()
}

func makeUint32Subpacket(subType byte, v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return makeSubpacket(subType, b[:])
}

func buildEd25519PrimaryBody(created uint32, pub ed25519.PublicKey) []byte {
	var out bytes.Buffer
	out.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	out.Write(ts[:])
	out.WriteByte(algoEdDSALegacy)
	out.WriteByte(byte(len(oidEd25519)))
	out.Write(oidEd25519)
	prefixed := append([]byte{0x40}, pub...)
	out.Write(encodeMPI(prefixed))
	return out.Bytes()
}

func buildCurve25519SubkeyBody(created uint32) []byte {
	var out bytes.Buffer
	out.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	out.Write(ts[:])
	out.WriteByte(algoECDH)
	out.WriteByte(byte(len(oidCurve25519)))
	out.Write(oidCurve25519)
	point := make([]byte, 33)
	point[0] = 0x40
	for i := 1; i < len(point); i++ {
		point[i] = byte(i + 1)
	}
	out.Write(encodeMPI(point))
	out.Write([]byte{3, 1, hashSHA256, symAES256})
	return out.Bytes()
}

func buildRSAPrimaryBody(created uint32, pub *rsa.PublicKey) []byte {
	var out bytes.Buffer
	out.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	out.Write(ts[:])
	out.WriteByte(algoRSAEncryptOrSign)
	out.Write(encodeMPI(pub.N.Bytes()))
	out.Write(encodeMPI(big.NewInt(int64(pub.E)).Bytes()))
	return out.Bytes()
}

func buildECDSAPrimaryBody(created uint32, pub *ecdsa.PublicKey) []byte {
	var out bytes.Buffer
	out.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	out.Write(ts[:])
	out.WriteByte(algoECDSA)
	out.WriteByte(byte(len(oidNISTP256)))
	out.Write(oidNISTP256)
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	point := make([]byte, 65)
	point[0] = 0x04
	copy(point[1:33], xBytes)
	copy(point[33:65], yBytes)
	out.Write(encodeMPI(point))
	return out.Bytes()
}

func v4KeyPrefix(rawBody []byte) []byte {
	out := make([]byte, 3+len(rawBody))
	out[0] = 0x99
	binary.BigEndian.PutUint16(out[1:3], uint16(len(rawBody)))
	copy(out[3:], rawBody)
	return out
}

func uidPrefix(uid []byte) []byte {
	out := make([]byte, 5+len(uid))
	out[0] = 0xB4
	binary.BigEndian.PutUint32(out[1:5], uint32(len(uid)))
	copy(out[5:], uid)
	return out
}

func signV4Packet(
	sigType byte,
	pubAlgo byte,
	hashAlgo byte,
	hashedSubpackets []byte,
	signFn func(digest []byte) ([]byte, error),
	dataPrefixes ...[]byte,
) []byte {
	var header bytes.Buffer
	header.WriteByte(4)
	header.WriteByte(sigType)
	header.WriteByte(pubAlgo)
	header.WriteByte(hashAlgo)
	var hsLen [2]byte
	binary.BigEndian.PutUint16(hsLen[:], uint16(len(hashedSubpackets)))
	header.Write(hsLen[:])
	header.Write(hashedSubpackets)

	var trailer [6]byte
	trailer[0] = 4
	trailer[1] = 0xFF
	binary.BigEndian.PutUint32(trailer[2:6], uint32(header.Len()))

	h := sha256.New()
	if hashAlgo == hashSHA512 {
		h = sha512.New()
	}
	for _, prefix := range dataPrefixes {
		h.Write(prefix)
	}
	h.Write(header.Bytes())
	h.Write(trailer[:])
	digest := h.Sum(nil)

	sigMaterial, err := signFn(digest)
	if err != nil {
		panic(err)
	}

	var pkt bytes.Buffer
	pkt.Write(header.Bytes())
	pkt.Write([]byte{0, 0})
	pkt.Write(digest[:2])
	pkt.Write(sigMaterial)
	return pkt.Bytes()
}

func ed25519Signer(priv ed25519.PrivateKey) func([]byte) ([]byte, error) {
	return func(digest []byte) ([]byte, error) {
		sig := ed25519.Sign(priv, digest)
		var out bytes.Buffer
		out.Write(encodeMPI(sig[:32]))
		out.Write(encodeMPI(sig[32:]))
		return out.Bytes(), nil
	}
}

func rsaSigner(priv *rsa.PrivateKey) func([]byte) ([]byte, error) {
	return func(digest []byte) ([]byte, error) {
		sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest)
		if err != nil {
			return nil, err
		}
		return encodeMPI(sig), nil
	}
}

func ecdsaSigner(priv *ecdsa.PrivateKey) func([]byte) ([]byte, error) {
	return func(digest []byte) ([]byte, error) {
		r, s, err := ecdsa.Sign(rand.Reader, priv, digest)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		out.Write(encodeMPI(r.Bytes()))
		out.Write(encodeMPI(s.Bytes()))
		return out.Bytes(), nil
	}
}

type syntheticEdKeyOpts struct {
	created           uint32
	primaryExpireSecs uint32
	subkeyExpireSecs  uint32
	subkeyFlags       byte
	hashAlgo          byte
	includeSubkey     bool
	revokePrimary     bool
	corruptSelfSig    bool
	corruptSubkeySig  bool
	frankensteinSub   bool
	includeRenewal    bool
	renewalExpireSecs uint32
}

func buildSyntheticEd25519Key(t *testing.T, opts syntheticEdKeyOpts) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	if opts.hashAlgo == 0 {
		opts.hashAlgo = hashSHA256
	}
	if opts.subkeyFlags == 0 {
		opts.subkeyFlags = keyFlagEncryptComms | keyFlagEncryptStorage
	}
	primaryBody := buildEd25519PrimaryBody(opts.created, pub)
	uid := []byte("Alice Example <alice@example.test>")

	var selfSubs bytes.Buffer
	selfSubs.Write(makeUint32Subpacket(subpktSigCreation, opts.created))
	selfSubs.Write(makeSubpacket(subpktKeyFlags, []byte{0x03}))
	if opts.primaryExpireSecs > 0 {
		selfSubs.Write(makeUint32Subpacket(subpktKeyExpiration, opts.primaryExpireSecs))
	}
	selfSig := signV4Packet(0x13, algoEdDSALegacy, opts.hashAlgo, selfSubs.Bytes(), ed25519Signer(priv), v4KeyPrefix(primaryBody), uidPrefix(uid))
	if opts.corruptSelfSig {
		selfSig[len(selfSig)-1] ^= 0xFF
	}

	var blob bytes.Buffer
	blob.Write(wrapNewPacket(tagPublicKey, primaryBody))
	if opts.revokePrimary {
		revSubs := makeUint32Subpacket(subpktSigCreation, opts.created+10)
		revSig := signV4Packet(sigKeyRevocation, algoEdDSALegacy, opts.hashAlgo, revSubs, ed25519Signer(priv), v4KeyPrefix(primaryBody))
		blob.Write(wrapNewPacket(tagSignature, revSig))
	}
	blob.Write(wrapNewPacket(tagUserID, uid))
	blob.Write(wrapNewPacket(tagSignature, selfSig))

	if opts.includeRenewal {
		var renewSubs bytes.Buffer
		renewSubs.Write(makeUint32Subpacket(subpktSigCreation, opts.created+3600))
		renewSubs.Write(makeSubpacket(subpktKeyFlags, []byte{0x03}))
		if opts.renewalExpireSecs > 0 {
			renewSubs.Write(makeUint32Subpacket(subpktKeyExpiration, opts.renewalExpireSecs))
		}
		renewSig := signV4Packet(0x13, algoEdDSALegacy, opts.hashAlgo, renewSubs.Bytes(), ed25519Signer(priv), v4KeyPrefix(primaryBody), uidPrefix(uid))
		blob.Write(wrapNewPacket(tagSignature, renewSig))
	}

	if opts.includeSubkey {
		subBody := buildCurve25519SubkeyBody(opts.created)
		var bindSubs bytes.Buffer
		bindSubs.Write(makeUint32Subpacket(subpktSigCreation, opts.created))
		bindSubs.Write(makeSubpacket(subpktKeyFlags, []byte{opts.subkeyFlags}))
		if opts.subkeyExpireSecs > 0 {
			bindSubs.Write(makeUint32Subpacket(subpktKeyExpiration, opts.subkeyExpireSecs))
		}
		signerPriv := priv
		if opts.frankensteinSub {
			_, otherPriv, genErr := ed25519.GenerateKey(rand.Reader)
			if genErr != nil {
				t.Fatalf("generate attacker ed25519 key: %v", genErr)
			}
			signerPriv = otherPriv
		}
		bindSig := signV4Packet(sigSubkeyBinding, algoEdDSALegacy, opts.hashAlgo, bindSubs.Bytes(), ed25519Signer(signerPriv), v4KeyPrefix(primaryBody), v4KeyPrefix(subBody))
		if opts.corruptSubkeySig {
			bindSig[len(bindSig)-1] ^= 0xFF
		}
		blob.Write(wrapNewPacket(tagPublicSubkey, subBody))
		blob.Write(wrapNewPacket(tagSignature, bindSig))
	}
	return encodeArmored(blob.Bytes(), true)
}

func TestValidatePublicKeyAcceptsEd25519Curve25519(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-24 * time.Hour).Unix())
	armor := buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
		created:           created,
		primaryExpireSecs: uint32((365 * 24 * time.Hour).Seconds()),
		subkeyExpireSecs:  uint32((180 * 24 * time.Hour).Seconds()),
		includeSubkey:     true,
	})
	validated, err := ValidatePublicKey(armor, now)
	if err != nil {
		t.Fatalf("ValidatePublicKey failed: %v", err)
	}
	if validated.PrimaryAlgo != "Ed25519" || validated.EncryptionAlgo != "Curve25519" {
		t.Fatalf("unexpected algorithms: %+v", validated)
	}
	if len(validated.Fingerprint) != 40 {
		t.Fatalf("expected 40-char v4 fingerprint, got %q", validated.Fingerprint)
	}
	if validated.ExpiresAt == nil {
		t.Fatal("expected effective expiry from encryption subkey")
	}
	wantExp := time.Unix(int64(created), 0).UTC().Add(180 * 24 * time.Hour)
	if !validated.ExpiresAt.Equal(wantExp) {
		t.Fatalf("effective expiry = %v, want %v", validated.ExpiresAt, wantExp)
	}
}

func TestValidatePublicKeyAcceptsRSA2048AndECDSAP256(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-2 * time.Hour).Unix())

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa 2048: %v", err)
	}
	rsaBody := buildRSAPrimaryBody(created, &rsaPriv.PublicKey)
	uid := []byte("Bob Example <bob@example.test>")
	var rsaSubs bytes.Buffer
	rsaSubs.Write(makeUint32Subpacket(subpktSigCreation, created))
	rsaSubs.Write(makeSubpacket(subpktKeyFlags, []byte{0x03 | keyFlagEncryptComms}))
	rsaSig := signV4Packet(0x13, algoRSAEncryptOrSign, hashSHA256, rsaSubs.Bytes(), rsaSigner(rsaPriv), v4KeyPrefix(rsaBody), uidPrefix(uid))
	var rsaBlob bytes.Buffer
	rsaBlob.Write(wrapNewPacket(tagPublicKey, rsaBody))
	rsaBlob.Write(wrapNewPacket(tagUserID, uid))
	rsaBlob.Write(wrapNewPacket(tagSignature, rsaSig))
	validatedRSA, err := ValidatePublicKey(encodeArmored(rsaBlob.Bytes(), true), now)
	if err != nil {
		t.Fatalf("RSA-2048 rejected: %v", err)
	}
	if validatedRSA.PrimaryAlgo != "RSA" || validatedRSA.EncryptionAlgo != "RSA" {
		t.Fatalf("unexpected RSA algos: %+v", validatedRSA)
	}

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa p256: %v", err)
	}
	ecBody := buildECDSAPrimaryBody(created, &ecPriv.PublicKey)
	subBody := buildCurve25519SubkeyBody(created)
	var ecSubs bytes.Buffer
	ecSubs.Write(makeUint32Subpacket(subpktSigCreation, created))
	ecSubs.Write(makeSubpacket(subpktKeyFlags, []byte{0x03}))
	ecSelf := signV4Packet(0x13, algoECDSA, hashSHA256, ecSubs.Bytes(), ecdsaSigner(ecPriv), v4KeyPrefix(ecBody), uidPrefix(uid))
	var bindSubs bytes.Buffer
	bindSubs.Write(makeUint32Subpacket(subpktSigCreation, created))
	bindSubs.Write(makeSubpacket(subpktKeyFlags, []byte{keyFlagEncryptComms}))
	ecBind := signV4Packet(sigSubkeyBinding, algoECDSA, hashSHA256, bindSubs.Bytes(), ecdsaSigner(ecPriv), v4KeyPrefix(ecBody), v4KeyPrefix(subBody))
	var ecBlob bytes.Buffer
	ecBlob.Write(wrapNewPacket(tagPublicKey, ecBody))
	ecBlob.Write(wrapNewPacket(tagUserID, uid))
	ecBlob.Write(wrapNewPacket(tagSignature, ecSelf))
	ecBlob.Write(wrapNewPacket(tagPublicSubkey, subBody))
	ecBlob.Write(wrapNewPacket(tagSignature, ecBind))
	validatedEC, err := ValidatePublicKey(encodeArmored(ecBlob.Bytes(), true), now)
	if err != nil {
		t.Fatalf("ECDSA P-256 + Curve25519 rejected: %v", err)
	}
	if validatedEC.PrimaryAlgo != "ECDSA" || validatedEC.EncryptionAlgo != "Curve25519" {
		t.Fatalf("unexpected ECDSA algos: %+v", validatedEC)
	}
}

func TestValidatePublicKeyAcceptsRenewedMultiSignatureKey(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-48 * time.Hour).Unix())
	armor := buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
		created:           created,
		primaryExpireSecs: 60,
		includeRenewal:    true,
		renewalExpireSecs: uint32((365 * 24 * time.Hour).Seconds()),
		includeSubkey:     true,
	})
	validated, err := ValidatePublicKey(armor, now)
	if err != nil {
		t.Fatalf("renewed multi-signature key should be accepted: %v", err)
	}
	if validated.ExpiresAt == nil || !validated.ExpiresAt.After(now.Add(300*24*time.Hour)) {
		t.Fatalf("expected renewed expiry far in the future, got %v", validated.ExpiresAt)
	}
}

func TestValidatePublicKeyRejectsSecurityViolations(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-24 * time.Hour).Unix())

	cases := []struct {
		name  string
		armor string
		want  error
	}{
		{
			name:  "oversized",
			armor: strings.Repeat("A", MaxArmoredKeyBytes+1),
			want:  ErrOversizedKey,
		},
		{
			name:  "private key armor",
			armor: "-----BEGIN PGP PRIVATE KEY BLOCK-----\n\nAAAA\n-----END PGP PRIVATE KEY BLOCK-----\n",
			want:  ErrPrivateKeyMaterial,
		},
		{
			name: "forged self-signature",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:        created,
				includeSubkey:  true,
				corruptSelfSig: true,
			}),
			want: ErrMissingSelfSignature,
		},
		{
			name: "frankenstein foreign-signed encryption subkey",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:         created,
				includeSubkey:   true,
				frankensteinSub: true,
			}),
			want: ErrMissingEncryptionKey,
		},
		{
			name: "corrupted subkey binding signature",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:          created,
				includeSubkey:    true,
				corruptSubkeySig: true,
			}),
			want: ErrMissingEncryptionKey,
		},
		{
			name: "signing-only subkey without encrypt flags",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:       created,
				includeSubkey: true,
				subkeyFlags:   0x02,
			}),
			want: ErrMissingEncryptionKey,
		},
		{
			name: "revoked primary key",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:       created,
				includeSubkey: true,
				revokePrimary: true,
			}),
			want: ErrRevokedKey,
		},
		{
			name: "expired primary key",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:           created,
				primaryExpireSecs: 60,
				includeSubkey:     true,
			}),
			want: ErrExpiredKey,
		},
		{
			name: "expired encryption subkey leaves no active encryption key",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:          created,
				subkeyExpireSecs: 60,
				includeSubkey:    true,
			}),
			want: ErrMissingEncryptionKey,
		},
		{
			name: "weak SHA-1 hash rejected",
			armor: buildSyntheticEd25519Key(t, syntheticEdKeyOpts{
				created:       created,
				hashAlgo:      2,
				includeSubkey: true,
			}),
			want: ErrWeakKeyAlgorithm,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidatePublicKey(tc.armor, now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got error %v, want %v", err, tc.want)
			}
		})
	}
}

func TestValidatePublicKeyRejectsWeakRSA1024AndSecretPacket(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-time.Hour).Unix())

	weakPriv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate rsa 1024: %v", err)
	}
	weakArmor := encodeArmored(wrapNewPacket(tagPublicKey, buildRSAPrimaryBody(created, &weakPriv.PublicKey)), true)
	if _, err := ValidatePublicKey(weakArmor, now); !errors.Is(err, ErrWeakKeyAlgorithm) {
		t.Fatalf("expected ErrWeakKeyAlgorithm for RSA-1024, got %v", err)
	}

	secretArmor := encodeArmored(wrapNewPacket(tagSecretKey, []byte{4, 0, 0, 0, 1, 1, 0, 0}), true)
	if _, err := ValidatePublicKey(secretArmor, now); !errors.Is(err, ErrPrivateKeyMaterial) {
		t.Fatalf("expected ErrPrivateKeyMaterial for embedded secret key packet, got %v", err)
	}
}

func TestValidatePublicKeyRealGPGKey(t *testing.T) {
	gpgPath, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg not installed")
	}
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatalf("chmod gpg home: %v", err)
	}
	batchPath := filepath.Join(home, "batch.txt")
	batch := "Key-Type: eddsa\nKey-Curve: ed25519\nKey-Usage: sign\nSubkey-Type: ecdh\nSubkey-Curve: cv25519\nSubkey-Usage: encrypt\nName-Real: Sesame Test\nName-Email: gpg-test@example.test\nExpire-Date: 1y\n%no-protection\n%commit\n"
	if err := os.WriteFile(batchPath, []byte(batch), 0o600); err != nil {
		t.Fatalf("write batch: %v", err)
	}
	genCmd := exec.Command(gpgPath, "--homedir", home, "--batch", "--pinentry-mode", "loopback", "--generate-key", batchPath)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("gpg generate-key failed: %v: %s", err, out)
	}
	expCmd := exec.Command(gpgPath, "--homedir", home, "--armor", "--export", "gpg-test@example.test")
	armoredBytes, err := expCmd.Output()
	if err != nil {
		t.Fatalf("gpg export failed: %v", err)
	}
	validated, err := ValidatePublicKey(string(armoredBytes), time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("real gpg Ed25519+Curve25519 key rejected: %v", err)
	}
	if validated.PrimaryAlgo != "Ed25519" || validated.EncryptionAlgo != "Curve25519" {
		t.Fatalf("unexpected real gpg algos: %+v", validated)
	}
	if validated.ExpiresAt == nil {
		t.Fatal("expected non-nil expiry on 1y gpg key")
	}
}

func TestWKDHashMatchesRFCVector(t *testing.T) {
	got := WKDHash("Joe.Doe")
	want := "iy9q119eutrkn8s1mk4r39qejnbu3n5q"
	if got != want {
		t.Fatalf("WKDHash(Joe.Doe) = %q, want %q", got, want)
	}
}

func TestValidatePublicKeySecurityHardeningRegressions(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	created := uint32(now.Add(-time.Hour).Unix())
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519: %v", err)
	}
	primaryBody := buildEd25519PrimaryBody(created, pub)
	uid := []byte("Hardening Test <hardening@example.test>")

	var selfSubs bytes.Buffer
	selfSubs.Write(makeUint32Subpacket(subpktSigCreation, created))
	selfSubs.Write(makeUint32Subpacket(subpktSigExpiration, 7200))
	selfSubs.Write(makeSubpacket(subpktKeyFlags, []byte{0x03}))
	selfSig := signV4Packet(0x13, algoEdDSALegacy, hashSHA256, selfSubs.Bytes(), ed25519Signer(priv), v4KeyPrefix(primaryBody), uidPrefix(uid))

	subBody := buildCurve25519SubkeyBody(created)
	var bindSubs bytes.Buffer
	bindSubs.Write(makeUint32Subpacket(subpktSigCreation, created))
	bindSubs.Write(makeSubpacket(subpktKeyFlags, []byte{keyFlagEncryptComms}))
	bindSig := signV4Packet(sigSubkeyBinding, algoEdDSALegacy, hashSHA256, bindSubs.Bytes(), ed25519Signer(priv), v4KeyPrefix(primaryBody), v4KeyPrefix(subBody))

	var sigExpBlob bytes.Buffer
	sigExpBlob.Write(wrapNewPacket(tagPublicKey, primaryBody))
	sigExpBlob.Write(wrapNewPacket(tagUserID, uid))
	sigExpBlob.Write(wrapNewPacket(tagSignature, selfSig))
	sigExpBlob.Write(wrapNewPacket(tagPublicSubkey, subBody))
	sigExpBlob.Write(wrapNewPacket(tagSignature, bindSig))
	validated, err := ValidatePublicKey(encodeArmored(sigExpBlob.Bytes(), true), now)
	if err != nil {
		t.Fatalf("sigExpiration key failed: %v", err)
	}
	wantExp := time.Unix(int64(created), 0).UTC().Add(7200 * time.Second)
	if validated.ExpiresAt == nil || !validated.ExpiresAt.Equal(wantExp) {
		t.Fatalf("sigExpiration must cap ExpiresAt: got %v want %v", validated.ExpiresAt, wantExp)
	}

	var certRevBlob bytes.Buffer
	certRevBlob.Write(wrapNewPacket(tagPublicKey, primaryBody))
	certRevBlob.Write(wrapNewPacket(tagUserID, uid))
	certRevBlob.Write(wrapNewPacket(tagSignature, selfSig))
	revSubs := makeUint32Subpacket(subpktSigCreation, created+10)
	certRevSig := signV4Packet(sigCertRevocation, algoEdDSALegacy, hashSHA256, revSubs, ed25519Signer(priv), v4KeyPrefix(primaryBody), uidPrefix(uid))
	certRevBlob.Write(wrapNewPacket(tagSignature, certRevSig))
	certRevBlob.Write(wrapNewPacket(tagPublicSubkey, subBody))
	certRevBlob.Write(wrapNewPacket(tagSignature, bindSig))
	if _, err := ValidatePublicKey(encodeArmored(certRevBlob.Bytes(), true), now); !errors.Is(err, ErrMissingSelfSignature) {
		t.Fatalf("revoked sole UID should fail with ErrMissingSelfSignature, got %v", err)
	}

	var badECDH bytes.Buffer
	badECDH.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], created)
	badECDH.Write(ts[:])
	badECDH.WriteByte(algoECDH)
	badECDH.WriteByte(byte(len(oidCurve25519)))
	badECDH.Write(oidCurve25519)
	badECDH.Write(encodeMPI([]byte{0x01}))
	badECDH.Write([]byte{3, 1, hashSHA256, symAES256})
	var badECDHBlob bytes.Buffer
	badECDHBlob.Write(wrapNewPacket(tagPublicKey, primaryBody))
	badECDHBlob.Write(wrapNewPacket(tagUserID, uid))
	badECDHBlob.Write(wrapNewPacket(tagSignature, selfSig))
	badECDHBlob.Write(wrapNewPacket(tagPublicSubkey, badECDH.Bytes()))
	badECDHBlob.Write(wrapNewPacket(tagSignature, bindSig))
	if _, err := ValidatePublicKey(encodeArmored(badECDHBlob.Bytes(), true), now); !errors.Is(err, ErrMalformedPacket) {
		t.Fatalf("1-byte bogus ECDH point should fail with ErrMalformedPacket, got %v", err)
	}
}
