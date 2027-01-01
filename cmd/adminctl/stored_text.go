package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/authkit"
)

func openStoredText(input io.Reader, output, warnings io.Writer, keyValue string) error {
	key, err := adminstore.ParseEncryptionKey(strings.TrimSpace(keyValue))
	if err != nil {
		return err
	}
	sealer, err := authkit.NewTextSealer(key)
	if err != nil {
		return err
	}
	decoder, encoder := json.NewDecoder(input), json.NewEncoder(output)
	for {
		var item struct {
			Table string                     `json:"table"`
			Row   map[string]json.RawMessage `json:"row"`
		}
		if err := decoder.Decode(&item); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if err := accounts.OpenStoredRow(sealer, item.Table, item.Row); errors.Is(err, authkit.ErrTextUnreadable) {
			fmt.Fprintln(warnings, err)
		} else if err != nil {
			return err
		}
		if err := encoder.Encode(item.Row); err != nil {
			return err
		}
	}
}
