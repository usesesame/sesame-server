package admin

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func searchAuditRows(t *testing.T, db *sql.DB, action string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT row_to_json(audit)::text FROM sesame_admin_audit_log audit WHERE action = $1 ORDER BY chain_seq`, action)
	if err != nil {
		t.Fatalf("read %s rows: %v", action, err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

func seedSearchAdmins(t *testing.T, db *sql.DB) (Account, Account) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES
		('search-one', 'search-one@example.invalid', 'test', 'support', TRUE),
		('search-two', 'search-two@example.invalid', 'test', 'support', TRUE)`); err != nil {
		t.Fatalf("create admins: %v", err)
	}
	return Account{ID: "search-one", Email: "search-one@example.invalid", Role: RoleSupport},
		Account{ID: "search-two", Email: "search-two@example.invalid", Role: RoleSupport}
}

func TestSearchAuditWritesOneRowPerAdministratorSearchAndRequestShapePerWindow(t *testing.T) {
	store, db := ticketTestStore(t)
	ctx := context.Background()
	one, two := seedSearchAdmins(t, db)

	for range 3 {
		if _, _, err := store.SearchUsers(ctx, one, "jordan@example.invalid", "term-key-a", 1, 25, "test-ip"); err != nil {
			t.Fatalf("search users: %v", err)
		}
	}
	if got := len(searchAuditRows(t, db, "user.search")); got != 1 {
		t.Fatalf("repeating one search wrote %d user.search rows, want 1", got)
	}
	if _, _, err := store.SearchUsers(ctx, one, "casey@example.invalid", "term-key-b", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SearchUsers(ctx, one, "casey@example.invalid", "term-key-b", 2, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SearchUsers(ctx, two, "jordan@example.invalid", "term-key-a", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	rows := searchAuditRows(t, db, "user.search")
	if len(rows) != 4 {
		t.Fatalf("another term, another page and another administrator gave %d user.search rows, want 4", len(rows))
	}
	if !strings.Contains(rows[0], `"termKey": "term-key-a"`) || !strings.Contains(rows[1], `"termKey": "term-key-b"`) {
		t.Fatalf("search rows do not carry the term key: %v", rows)
	}

	for range 3 {
		if _, _, err := store.SearchTickets(ctx, one, TicketListFilter{Query: "sync", Status: "open"}, "term-key-c", 1, 25, "test-ip"); err != nil {
			t.Fatalf("search tickets: %v", err)
		}
	}
	if _, _, err := store.SearchTickets(ctx, one, TicketListFilter{Query: "sync", Status: "closed"}, "term-key-c", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SearchTickets(ctx, one, TicketListFilter{Query: "import", Status: "open"}, "term-key-d", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAuditRows(t, db, "ticket.search")); got != 3 {
		t.Fatalf("ticket searches wrote %d ticket.search rows, want one per term and filter set", got)
	}

	for range 3 {
		if _, _, err := store.SearchUsers(ctx, one, "", "", 1, 25, "test-ip"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.SearchTickets(ctx, one, TicketListFilter{Status: "open"}, "", 1, 25, "test-ip"); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(searchAuditRows(t, db, "user.list")); got != 3 {
		t.Fatalf("three user list requests wrote %d user.list rows, want 3", got)
	}
	if got := len(searchAuditRows(t, db, "ticket.list")); got != 3 {
		t.Fatalf("three ticket list requests wrote %d ticket.list rows, want 3", got)
	}

	for _, action := range []string{"user.search", "ticket.search", "user.list", "ticket.list"} {
		for _, row := range searchAuditRows(t, db, action) {
			for _, term := range []string{"jordan", "casey", "sync", "import"} {
				if strings.Contains(row, term) {
					t.Fatalf("%s row holds the search term %q: %s", action, term, row)
				}
			}
		}
	}
	report, err := VerifyAuditChain(ctx, db)
	if err != nil || !report.Verified {
		t.Fatalf("audit chain = %+v, %v", report, err)
	}
}

func TestSearchAuditWritesAgainOnceTheWindowHasPassed(t *testing.T) {
	store, db := ticketTestStore(t)
	ctx := context.Background()
	one, _ := seedSearchAdmins(t, db)
	previous := searchAuditWindow
	searchAuditWindow = 300 * time.Millisecond
	t.Cleanup(func() { searchAuditWindow = previous })

	if _, _, err := store.SearchUsers(ctx, one, "first", "term-key-a", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SearchUsers(ctx, one, "first", "term-key-a", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if _, _, err := store.SearchUsers(ctx, one, "first", "term-key-a", 1, 25, "test-ip"); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAuditRows(t, db, "user.search")); got != 2 {
		t.Fatalf("user.search rows = %d, want one per window", got)
	}
}
