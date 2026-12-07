package pgpcheck

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"math/big"
	"math/bits"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxArmoredKeyBytes = 64 * 1024
	maxPackets         = 64
	minRSABits         = 2048
	maxRSABits         = 8192
	maxFutureSkew      = 5 * time.Minute

	armorBeginPublic  = "-----BEGIN PGP PUBLIC KEY BLOCK-----"
	armorEndPublic    = "-----END PGP PUBLIC KEY BLOCK-----"
	armorPrivateToken = "PRIVATE KEY"

	tagSignature     = 2
	tagSecretKey     = 5
	tagPublicKey     = 6
	tagSecretSubkey  = 7
	tagUserID        = 13
	tagPublicSubkey  = 14
	tagUserAttribute = 17

	algoRSAEncryptOrSign = 1
	algoRSAEncryptOnly   = 2
	algoRSASignOnly      = 3
	algoECDH             = 18
	algoECDSA            = 19
	algoEdDSALegacy      = 22
	algoX25519           = 25
	algoX448             = 26
	algoEd25519          = 27
	algoEd448            = 28

	hashSHA256 = 8
	hashSHA384 = 9
	hashSHA512 = 10

	symAES128 = 7
	symAES192 = 8
	symAES256 = 9

	sigSubkeyBinding    = 0x18
	sigDirectKey        = 0x1f
	sigKeyRevocation    = 0x20
	sigSubkeyRevocation = 0x28
	sigCertRevocation   = 0x30

	subpktSigCreation   = 2
	subpktSigExpiration = 3
	subpktKeyExpiration = 9
	subpktKeyFlags      = 27

	keyFlagEncryptComms   = 0x04
	keyFlagEncryptStorage = 0x08
)

var (
	ErrOversizedKey         = errors.New("openpgp key exceeds size limit")
	ErrPrivateKeyMaterial   = errors.New("openpgp private key material is forbidden")
	ErrInvalidArmor         = errors.New("openpgp public key armor is invalid")
	ErrInvalidChecksum      = errors.New("openpgp armor checksum is invalid")
	ErrMalformedPacket      = errors.New("openpgp packet structure is invalid")
	ErrWeakKeyAlgorithm     = errors.New("openpgp key algorithm or hash is too weak")
	ErrMissingEncryptionKey = errors.New("openpgp key lacks an active encryption key")
	ErrRevokedKey           = errors.New("openpgp key is revoked")
	ErrExpiredKey           = errors.New("openpgp key is expired")
	ErrMissingSelfSignature = errors.New("openpgp key lacks a valid self-signature")
	ErrInvalidSignature     = errors.New("openpgp cryptographic signature verification failed")
)

var (
	oidEd25519    = []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0xda, 0x47, 0x0f, 0x01}
	oidCurve25519 = []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0x97, 0x55, 0x01, 0x05, 0x01}
	oidNISTP256   = []byte{0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07}
	oidNISTP384   = []byte{0x2b, 0x81, 0x04, 0x00, 0x22}
	oidNISTP521   = []byte{0x2b, 0x81, 0x04, 0x00, 0x23}
)

type ValidatedKey struct {
	Fingerprint    string
	PrimaryAlgo    string
	EncryptionAlgo string
	Armor          string
	Binary         []byte
	ExpiresAt      *time.Time
}

type parsedPacket struct {
	tag  byte
	body []byte
}

type parsedKeyPacket struct {
	version       byte
	createdAt     time.Time
	algo          byte
	algoName      string
	encryptCap    bool
	fingerprint   string
	rawBody       []byte
	edPub         ed25519.PublicKey
	rsaPub        *rsa.PublicKey
	ecdsaPub      *ecdsa.PublicKey
	revoked       bool
	bestBindTime  time.Time
	hasBindingSig bool
	canEncrypt    bool
	expiresAt     *time.Time
}

func ValidatePublicKey(armored string, now time.Time) (ValidatedKey, error) {
	nowUTC := now.UTC()
	if len(armored) == 0 || len(armored) > MaxArmoredKeyBytes || !utf8.ValidString(armored) {
		return ValidatedKey{}, ErrOversizedKey
	}
	if strings.Contains(strings.ToUpper(armored), armorPrivateToken) {
		return ValidatedKey{}, ErrPrivateKeyMaterial
	}
	normalized := strings.ReplaceAll(armored, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	binaryKey, hasCRC, err := decodeArmor(trimmed, armorBeginPublic, armorEndPublic)
	if err != nil {
		return ValidatedKey{}, err
	}
	packets, err := parsePackets(binaryKey)
	if err != nil {
		return ValidatedKey{}, err
	}
	if len(packets) == 0 {
		return ValidatedKey{}, ErrMalformedPacket
	}
	for _, pkt := range packets {
		if pkt.tag == tagSecretKey || pkt.tag == tagSecretSubkey {
			return ValidatedKey{}, ErrPrivateKeyMaterial
		}
	}
	if packets[0].tag != tagPublicKey {
		return ValidatedKey{}, ErrMalformedPacket
	}

	var primary *parsedKeyPacket
	var subkeys []*parsedKeyPacket
	var currentSubkey *parsedKeyPacket
	var currentUserID []byte
	var currentUserAttr []byte
	var primaryDirectBestTime time.Time
	var primaryDirectHasSelfSig bool
	var primaryDirectExpiresAt *time.Time
	var primaryDirectEncryptFlag bool
	type certState struct {
		hasSelfSig  bool
		bestTime    time.Time
		expiresAt   *time.Time
		encryptFlag bool
		revoked     bool
		revokedAt   time.Time
	}
	var certs []*certState
	var currentCert *certState
	var sawWeakSig bool

	for idx, pkt := range packets {
		switch pkt.tag {
		case tagPublicKey:
			if idx != 0 {
				return ValidatedKey{}, ErrMalformedPacket
			}
			k, err := parseKeyMaterial(pkt.body, false)
			if err != nil {
				return ValidatedKey{}, err
			}
			if k.version == 4 && !hasCRC {
				return ValidatedKey{}, ErrInvalidChecksum
			}
			if k.createdAt.After(nowUTC.Add(maxFutureSkew)) {
				return ValidatedKey{}, ErrMalformedPacket
			}
			primary = k
		case tagPublicSubkey:
			if primary == nil {
				return ValidatedKey{}, ErrMalformedPacket
			}
			k, err := parseKeyMaterial(pkt.body, true)
			if err != nil {
				return ValidatedKey{}, err
			}
			if k.version != primary.version {
				return ValidatedKey{}, ErrMalformedPacket
			}
			if k.createdAt.After(nowUTC.Add(maxFutureSkew)) {
				return ValidatedKey{}, ErrMalformedPacket
			}
			subkeys = append(subkeys, k)
			currentSubkey = k
			currentUserID = nil
			currentUserAttr = nil
			currentCert = nil
		case tagUserID:
			currentUserID = pkt.body
			currentUserAttr = nil
			currentSubkey = nil
			currentCert = &certState{}
			certs = append(certs, currentCert)
		case tagUserAttribute:
			currentUserAttr = pkt.body
			currentUserID = nil
			currentSubkey = nil
			currentCert = &certState{}
			certs = append(certs, currentCert)
		case tagSignature:
			sig, err := parseSignaturePacket(pkt.body)
			if errors.Is(err, ErrWeakKeyAlgorithm) {
				if sig.sigType == sigKeyRevocation {
					return ValidatedKey{}, ErrRevokedKey
				}
				if sig.sigType == sigSubkeyRevocation && currentSubkey != nil {
					currentSubkey.revoked = true
				}
				sawWeakSig = true
				continue
			}
			if err != nil {
				return ValidatedKey{}, err
			}
			if sig.sigCreation.IsZero() || sig.sigCreation.After(nowUTC.Add(maxFutureSkew)) {
				continue
			}
			isRevocationSig := sig.sigType == sigKeyRevocation || sig.sigType == sigSubkeyRevocation || sig.sigType == sigCertRevocation
			if !isRevocationSig && sig.sigExpiration > 0 && !sig.sigCreation.Add(time.Duration(sig.sigExpiration)*time.Second).After(nowUTC) {
				continue
			}
			switch sig.sigType {
			case sigKeyRevocation:
				if verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary)) {
					return ValidatedKey{}, ErrRevokedKey
				}
			case sigSubkeyRevocation:
				if currentSubkey != nil && verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary), subkeyHashPrefix(currentSubkey)) {
					currentSubkey.revoked = true
				}
			case sigSubkeyBinding:
				if currentSubkey == nil {
					continue
				}
				if !verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary), subkeyHashPrefix(currentSubkey)) {
					continue
				}
				if !currentSubkey.hasBindingSig || sig.sigCreation.After(currentSubkey.bestBindTime) {
					currentSubkey.hasBindingSig = true
					currentSubkey.bestBindTime = sig.sigCreation
					currentSubkey.canEncrypt = currentSubkey.encryptCap && sig.hasKeyFlags && (sig.keyFlags&(keyFlagEncryptComms|keyFlagEncryptStorage)) != 0
					currentSubkey.expiresAt = effectiveSigKeyExpiry(currentSubkey.createdAt, sig)
				}
			case sigDirectKey:
				if currentSubkey != nil || currentUserID != nil || currentUserAttr != nil {
					continue
				}
				if !verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary)) {
					continue
				}
				if !primaryDirectHasSelfSig || sig.sigCreation.After(primaryDirectBestTime) {
					primaryDirectHasSelfSig = true
					primaryDirectBestTime = sig.sigCreation
					primaryDirectEncryptFlag = primary.encryptCap && sig.hasKeyFlags && (sig.keyFlags&(keyFlagEncryptComms|keyFlagEncryptStorage)) != 0
					primaryDirectExpiresAt = effectiveSigKeyExpiry(primary.createdAt, sig)
				}
			case 0x10, 0x11, 0x12, 0x13:
				if currentSubkey != nil || currentCert == nil {
					continue
				}
				var extra []byte
				if currentUserID != nil {
					extra = userIDHashPrefix(currentUserID)
				} else if currentUserAttr != nil {
					extra = userAttrHashPrefix(currentUserAttr)
				} else {
					continue
				}
				if !verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary), extra) {
					continue
				}
				if !currentCert.hasSelfSig || sig.sigCreation.After(currentCert.bestTime) {
					currentCert.hasSelfSig = true
					currentCert.bestTime = sig.sigCreation
					currentCert.encryptFlag = primary.encryptCap && sig.hasKeyFlags && (sig.keyFlags&(keyFlagEncryptComms|keyFlagEncryptStorage)) != 0
					currentCert.expiresAt = effectiveSigKeyExpiry(primary.createdAt, sig)
				}
			case sigCertRevocation:
				if currentSubkey != nil || currentCert == nil {
					continue
				}
				var extra []byte
				if currentUserID != nil {
					extra = userIDHashPrefix(currentUserID)
				} else if currentUserAttr != nil {
					extra = userAttrHashPrefix(currentUserAttr)
				} else {
					continue
				}
				if verifyPacketSignature(primary, sig, primaryKeyHashPrefix(primary), extra) {
					if !currentCert.revoked || sig.sigCreation.After(currentCert.revokedAt) {
						currentCert.revoked = true
						currentCert.revokedAt = sig.sigCreation
					}
				}
			}
		default:
			return ValidatedKey{}, ErrMalformedPacket
		}
	}

	if primary == nil {
		return ValidatedKey{}, ErrMalformedPacket
	}
	primaryHasSelfSig := primaryDirectHasSelfSig
	primaryBestTime := primaryDirectBestTime
	primaryExpiresAt := primaryDirectExpiresAt
	primaryEncryptFlag := primaryDirectEncryptFlag
	for _, c := range certs {
		if !c.hasSelfSig {
			continue
		}
		if c.revoked && !c.bestTime.After(c.revokedAt) {
			continue
		}
		if !primaryHasSelfSig || c.bestTime.After(primaryBestTime) {
			primaryHasSelfSig = true
			primaryBestTime = c.bestTime
			primaryExpiresAt = c.expiresAt
			primaryEncryptFlag = c.encryptFlag
		}
	}
	if !primaryHasSelfSig {
		if sawWeakSig {
			return ValidatedKey{}, ErrWeakKeyAlgorithm
		}
		return ValidatedKey{}, ErrMissingSelfSignature
	}
	if primaryExpiresAt != nil && !primaryExpiresAt.After(nowUTC) {
		return ValidatedKey{}, ErrExpiredKey
	}

	encAlgo := ""
	var encExpiresAt *time.Time
	hasActiveEnc := false
	for _, sub := range subkeys {
		if !sub.hasBindingSig || sub.revoked || !sub.canEncrypt {
			continue
		}
		if sub.expiresAt != nil && !sub.expiresAt.After(nowUTC) {
			continue
		}
		if !hasActiveEnc {
			hasActiveEnc = true
			encAlgo = sub.algoName
			encExpiresAt = sub.expiresAt
		} else if encExpiresAt != nil && (sub.expiresAt == nil || sub.expiresAt.After(*encExpiresAt)) {
			encAlgo = sub.algoName
			encExpiresAt = sub.expiresAt
		}
	}
	if encAlgo == "" && primary.encryptCap && primaryEncryptFlag {
		encAlgo = primary.algoName
		encExpiresAt = primaryExpiresAt
	}
	if encAlgo == "" {
		return ValidatedKey{}, ErrMissingEncryptionKey
	}

	effectiveExpiry := primaryExpiresAt
	if encExpiresAt != nil && (effectiveExpiry == nil || encExpiresAt.Before(*effectiveExpiry)) {
		effectiveExpiry = encExpiresAt
	}

	return ValidatedKey{
		Fingerprint:    primary.fingerprint,
		PrimaryAlgo:    primary.algoName,
		EncryptionAlgo: encAlgo,
		Armor:          trimmed + "\n",
		Binary:         binaryKey,
		ExpiresAt:      effectiveExpiry,
	}, nil
}

func primaryKeyHashPrefix(k *parsedKeyPacket) []byte {
	return keyHashPrefix(k)
}

func subkeyHashPrefix(k *parsedKeyPacket) []byte {
	return keyHashPrefix(k)
}

func keyHashPrefix(k *parsedKeyPacket) []byte {
	if k.version == 6 {
		out := make([]byte, 5+len(k.rawBody))
		out[0] = 0x9B
		binary.BigEndian.PutUint32(out[1:5], uint32(len(k.rawBody)))
		copy(out[5:], k.rawBody)
		return out
	}
	out := make([]byte, 3+len(k.rawBody))
	out[0] = 0x99
	binary.BigEndian.PutUint16(out[1:3], uint16(len(k.rawBody)))
	copy(out[3:], k.rawBody)
	return out
}

func userIDHashPrefix(uid []byte) []byte {
	out := make([]byte, 5+len(uid))
	out[0] = 0xB4
	binary.BigEndian.PutUint32(out[1:5], uint32(len(uid)))
	copy(out[5:], uid)
	return out
}

func userAttrHashPrefix(attr []byte) []byte {
	out := make([]byte, 5+len(attr))
	out[0] = 0xD1
	binary.BigEndian.PutUint32(out[1:5], uint32(len(attr)))
	copy(out[5:], attr)
	return out
}

func newHashForAlgo(hashAlgo byte) (hash.Hash, crypto.Hash, bool) {
	switch hashAlgo {
	case hashSHA256:
		return sha256.New(), crypto.SHA256, true
	case hashSHA384:
		return sha512.New384(), crypto.SHA384, true
	case hashSHA512:
		return sha512.New(), crypto.SHA512, true
	default:
		return nil, 0, false
	}
}

func verifyPacketSignature(signer *parsedKeyPacket, sig parsedSig, prefixes ...[]byte) bool {
	if signer == nil || sig.pubAlgo != signer.algo || sig.version != signer.version {
		return false
	}
	h, cryptoHash, ok := newHashForAlgo(sig.hashAlgo)
	if !ok {
		return false
	}
	if sig.version == 6 {
		h.Write(sig.v6Salt)
	}
	for _, p := range prefixes {
		h.Write(p)
	}
	h.Write(sig.signedHeader)
	if sig.version == 6 {
		var trailer [10]byte
		trailer[0] = 0x06
		trailer[1] = 0xFF
		binary.BigEndian.PutUint64(trailer[2:10], uint64(len(sig.signedHeader)))
		h.Write(trailer[:])
	} else {
		var trailer [6]byte
		trailer[0] = 0x04
		trailer[1] = 0xFF
		binary.BigEndian.PutUint32(trailer[2:6], uint32(len(sig.signedHeader)))
		h.Write(trailer[:])
	}
	digest := h.Sum(nil)
	if len(digest) < 2 || digest[0] != sig.hashPrefix[0] || digest[1] != sig.hashPrefix[1] {
		return false
	}
	switch signer.algo {
	case algoEdDSALegacy:
		if len(signer.edPub) != ed25519.PublicKeySize {
			return false
		}
		rBytes, rEnd, err := readMPIBytes(sig.sigMaterial)
		if err != nil {
			return false
		}
		sBytes, sEnd, err := readMPIBytes(sig.sigMaterial[rEnd:])
		if err != nil || rEnd+sEnd != len(sig.sigMaterial) {
			return false
		}
		if len(rBytes) > 32 || len(sBytes) > 32 {
			return false
		}
		var rawSig [64]byte
		copy(rawSig[32-len(rBytes):32], rBytes)
		copy(rawSig[64-len(sBytes):64], sBytes)
		return ed25519.Verify(signer.edPub, digest, rawSig[:])
	case algoEd25519:
		if len(signer.edPub) != ed25519.PublicKeySize || len(sig.sigMaterial) != ed25519.SignatureSize {
			return false
		}
		return ed25519.Verify(signer.edPub, digest, sig.sigMaterial)
	case algoRSAEncryptOrSign, algoRSASignOnly:
		if signer.rsaPub == nil {
			return false
		}
		sBytes, sEnd, err := readMPIBytes(sig.sigMaterial)
		if err != nil || sEnd != len(sig.sigMaterial) {
			return false
		}
		kLen := signer.rsaPub.Size()
		if len(sBytes) > kLen {
			return false
		}
		padded := make([]byte, kLen)
		copy(padded[kLen-len(sBytes):], sBytes)
		return rsa.VerifyPKCS1v15(signer.rsaPub, cryptoHash, digest, padded) == nil
	case algoECDSA:
		if signer.ecdsaPub == nil {
			return false
		}
		rBytes, rEnd, err := readMPIBytes(sig.sigMaterial)
		if err != nil {
			return false
		}
		sBytes, sEnd, err := readMPIBytes(sig.sigMaterial[rEnd:])
		if err != nil || rEnd+sEnd != len(sig.sigMaterial) {
			return false
		}
		r := new(big.Int).SetBytes(rBytes)
		s := new(big.Int).SetBytes(sBytes)
		return ecdsa.Verify(signer.ecdsaPub, digest, r, s)
	default:
		return false
	}
}

func decodeArmor(text, begin, end string) ([]byte, bool, error) {
	lines := strings.Split(text, "\n")
	if len(lines) < 3 || lines[0] != begin || lines[len(lines)-1] != end {
		return nil, false, ErrInvalidArmor
	}
	if strings.Count(text, "-----BEGIN ") != 1 || strings.Count(text, "-----END ") != 1 {
		return nil, false, ErrInvalidArmor
	}
	idx := 1
	for idx < len(lines)-1 {
		line := strings.TrimSpace(lines[idx])
		idx++
		if line == "" {
			break
		}
		if !strings.Contains(line, ":") {
			return nil, false, ErrInvalidArmor
		}
	}
	var b64 strings.Builder
	var crcLine string
	for idx < len(lines)-1 {
		line := strings.TrimSpace(lines[idx])
		idx++
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "=") {
			if crcLine != "" || idx != len(lines)-1 {
				return nil, false, ErrInvalidArmor
			}
			crcLine = line[1:]
			break
		}
		b64.WriteString(line)
	}
	if b64.Len() == 0 {
		return nil, false, ErrInvalidArmor
	}
	raw, err := base64.StdEncoding.DecodeString(b64.String())
	if err != nil || len(raw) == 0 {
		return nil, false, ErrInvalidArmor
	}
	if crcLine != "" {
		expected, err := base64.StdEncoding.DecodeString(crcLine)
		if err != nil || len(expected) != 3 {
			return nil, false, ErrInvalidChecksum
		}
		got := crc24(raw)
		want := uint32(expected[0])<<16 | uint32(expected[1])<<8 | uint32(expected[2])
		if got != want {
			return nil, false, ErrInvalidChecksum
		}
		return raw, true, nil
	}
	return raw, false, nil
}

func crc24(data []byte) uint32 {
	const (
		initVal = 0xB704CE
		poly    = 0x1864CFB
	)
	crc := uint32(initVal)
	for _, b := range data {
		crc ^= uint32(b) << 16
		for i := 0; i < 8; i++ {
			crc <<= 1
			if crc&0x1000000 != 0 {
				crc ^= poly
			}
		}
	}
	return crc & 0xFFFFFF
}

func parsePackets(data []byte) ([]parsedPacket, error) {
	var packets []parsedPacket
	pos := 0
	for pos < len(data) {
		if len(packets) >= maxPackets {
			return nil, ErrMalformedPacket
		}
		ptag := data[pos]
		if ptag&0x80 == 0 {
			return nil, ErrMalformedPacket
		}
		pos++
		var tag byte
		var bodyLen int
		if ptag&0x40 != 0 {
			tag = ptag & 0x3F
			if pos >= len(data) {
				return nil, ErrMalformedPacket
			}
			first := data[pos]
			pos++
			switch {
			case first < 192:
				bodyLen = int(first)
			case first <= 223:
				if pos >= len(data) {
					return nil, ErrMalformedPacket
				}
				bodyLen = ((int(first) - 192) << 8) + int(data[pos]) + 192
				pos++
			case first == 255:
				if pos+4 > len(data) {
					return nil, ErrMalformedPacket
				}
				bodyLen = int(binary.BigEndian.Uint32(data[pos : pos+4]))
				pos += 4
			default:
				return nil, ErrMalformedPacket
			}
		} else {
			tag = (ptag >> 2) & 0x0F
			lenType := ptag & 0x03
			switch lenType {
			case 0:
				if pos >= len(data) {
					return nil, ErrMalformedPacket
				}
				bodyLen = int(data[pos])
				pos++
			case 1:
				if pos+2 > len(data) {
					return nil, ErrMalformedPacket
				}
				bodyLen = int(binary.BigEndian.Uint16(data[pos : pos+2]))
				pos += 2
			case 2:
				if pos+4 > len(data) {
					return nil, ErrMalformedPacket
				}
				bodyLen = int(binary.BigEndian.Uint32(data[pos : pos+4]))
				pos += 4
			default:
				return nil, ErrMalformedPacket
			}
		}
		if bodyLen < 0 || pos+bodyLen > len(data) {
			return nil, ErrMalformedPacket
		}
		packets = append(packets, parsedPacket{tag: tag, body: data[pos : pos+bodyLen]})
		pos += bodyLen
	}
	return packets, nil
}

func parseKeyMaterial(body []byte, isSubkey bool) (*parsedKeyPacket, error) {
	if len(body) < 6 {
		return nil, ErrMalformedPacket
	}
	version := body[0]
	var created uint32
	var algo byte
	var material []byte
	var fingerprint string

	switch version {
	case 4:
		created = binary.BigEndian.Uint32(body[1:5])
		algo = body[5]
		material = body[6:]
		h := sha1.New()
		h.Write([]byte{0x99})
		var lenBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], uint16(len(body)))
		h.Write(lenBuf[:])
		h.Write(body)
		fingerprint = strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
	case 6:
		if len(body) < 10 {
			return nil, ErrMalformedPacket
		}
		created = binary.BigEndian.Uint32(body[1:5])
		algo = body[5]
		keyOctets := int(binary.BigEndian.Uint32(body[6:10]))
		if keyOctets <= 0 || 10+keyOctets != len(body) {
			return nil, ErrMalformedPacket
		}
		material = body[10:]
		h := sha256.New()
		h.Write([]byte{0x9B})
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(body)))
		h.Write(lenBuf[:])
		h.Write(body)
		fingerprint = strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
	default:
		return nil, ErrWeakKeyAlgorithm
	}

	pkt := &parsedKeyPacket{
		version:     version,
		createdAt:   time.Unix(int64(created), 0).UTC(),
		algo:        algo,
		fingerprint: fingerprint,
		rawBody:     body,
	}
	if err := populateKeyAlgorithm(pkt, material, isSubkey); err != nil {
		return nil, err
	}
	return pkt, nil
}

func populateKeyAlgorithm(pkt *parsedKeyPacket, material []byte, isSubkey bool) error {
	switch pkt.algo {
	case algoRSAEncryptOrSign, algoRSAEncryptOnly, algoRSASignOnly:
		nBytes, nBits, nEnd, err := readCanonicalMPI(material)
		if err != nil {
			return ErrMalformedPacket
		}
		if nBits < minRSABits || nBits > maxRSABits {
			return ErrWeakKeyAlgorithm
		}
		eBytes, eBits, eEnd, err := readCanonicalMPI(material[nEnd:])
		if err != nil || eBits < 2 || nEnd+eEnd != len(material) {
			return ErrMalformedPacket
		}
		eVal := new(big.Int).SetBytes(eBytes)
		if !eVal.IsInt64() || eVal.Int64() < 3 || eVal.Int64()%2 == 0 {
			return ErrWeakKeyAlgorithm
		}
		if !isSubkey && pkt.algo == algoRSAEncryptOnly {
			return ErrWeakKeyAlgorithm
		}
		pkt.algoName = "RSA"
		pkt.encryptCap = pkt.algo == algoRSAEncryptOrSign || pkt.algo == algoRSAEncryptOnly
		pkt.rsaPub = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(eVal.Int64())}
		return nil
	case algoEdDSALegacy:
		oid, rest, err := readCurveOID(material)
		if err != nil {
			return ErrMalformedPacket
		}
		qBytes, _, end, err := readCanonicalMPI(rest)
		if err != nil || end != len(rest) {
			return ErrMalformedPacket
		}
		if !bytes.Equal(oid, oidEd25519) || len(qBytes) != 33 || qBytes[0] != 0x40 {
			return ErrWeakKeyAlgorithm
		}
		pkt.algoName = "Ed25519"
		pkt.edPub = ed25519.PublicKey(append([]byte(nil), qBytes[1:]...))
		return nil
	case algoEd25519:
		if len(material) != 32 {
			return ErrMalformedPacket
		}
		pkt.algoName = "Ed25519"
		pkt.edPub = ed25519.PublicKey(append([]byte(nil), material...))
		return nil
	case algoEd448:
		return ErrWeakKeyAlgorithm
	case algoECDSA:
		oid, rest, err := readCurveOID(material)
		if err != nil {
			return ErrMalformedPacket
		}
		qBytes, _, end, err := readCanonicalMPI(rest)
		if err != nil || end != len(rest) {
			return ErrMalformedPacket
		}
		var curve elliptic.Curve
		switch {
		case bytes.Equal(oid, oidNISTP256):
			curve = elliptic.P256()
		case bytes.Equal(oid, oidNISTP384):
			curve = elliptic.P384()
		case bytes.Equal(oid, oidNISTP521):
			curve = elliptic.P521()
		default:
			return ErrWeakKeyAlgorithm
		}
		pubKey, err := parseUncompressedECDSA(curve, qBytes)
		if err != nil {
			return ErrMalformedPacket
		}
		pkt.algoName = "ECDSA"
		pkt.ecdsaPub = pubKey
		return nil
	case algoECDH:
		oid, rest, err := readCurveOID(material)
		if err != nil {
			return ErrMalformedPacket
		}
		qBytes, _, mpiEnd, err := readCanonicalMPI(rest)
		if err != nil {
			return ErrMalformedPacket
		}
		kdf := rest[mpiEnd:]
		if len(kdf) != 4 || kdf[0] != 3 || kdf[1] != 1 {
			return ErrMalformedPacket
		}
		if kdf[2] != hashSHA256 && kdf[2] != hashSHA384 && kdf[2] != hashSHA512 {
			return ErrWeakKeyAlgorithm
		}
		if kdf[3] != symAES128 && kdf[3] != symAES192 && kdf[3] != symAES256 {
			return ErrWeakKeyAlgorithm
		}
		if bytes.Equal(oid, oidCurve25519) {
			if len(qBytes) != 33 || qBytes[0] != 0x40 || isAllZero(qBytes[1:]) {
				return ErrMalformedPacket
			}
			pkt.algoName = "Curve25519"
			pkt.encryptCap = true
			return nil
		}
		var ecdhCurve ecdh.Curve
		switch {
		case bytes.Equal(oid, oidNISTP256):
			ecdhCurve = ecdh.P256()
		case bytes.Equal(oid, oidNISTP384):
			ecdhCurve = ecdh.P384()
		case bytes.Equal(oid, oidNISTP521):
			ecdhCurve = ecdh.P521()
		default:
			return ErrWeakKeyAlgorithm
		}
		if _, err := ecdhCurve.NewPublicKey(qBytes); err != nil {
			return ErrMalformedPacket
		}
		pkt.algoName = "ECDH"
		pkt.encryptCap = true
		return nil
	case algoX25519:
		if len(material) != 32 || isAllZero(material) {
			return ErrMalformedPacket
		}
		pkt.algoName = "X25519"
		pkt.encryptCap = true
		return nil
	case algoX448:
		if len(material) != 56 || isAllZero(material) {
			return ErrMalformedPacket
		}
		pkt.algoName = "X448"
		pkt.encryptCap = true
		return nil
	default:
		return ErrWeakKeyAlgorithm
	}
}

func parseUncompressedECDSA(curve elliptic.Curve, raw []byte) (*ecdsa.PublicKey, error) {
	pub, err := ecdsa.ParseUncompressedPublicKey(curve, raw)
	if err != nil {
		return nil, ErrMalformedPacket
	}
	return pub, nil
}

func readCanonicalMPI(b []byte) ([]byte, int, int, error) {
	if len(b) < 2 {
		return nil, 0, 0, ErrMalformedPacket
	}
	bitLen := int(binary.BigEndian.Uint16(b[:2]))
	byteLen := (bitLen + 7) / 8
	if bitLen == 0 || 2+byteLen > len(b) {
		return nil, 0, 0, ErrMalformedPacket
	}
	payload := b[2 : 2+byteLen]
	actualBits := (byteLen-1)*8 + bits.Len8(payload[0])
	if actualBits != bitLen {
		return nil, 0, 0, ErrMalformedPacket
	}
	return payload, bitLen, 2 + byteLen, nil
}

func readMPIBytes(b []byte) ([]byte, int, error) {
	raw, _, end, err := readCanonicalMPI(b)
	return raw, end, err
}

func readCurveOID(b []byte) ([]byte, []byte, error) {
	if len(b) < 2 {
		return nil, nil, ErrMalformedPacket
	}
	oidLen := int(b[0])
	if oidLen == 0 || oidLen == 255 || 1+oidLen > len(b) {
		return nil, nil, ErrMalformedPacket
	}
	return b[1 : 1+oidLen], b[1+oidLen:], nil
}

type parsedSig struct {
	version       byte
	sigType       byte
	pubAlgo       byte
	hashAlgo      byte
	sigCreation   time.Time
	sigExpiration uint32
	keyExpiration uint32
	hasKeyFlags   bool
	keyFlags      byte
	signedHeader  []byte
	hashPrefix    [2]byte
	v6Salt        []byte
	sigMaterial   []byte
}

func parseSignaturePacket(body []byte) (parsedSig, error) {
	if len(body) < 10 {
		return parsedSig{}, ErrMalformedPacket
	}
	version := body[0]
	var sigType, pubAlgo, hashAlgo byte
	var hashedSubpackets []byte
	var signedHeader []byte
	var pos int

	switch version {
	case 4:
		sigType = body[1]
		pubAlgo = body[2]
		hashAlgo = body[3]
		hashedLen := int(binary.BigEndian.Uint16(body[4:6]))
		if 6+hashedLen+2 > len(body) {
			return parsedSig{}, ErrMalformedPacket
		}
		hashedSubpackets = body[6 : 6+hashedLen]
		signedHeader = body[:6+hashedLen]
		pos = 6 + hashedLen
		unhashedLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
		pos += 2 + unhashedLen
	case 6:
		sigType = body[1]
		pubAlgo = body[2]
		hashAlgo = body[3]
		if len(body) < 14 {
			return parsedSig{}, ErrMalformedPacket
		}
		hashedLen := int(binary.BigEndian.Uint32(body[4:8]))
		if 8+hashedLen+4 > len(body) {
			return parsedSig{}, ErrMalformedPacket
		}
		hashedSubpackets = body[8 : 8+hashedLen]
		signedHeader = body[:8+hashedLen]
		pos = 8 + hashedLen
		unhashedLen := int(binary.BigEndian.Uint32(body[pos : pos+4]))
		pos += 4 + unhashedLen
	default:
		return parsedSig{}, ErrWeakKeyAlgorithm
	}

	if hashAlgo != hashSHA256 && hashAlgo != hashSHA384 && hashAlgo != hashSHA512 {
		return parsedSig{sigType: sigType}, ErrWeakKeyAlgorithm
	}
	if pos+2 >= len(body) {
		return parsedSig{}, ErrMalformedPacket
	}
	var prefix [2]byte
	prefix[0] = body[pos]
	prefix[1] = body[pos+1]
	pos += 2

	var v6Salt []byte
	if version == 6 {
		if pos >= len(body) {
			return parsedSig{}, ErrMalformedPacket
		}
		saltLen := int(body[pos])
		pos++
		if saltLen < 16 || pos+saltLen >= len(body) {
			return parsedSig{}, ErrMalformedPacket
		}
		v6Salt = body[pos : pos+saltLen]
		pos += saltLen
	}
	sigMaterial := body[pos:]
	if len(sigMaterial) == 0 {
		return parsedSig{}, ErrMalformedPacket
	}

	out := parsedSig{
		version:      version,
		sigType:      sigType,
		pubAlgo:      pubAlgo,
		hashAlgo:     hashAlgo,
		signedHeader: signedHeader,
		hashPrefix:   prefix,
		v6Salt:       v6Salt,
		sigMaterial:  sigMaterial,
	}
	spPos := 0
	for spPos < len(hashedSubpackets) {
		first := hashedSubpackets[spPos]
		spPos++
		var spLen int
		switch {
		case first < 192:
			spLen = int(first)
		case first < 255:
			if spPos >= len(hashedSubpackets) {
				return parsedSig{}, ErrMalformedPacket
			}
			spLen = ((int(first) - 192) << 8) + int(hashedSubpackets[spPos]) + 192
			spPos++
		default:
			if spPos+4 > len(hashedSubpackets) {
				return parsedSig{}, ErrMalformedPacket
			}
			spLen = int(binary.BigEndian.Uint32(hashedSubpackets[spPos : spPos+4]))
			spPos += 4
		}
		if spLen < 1 || spPos+spLen > len(hashedSubpackets) {
			return parsedSig{}, ErrMalformedPacket
		}
		spType := hashedSubpackets[spPos] & 0x7F
		spData := hashedSubpackets[spPos+1 : spPos+spLen]
		spPos += spLen
		switch spType {
		case subpktSigCreation:
			if len(spData) == 4 {
				out.sigCreation = time.Unix(int64(binary.BigEndian.Uint32(spData)), 0).UTC()
			}
		case subpktSigExpiration:
			if len(spData) == 4 {
				out.sigExpiration = binary.BigEndian.Uint32(spData)
			}
		case subpktKeyExpiration:
			if len(spData) == 4 {
				out.keyExpiration = binary.BigEndian.Uint32(spData)
			}
		case subpktKeyFlags:
			if len(spData) >= 1 {
				out.hasKeyFlags = true
				out.keyFlags = spData[0]
			}
		}
	}
	return out, nil
}

func effectiveSigKeyExpiry(keyCreatedAt time.Time, sig parsedSig) *time.Time {
	var exp *time.Time
	if sig.keyExpiration > 0 {
		t := keyCreatedAt.Add(time.Duration(sig.keyExpiration) * time.Second).UTC()
		exp = &t
	}
	if sig.sigExpiration > 0 {
		t := sig.sigCreation.Add(time.Duration(sig.sigExpiration) * time.Second).UTC()
		if exp == nil || t.Before(*exp) {
			exp = &t
		}
	}
	return exp
}

func isAllZero(data []byte) bool {
	for _, b := range data {
		if b != 0 {
			return false
		}
	}
	return true
}

const zBase32Alphabet = "ybndrfg8ejkmcpqxot1uwisza345h769"

func WKDHash(localPart string) string {
	sum := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(localPart))))
	return encodeZBase32(sum[:])
}

func encodeZBase32(src []byte) string {
	var out strings.Builder
	var bitsBuf uint32
	var bitCount int
	for _, b := range src {
		bitsBuf = (bitsBuf << 8) | uint32(b)
		bitCount += 8
		for bitCount >= 5 {
			bitCount -= 5
			out.WriteByte(zBase32Alphabet[(bitsBuf>>bitCount)&0x1F])
		}
	}
	if bitCount > 0 {
		out.WriteByte(zBase32Alphabet[(bitsBuf<<(5-bitCount))&0x1F])
	}
	return out.String()
}
