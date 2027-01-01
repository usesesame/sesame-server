package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

func TestStoredTextOpensForALegalCopy(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	sealer, err := authkit.NewTextSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	sealer.SealAddresses()
	subject, _ := sealer.Seal(accounts.TicketSubjectText, "t1", "Lost my <phone>")
	message, _ := sealer.Seal(accounts.TicketMessageText, "t1", "It fell in the sea")
	body, _ := sealer.Seal(accounts.NoticeBodyText, "n1", "Your password changed.")
	moved, _ := sealer.Seal(accounts.TicketSubjectText, "t2", "Another ticket")
	var input bytes.Buffer
	for _, item := range []any{
		map[string]any{"table": "sesame_support_requests", "row": map[string]any{"id": "t1", "subject": subject, "message": message, "text_encrypted": true, "priority": 12345678901234567}},
		map[string]any{"table": "sesame_account_notices", "row": map[string]any{"id": "n1", "account_id": "ada", "body": body, "text_encrypted": true}},
		map[string]any{"table": "sesame_support_requests", "row": map[string]any{"id": "t3", "subject": moved, "text_encrypted": true}},
		map[string]any{"table": "sesame_support_requests", "row": map[string]any{"id": "t4", "subject": "sealed-v1:typed by a person", "text_encrypted": false}},
		map[string]any{"table": "sesame_accounts", "row": map[string]any{"id": "ada", "email": sealer.StoredAddress("ada@example.invalid")}},
		map[string]any{"table": "sesame_accounts", "row": map[string]any{"id": "eve", "email": authkit.SealedAddressPrefix + "damaged"}},
	} {
		if err := json.NewEncoder(&input).Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	var output, warnings bytes.Buffer
	if err := openStoredText(&input, &output, &warnings, hex.EncodeToString(key)); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("lines = %q", lines)
	}
	type openedRow struct {
		Subject, Message, Body, Email string
		Priority                      json.Number
		Encrypted                     bool `json:"text_encrypted"`
	}
	var ticket, notice, foreign, typed, account, damaged openedRow
	for index, target := range []any{&ticket, &notice, &foreign, &typed, &account, &damaged} {
		if err := json.Unmarshal([]byte(lines[index]), target); err != nil {
			t.Fatal(err)
		}
	}
	if ticket.Subject != "Lost my <phone>" || ticket.Message != "It fell in the sea" || ticket.Encrypted || ticket.Priority != "12345678901234567" {
		t.Fatalf("ticket = %+v", ticket)
	}
	if notice.Body != "Your password changed." || notice.Encrypted {
		t.Fatalf("notice = %+v", notice)
	}
	if foreign.Subject != moved || !foreign.Encrypted || !strings.Contains(warnings.String(), "sesame_support_requests.subject in t3") || strings.Count(warnings.String(), "\n") != 2 {
		t.Fatalf("text moved from another ticket = %+v, warnings %q", foreign, warnings.String())
	}
	if account.Email != "ada@example.invalid" || damaged.Email != authkit.SealedAddressPrefix+"damaged" || !strings.Contains(warnings.String(), "sesame_accounts.email in \"eve\"") {
		t.Fatalf("addresses = %q, %q, warnings %q", account.Email, damaged.Email, warnings.String())
	}
	if typed.Subject != "sealed-v1:typed by a person" {
		t.Fatalf("text a person typed opened as %q", typed.Subject)
	}
	if err := openStoredText(strings.NewReader("{}"), &output, &warnings, "short"); err == nil {
		t.Fatal("a broken key was accepted")
	}
}
