package maildir_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/testdb"
)

func TestExternalRecipientWindows(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	for i, tc := range []struct {
		plus, established bool
		hour, day         int
	}{
		{false, false, 15, 50}, {false, true, 30, 150}, {true, false, 30, 150}, {true, true, 60, 500},
	} {
		t.Run(fmt.Sprintf("plus=%t/established=%t", tc.plus, tc.established), func(t *testing.T) {
			clock := &fakeClock{now: time.Date(2026, 12, 22, 12, 34, 0, 0, time.UTC)}
			svc := newTestService(t, store, clock, newFakeDNS())
			id := seedAccount(t, store, "window", true, tc.plus)
			start := clock.Now()
			created := start
			if tc.established {
				created = created.Add(-7 * 24 * time.Hour)
			}
			if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_accounts SET created_at=$2 WHERE id=$1", id, created); err != nil {
				t.Fatal(err)
			}
			mb, _, err := openMailbox(t, svc, store, id, fmt.Sprintf("window-sender%d", i))
			if err != nil {
				t.Fatal(err)
			}
			send := func(n int, reason string) {
				t.Helper()
				r, e := burstHook(svc, mb, n)
				if e != nil {
					t.Fatal(e)
				}
				if reason == "" {
					if r.Action != "accept" {
						t.Fatalf("expected %d allowed, got %+v", n, r.Response)
					}
				} else if r.Action != "reject" || r.Response == nil || !strings.Contains(r.Response.Message, reason) || !strings.Contains(r.Response.Message, "Support") {
					t.Fatalf("expected %s, got %+v", reason, r.Response)
				}
			}
			hour := fmt.Sprintf("%d external recipients in 60 minutes", tc.hour)
			day := fmt.Sprintf("%d external recipients in 24 hours", tc.day)
			send(tc.hour-1, "")
			send(2, hour)
			send(1, "")
			clock.Advance(time.Hour - time.Second)
			send(1, hour)
			clock.Advance(time.Second)
			for left := tc.day - tc.hour; left > 0; left -= tc.hour {
				send(min(left, tc.hour), "")
				clock.Advance(time.Hour)
			}
			send(1, day)
			clock.Advance(start.Add(24*time.Hour).Sub(clock.Now()) - time.Second)
			send(1, day)
			clock.Advance(time.Second)
			send(1, "")
		})
	}
}

func TestExternalLastSlotAndPlanChange(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	clock := &fakeClock{now: time.Date(2026, 12, 22, 12, 34, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	id := seedAccount(t, store, "race", true, true)
	mb, _, err := openMailbox(t, svc, store, id, "race-sender")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := burstHook(svc, mb, 14); err != nil || r.Action != "accept" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_licences SET status='expired' WHERE account_id=$1", id); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan string, 6)
	for range 6 {
		go func() {
			<-start
			r, e := burstHook(svc, mb, 1)
			if e != nil {
				results <- e.Error()
				return
			}
			results <- r.Action
		}()
	}
	close(start)
	accepted := 0
	for range 6 {
		switch result := <-results; result {
		case "accept":
			accepted++
		case "reject":
		default:
			t.Error(result)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d concurrent submissions for one slot", accepted)
	}
	clock.Advance(8 * 24 * time.Hour)
	if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_accounts SET created_at=$2 WHERE id=$1", id, clock.Now().Add(-30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_mail_mailboxes SET outbound_enabled=false WHERE id=$1", mb.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "reject" {
		t.Fatalf("paused: %+v %v", r, err)
	}
	if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_mail_mailboxes SET outbound_enabled=true, outbound_resumed_at=$2 WHERE id=$1", mb.ID, clock.Now()); err != nil {
		t.Fatal(err)
	}
	if r, err := burstHook(svc, mb, 15); err != nil || r.Action != "accept" {
		t.Fatalf("resumed: %+v %v", r, err)
	}
	if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "reject" {
		t.Fatalf("recent abuse: %+v %v", r, err)
	}
}

func TestExternalReplyUsesSharedAliasLimit(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	clock := &fakeClock{now: time.Date(2026, 12, 22, 12, 34, 0, 0, time.UTC)}
	limits := maildir.DefaultSendingLimits()
	limits.NewFree = maildir.RecipientLimits{Hour: 2, Day: 3}
	cfg := maildir.Config{PrimaryDomain: "mail.example.test", Names: testNames(t, store), SubjectPepper: []byte("fictional-test-pepper-for-limits"), Now: clock.Now, SendingLimits: limits}
	svc, err := maildir.New(store.DB(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	id := seedAccount(t, store, "reply", true, false)
	mb, _, err := openMailbox(t, svc, store, id, "reply-test")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := svc.ClaimAlias(ctx, id, "reply-alias", "mail.example.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterPublicKey(ctx, id, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "accept" {
		t.Fatalf("first: %+v %v", r.Response, err)
	}
	reply := maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: alias.Address}, To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}, {Address: "hidden@partner.test"}}},
		Message:  &maildir.MTAHookMessage{Size: 100, Headers: append(fromHeader(alias.Address), [2]string{"In-Reply-To", "<fiction@partner.test>"})},
	}
	if r, err := svc.EvaluateMTAHook(ctx, reply); err != nil || r.Action != "accept" {
		t.Fatalf("reply: %+v %v", r.Response, err)
	}
	if r, err := svc.EvaluateMTAHook(ctx, reply); err != nil || r.Action != "reject" || r.Response == nil || !strings.Contains(r.Response.Message, "2 external recipients") {
		t.Fatalf("extra reply: %+v %v", r.Response, err)
	}
	clock.Advance(time.Hour)
	if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "accept" {
		t.Fatalf("third: %+v %v", r.Response, err)
	}
	if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "reject" || r.Response == nil || !strings.Contains(r.Response.Message, "3 external recipients in 24 hours") {
		t.Fatalf("extra: %+v %v", r.Response, err)
	}
}

func TestExternalEstablishedBoundary(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	for _, event := range []string{"creation", "resume"} {
		t.Run(event, func(t *testing.T) {
			start := time.Date(2026, 12, 22, 12, 34, 0, 0, time.UTC)
			clock := &fakeClock{now: start}
			svc := newTestService(t, store, clock, newFakeDNS())
			id := seedAccount(t, store, event, true, false)
			created := start
			if event == "resume" {
				created = start.Add(-30 * 24 * time.Hour)
			}
			if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_accounts SET created_at=$2 WHERE id=$1", id, created); err != nil {
				t.Fatal(err)
			}
			mb, _, err := openMailbox(t, svc, store, id, "boundary-"+event)
			if err != nil {
				t.Fatal(err)
			}
			if event == "resume" {
				if _, err := store.DB().ExecContext(ctx, "UPDATE sesame_mail_mailboxes SET outbound_resumed_at=$2 WHERE id=$1", mb.ID, start); err != nil {
					t.Fatal(err)
				}
			}
			clock.Advance(7*24*time.Hour - time.Second)
			if r, err := burstHook(svc, mb, 15); err != nil || r.Action != "accept" {
				t.Fatalf("new allowance: %+v %v", r.Response, err)
			}
			if r, err := burstHook(svc, mb, 1); err != nil || r.Action != "reject" || r.Response == nil || !strings.Contains(r.Response.Message, "15 external recipients") {
				t.Fatalf("early promotion: %+v %v", r.Response, err)
			}
			clock.Advance(time.Second)
			if r, err := burstHook(svc, mb, 15); err != nil || r.Action != "accept" {
				t.Fatalf("established allowance: %+v %v", r.Response, err)
			}
		})
	}
}
