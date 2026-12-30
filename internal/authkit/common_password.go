package authkit

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"strings"
	"sync"
)

const ignoredEdges = " !?.,*#@$%&+=-_"

//go:embed common-passwords.txt.gz
var commonPasswordList []byte

var commonPasswords = sync.OnceValue(func() map[string]struct{} {
	reader, err := gzip.NewReader(bytes.NewReader(commonPasswordList))
	if err != nil {
		panic("authkit: the common password list cannot be opened: " + err.Error())
	}
	text, err := io.ReadAll(reader)
	if err != nil {
		panic("authkit: the common password list cannot be read: " + err.Error())
	}
	words := make(map[string]struct{}, 20_000)
	for word := range strings.Lines(string(text)) {
		words[strings.Trim(strings.TrimSpace(word), ignoredEdges)] = struct{}{}
	}
	return words
})

func CommonPassword(password string) bool {
	lowered := strings.ToLower(password)
	if commonPiece(lowered) {
		return true
	}
	for split := 1; split < len(lowered); split++ {
		if commonPiece(lowered[:split]) && commonPiece(lowered[split:]) {
			return true
		}
	}
	return false
}

func commonPiece(piece string) bool {
	word := strings.Trim(piece, ignoredEdges)
	if len(word) <= 4 && strings.Trim(word, "0123456789") == "" {
		return true
	}
	_, listed := commonPasswords()[word]
	return listed
}
