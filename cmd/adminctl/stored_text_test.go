package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

func TestStoredTextOpensForALegalCopy(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	sealer, err := authkit.NewTextSealer(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	seal := func(place, text string) string {
		sealed, err := sealer.Seal(true, place, text)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	line := func(table string, row map[string]any) string {
		text, err := json.Marshal(map[string]any{"table": table, "row": row})
		if err != nil {
			t.Fatal(err)
		}
		return string(text) + "\n"
	}
	open := func(input string, leaveOut bool) (string, string, error) {
		var output, warnings bytes.Buffer
		err := openStoredText(strings.NewReader(input), &output, &warnings, hex.EncodeToString(key), leaveOut)
		return output.String(), warnings.String(), err
	}
	readable := line("sesame_support_requests", map[string]any{"id": "t1", "subject": seal(accounts.TicketSubjectPlace("t1"), "Lost my <phone>"), "message": seal(accounts.TicketMessagePlace("t1"), "It fell in the sea"), "text_encrypted": true, "priority": 12345678901234567}) +
		line("sesame_support_messages", map[string]any{"id": "m1", "ticket_id": "t1", "body": seal(accounts.SupportMessagePlace("t1", "m1"), "Any news?"), "text_encrypted": true}) +
		line("sesame_support_notes", map[string]any{"id": "n1", "ticket_id": "t1", "body": "Written before", "text_encrypted": false})
	const opened = `{"id":"t1","message":"It fell in the sea","priority":12345678901234567,"subject":"Lost my \u003cphone\u003e","text_encrypted":false}
{"body":"Any news?","id":"m1","text_encrypted":false,"ticket_id":"t1"}
{"body":"Written before","id":"n1","text_encrypted":false,"ticket_id":"t1"}
`
	if output, warnings, err := open(readable, false); err != nil || output != opened || warnings != "" {
		t.Fatalf("opened %s, warnings %q, %v", output, warnings, err)
	}
	damaged := line("sesame_support_requests", map[string]any{"id": "t2", "subject": seal(accounts.TicketSubjectPlace("t1"), "Another ticket"), "message": seal(accounts.TicketMessagePlace("t2"), "Still here"), "text_encrypted": true})
	if output, _, err := open(damaged, false); !errors.Is(err, authkit.ErrTextUnreadable) || !strings.Contains(err.Error(), "sesame_support_requests.subject in t2") || output != "" {
		t.Fatalf("a damaged row gave %q, %v", output, err)
	}
	output, warnings, err := open(damaged+readable, true)
	if err != nil || output != `{"id":"t2","message":"Still here","text_encrypted":false}`+"\n"+opened || !strings.Contains(warnings, "left out sesame_support_requests.subject in t2") {
		t.Fatalf("opened %s, warnings %q, %v", output, warnings, err)
	}
	sealer.SealAddresses()
	address := line("sesame_accounts", map[string]any{"id": "ada", "email": sealer.StoredAddress("ada@example.invalid")}) + line("sesame_accounts", map[string]any{"id": "bea", "email": nil})
	if output, _, err := open(address, false); err != nil || output != `{"email":"ada@example.invalid","id":"ada"}`+"\n"+`{"email":null,"id":"bea"}`+"\n" {
		t.Fatalf("addresses opened as %s, %v", output, err)
	}
	broken := line("sesame_accounts", map[string]any{"id": "eve", "email": authkit.SealedAddressPrefix + "damaged"})
	if output, _, err := open(broken, false); !errors.Is(err, authkit.ErrTextUnreadable) || output != "" {
		t.Fatalf("a damaged address gave %q, %v", output, err)
	}
	if output, warnings, err := open(broken, true); err != nil || output != `{"id":"eve"}`+"\n" || !strings.Contains(warnings, "left out sesame_accounts.email") {
		t.Fatalf("a damaged address left out gave %s, warnings %q, %v", output, warnings, err)
	}
	if output, _, err := open(line("sesame_unknown", map[string]any{"id": "u1", "body": "scrambled", "text_encrypted": true}), true); err == nil {
		t.Fatalf("an unknown table gave %q", output)
	}
	if err := openStoredText(strings.NewReader("{}"), &bytes.Buffer{}, &bytes.Buffer{}, "short", false); err == nil {
		t.Fatal("a broken key was accepted")
	}
}
