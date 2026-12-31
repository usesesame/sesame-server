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
	subject, _ := sealer.Seal(accounts.TicketSubjectText, "t1", "Lost my <phone>")
	body, _ := sealer.Seal(accounts.NoticeBodyText, "ada", "Your password changed.")
	moved, _ := sealer.Seal(accounts.TicketSubjectText, "t2", "Another ticket")
	sealer.SealAddresses()
	var input bytes.Buffer
	for _, item := range []any{
		map[string]any{"table": "sesame_support_requests", "row": map[string]any{"id": "t1", "subject": subject, "message": "Written before", "priority": 2}},
		map[string]any{"table": "sesame_account_notices", "row": map[string]any{"id": 12345678901234567, "account_id": "ada", "body": body}},
		map[string]any{"table": "sesame_support_requests", "row": map[string]any{"id": "t3", "subject": moved}},
		map[string]any{"table": "sesame_accounts", "row": map[string]any{"id": "ada", "email": sealer.StoredAddress("ada@example.invalid")}},
	} {
		if err := json.NewEncoder(&input).Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := openStoredText(&input, &output, hex.EncodeToString(key)); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines = %q", lines)
	}
	var ticket struct{ Subject, Message string }
	var notice struct {
		ID   json.Number
		Body string
	}
	var foreign struct{ Subject string }
	var account struct{ Email string }
	for index, target := range []any{&ticket, &notice, &foreign, &account} {
		if err := json.Unmarshal([]byte(lines[index]), target); err != nil {
			t.Fatal(err)
		}
	}
	if ticket.Subject != "Lost my <phone>" || ticket.Message != "Written before" {
		t.Fatalf("ticket = %+v", ticket)
	}
	if notice.Body != "Your password changed." || notice.ID != "12345678901234567" {
		t.Fatalf("notice = %+v", notice)
	}
	if account.Email != "ada@example.invalid" {
		t.Fatalf("account = %+v", account)
	}
	if foreign.Subject != moved {
		t.Fatalf("text moved from another ticket opened as %q", foreign.Subject)
	}
	if err := openStoredText(strings.NewReader("{}"), &output, "short"); err == nil {
		t.Fatal("a broken key was accepted")
	}
}
