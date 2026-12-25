package pgpcheck

import (
	"errors"
	"strings"
)

const (
	MaxSealedKeyBytes = 128 * 1024

	tagEncryptedData          = 18
	passwordSessionKeyVersion = 4
	passwordSessionKeyBytes   = 22
	encryptedDataVersion      = 1
	minEncryptedDataBytes     = 41
	cipherAES128              = 7
	cipherAES256              = 9
	s2kArgon2                 = 4
	minArgon2Passes           = 3
	minArgon2MemoryExponent   = 16
	maxArgon2MemoryExponent   = 20
)

var ErrInvalidKeyBackup = errors.New("sealed mail key backup is invalid")

func ValidatePassphraseSealedKey(armored string) error {
	if len(armored) > MaxSealedKeyBytes || ValidateEncryptedMessage(armored) != nil {
		return ErrInvalidKeyBackup
	}
	normalized := strings.TrimSpace(strings.ReplaceAll(armored, "\r\n", "\n"))
	raw, _, err := decodeArmor(normalized, armorBeginMessage, armorEndMessage)
	if err != nil {
		return ErrInvalidKeyBackup
	}
	packets, err := parsePackets(raw)
	if err != nil || len(packets) != 2 || !lockedWithArgon2(packets[0]) || !holdsEncryptedData(packets[1]) {
		return ErrInvalidKeyBackup
	}
	return nil
}

func lockedWithArgon2(packet parsedPacket) bool {
	body := packet.body
	if packet.tag != tagPasswordSessionKey || len(body) < passwordSessionKeyBytes || body[0] != passwordSessionKeyVersion {
		return false
	}
	cipher, derivation := body[1], body[2]
	passes, lanes, memory := body[19], body[20], body[21]
	return cipher >= cipherAES128 && cipher <= cipherAES256 &&
		derivation == s2kArgon2 && passes >= minArgon2Passes && lanes > 0 &&
		memory >= minArgon2MemoryExponent && memory <= maxArgon2MemoryExponent
}

func holdsEncryptedData(packet parsedPacket) bool {
	return packet.tag == tagEncryptedData && len(packet.body) >= minEncryptedDataBytes && packet.body[0] == encryptedDataVersion
}
