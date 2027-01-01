package maildir_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/pgpcheck"
	"usesesame.app/backend/internal/testdb"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type fakeDNS struct {
	mu      sync.RWMutex
	records map[string][]string
}

func newFakeDNS() *fakeDNS {
	return &fakeDNS{records: make(map[string][]string)}
}

func (d *fakeDNS) Set(host string, values ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.records[strings.ToLower(host)] = append([]string(nil), values...)
}

func (d *fakeDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	values, ok := d.records[strings.ToLower(name)]
	if !ok {
		return nil, errors.New("nxdomain")
	}
	return append([]string(nil), values...), nil
}

func seedAccount(t *testing.T, store *accounts.PostgresStore, label string, verified, paidMail bool) string {
	t.Helper()
	ctx := context.Background()
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	email := fmt.Sprintf("%s-%s@example.test", label, base64.RawURLEncoding.EncodeToString(raw))
	hash, err := accounts.HashPassword("fictional-maildir-pw-123456")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	_, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	user, err := store.Register(ctx, email, hash, tokenHash, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, user.ID)
	})
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET mail_invited = TRUE, email_verified_at = CASE WHEN $2 THEN NOW() END WHERE id = $1`, user.ID, verified); err != nil {
		t.Fatalf("invite account: %v", err)
	}
	if paidMail {
		licID := "lic-" + base64.RawURLEncoding.EncodeToString(raw)
		if _, err := store.DB().ExecContext(ctx, `
			INSERT INTO sesame_licences (id, account_id, product, status, source, issued_at)
			VALUES ($1, $2, 'mail', 'active', 'manual', NOW())
		`, licID, user.ID); err != nil {
			t.Fatalf("grant mail licence: %v", err)
		}
	}
	return user.ID
}

func securityGeneration(t *testing.T, store *accounts.PostgresStore, accountID string) int64 {
	t.Helper()
	var generation int64
	if err := store.DB().QueryRowContext(context.Background(), `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&generation); err != nil {
		t.Fatalf("read security generation: %v", err)
	}
	return generation
}

func newTestPGPKey(t *testing.T, created time.Time, expireAfter time.Duration) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	createdSec := uint32(created.Unix())
	oidEd25519 := []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0xda, 0x47, 0x0f, 0x01}
	oidCv25519 := []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0x97, 0x55, 0x01, 0x05, 0x01}

	wrapPkt := func(tag byte, body []byte) []byte {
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
	encodeMPI := func(raw []byte) []byte {
		for len(raw) > 0 && raw[0] == 0 {
			raw = raw[1:]
		}
		if len(raw) == 0 {
			return []byte{0, 0}
		}
		bitLen := (len(raw)-1)*8 + bits.Len8(raw[0])
		out := make([]byte, 2+len(raw))
		binary.BigEndian.PutUint16(out[:2], uint16(bitLen))
		copy(out[2:], raw)
		return out
	}
	subpkt := func(typ byte, payload []byte) []byte {
		out := make([]byte, 2+len(payload))
		out[0] = byte(1 + len(payload))
		out[1] = typ
		copy(out[2:], payload)
		return out
	}
	u32Sub := func(typ byte, v uint32) []byte {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		return subpkt(typ, b[:])
	}
	sign := func(sigType byte, hashedSubs []byte, prefixes ...[]byte) []byte {
		var hdr bytes.Buffer
		hdr.WriteByte(4)
		hdr.WriteByte(sigType)
		hdr.WriteByte(22)
		hdr.WriteByte(8)
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(hashedSubs)))
		hdr.Write(l[:])
		hdr.Write(hashedSubs)
		var tr [6]byte
		tr[0] = 4
		tr[1] = 0xFF
		binary.BigEndian.PutUint32(tr[2:6], uint32(hdr.Len()))
		h := sha256.New()
		for _, p := range prefixes {
			h.Write(p)
		}
		h.Write(hdr.Bytes())
		h.Write(tr[:])
		digest := h.Sum(nil)
		sig := ed25519.Sign(priv, digest)
		var pkt bytes.Buffer
		pkt.Write(hdr.Bytes())
		pkt.Write([]byte{0, 0})
		pkt.Write(digest[:2])
		pkt.Write(encodeMPI(sig[:32]))
		pkt.Write(encodeMPI(sig[32:]))
		return pkt.Bytes()
	}
	v4Prefix := func(body []byte) []byte {
		out := make([]byte, 3+len(body))
		out[0] = 0x99
		binary.BigEndian.PutUint16(out[1:3], uint16(len(body)))
		copy(out[3:], body)
		return out
	}
	uidPrefix := func(uid []byte) []byte {
		out := make([]byte, 5+len(uid))
		out[0] = 0xB4
		binary.BigEndian.PutUint32(out[1:5], uint32(len(uid)))
		copy(out[5:], uid)
		return out
	}
	crc24 := func(data []byte) uint32 {
		crc := uint32(0xB704CE)
		for _, b := range data {
			crc ^= uint32(b) << 16
			for i := 0; i < 8; i++ {
				crc <<= 1
				if crc&0x1000000 != 0 {
					crc ^= 0x1864CFB
				}
			}
		}
		return crc & 0xFFFFFF
	}

	var primaryBody bytes.Buffer
	primaryBody.WriteByte(4)
	var ts [4]byte
	binary.BigEndian.PutUint32(ts[:], createdSec)
	primaryBody.Write(ts[:])
	primaryBody.WriteByte(22)
	primaryBody.WriteByte(byte(len(oidEd25519)))
	primaryBody.Write(oidEd25519)
	primaryBody.Write(encodeMPI(append([]byte{0x40}, pub...)))

	uid := []byte("Mail User <user@example.test>")
	var selfSubs bytes.Buffer
	selfSubs.Write(u32Sub(2, createdSec))
	selfSubs.Write(subpkt(27, []byte{0x03}))
	if expireAfter > 0 {
		selfSubs.Write(u32Sub(9, uint32(expireAfter.Seconds())))
	}
	selfSig := sign(0x13, selfSubs.Bytes(), v4Prefix(primaryBody.Bytes()), uidPrefix(uid))

	var subBody bytes.Buffer
	subBody.WriteByte(4)
	subBody.Write(ts[:])
	subBody.WriteByte(18)
	subBody.WriteByte(byte(len(oidCv25519)))
	subBody.Write(oidCv25519)
	pt := make([]byte, 33)
	pt[0] = 0x40
	for i := 1; i < len(pt); i++ {
		pt[i] = byte(i + 5)
	}
	subBody.Write(encodeMPI(pt))
	subBody.Write([]byte{3, 1, 8, 9})

	var bindSubs bytes.Buffer
	bindSubs.Write(u32Sub(2, createdSec))
	bindSubs.Write(subpkt(27, []byte{0x0C}))
	if expireAfter > 0 {
		bindSubs.Write(u32Sub(9, uint32(expireAfter.Seconds())))
	}
	bindSig := sign(0x18, bindSubs.Bytes(), v4Prefix(primaryBody.Bytes()), v4Prefix(subBody.Bytes()))

	var raw bytes.Buffer
	raw.Write(wrapPkt(6, primaryBody.Bytes()))
	raw.Write(wrapPkt(13, uid))
	raw.Write(wrapPkt(2, selfSig))
	raw.Write(wrapPkt(14, subBody.Bytes()))
	raw.Write(wrapPkt(2, bindSig))

	b64 := base64.StdEncoding.EncodeToString(raw.Bytes())
	crc := crc24(raw.Bytes())
	crcB64 := base64.StdEncoding.EncodeToString([]byte{byte(crc >> 16), byte(crc >> 8), byte(crc)})
	return "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\n" + b64 + "\n=" + crcB64 + "\n-----END PGP PUBLIC KEY BLOCK-----\n"
}

const testNameKey = "fictional-name-pepper-shared-by-database-tests"

func testNames(t *testing.T, store *accounts.PostgresStore) *names.Claims {
	t.Helper()
	claims, err := names.Open(context.Background(), store.DB(), testNameKey)
	if err != nil || !claims.Ready() {
		t.Fatalf("open name claims: ready=%v err=%v", claims.Ready(), err)
	}
	forgetNameBackfill(t, store)
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
		_, _ = store.DB().ExecContext(context.Background(), `UPDATE sesame_name_key_check SET backfilled_at = NULL WHERE id`)
	})
	return claims
}

func forgetNameBackfill(t *testing.T, store *accounts.PostgresStore) {
	t.Helper()
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_name_key_check SET backfilled_at = NULL WHERE id`); err != nil {
		t.Fatalf("forget the name backfill: %v", err)
	}
}

func newTestService(t *testing.T, store *accounts.PostgresStore, clock *fakeClock, dns *fakeDNS) *maildir.Service {
	t.Helper()
	pepper := []byte("fictional-maildir-subject-pepper-32bytes!")
	svc, err := maildir.New(store.DB(), maildir.Config{
		PrimaryDomain:           "mail.example.test",
		AllowedDomains:          []string{"alias.example.test"},
		OIDCClientID:            "sesame-mail",
		SubjectPepper:           pepper,
		Names:                   testNames(t, store),
		FreeQuotaBytes:          1024 * 1024,
		PaidQuotaBytes:          10 * 1024 * 1024,
		InboundMissingKeyAction: maildir.InboundActionTempFail,
		DNSResolver:             dns,
		Now:                     clock.Now,
	})
	if err != nil {
		t.Fatalf("new maildir service: %v", err)
	}
	return svc
}

func TestSuspensionBlocksEveryPathWithNoSelfReactivation(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	accountID := seedAccount(t, store, "susp", true, true)
	mb, created, err := openMailbox(t, svc, store, accountID, "alice")
	if err != nil || !created {
		t.Fatalf("activate mailbox: %v created=%v", err, created)
	}
	keyArmor := newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)
	if _, err := svc.RegisterPublicKey(ctx, accountID, keyArmor); err != nil {
		t.Fatalf("register pgp key: %v", err)
	}
	ap, err := svc.CreateAppPassword(ctx, accountID, securityGeneration(t, store, accountID), "Thunderbird")
	if err != nil {
		t.Fatalf("create app password: %v", err)
	}

	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, accountID); err != nil {
		t.Fatalf("suspend account: %v", err)
	}

	if _, _, err := svc.ActivateMailbox(ctx, accountID, "alice"); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended ActivateMailbox got %v, want ErrAccountSuspended", err)
	}
	freshSuspID := seedAccount(t, store, "freshsusp", true, false)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, freshSuspID); err != nil {
		t.Fatalf("suspend fresh account: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, freshSuspID, "fresh-susp"); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("fresh suspended ActivateMailbox got %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.GetMailbox(ctx, accountID); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended GetMailbox got %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.LookupDirectoryBySubject(ctx, mb.OIDCSub); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended LookupDirectoryBySubject got %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.LookupDirectoryByRecipient(ctx, mb.PrimaryAddress); !errors.Is(err, maildir.ErrAccountSuspended) {
		t.Fatalf("suspended LookupDirectoryByRecipient got %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, mb.PrimaryAddress, ap.Secret); !errors.Is(err, maildir.ErrAppPasswordInvalid) {
		t.Fatalf("suspended VerifyAppPassword got %v, want ErrAppPasswordInvalid", err)
	}
	if _, err := svc.LookupWKDKey(ctx, "mail.example.test", pgpcheck.WKDHash("alice")); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("suspended LookupWKDKey got %v, want ErrNotFound", err)
	}
	hookOut, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: []maildir.MTAHookAddress{{Address: "outside@partner.test"}}},
	})
	if err != nil || hookOut.Action != "reject" {
		t.Fatalf("suspended outbound hook = %+v err=%v, want reject", hookOut, err)
	}
	hookIn, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT"},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: "outside@partner.test"}, To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}}},
	})
	if err != nil || hookIn.Action != "reject" {
		t.Fatalf("suspended inbound hook = %+v err=%v, want reject", hookIn, err)
	}
}

func TestMailToASuspendedAccountIsRetriedForTwoDaysWhateverTheReason(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	for _, reason := range []string{"reason_withheld", "abuse"} {
		clock := &fakeClock{now: time.Now().UTC()}
		svc := newTestService(t, store, clock, newFakeDNS())
		open := func(label string) maildir.Mailbox {
			t.Helper()
			accountID := seedAccount(t, store, label, true, false)
			mb, _, err := openMailbox(t, svc, store, accountID, label+"-"+strings.ReplaceAll(reason, "_", "-"))
			if err != nil {
				t.Fatalf("activate %s: %v", label, err)
			}
			if _, err := svc.RegisterPublicKey(ctx, accountID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
				t.Fatalf("register key for %s: %v", label, err)
			}
			mb.AccountID = accountID
			return mb
		}
		held, sender := open("held"), open("sender")
		answers := func() (maildir.MTAHookResponse, maildir.MTAHookResponse, error) {
			t.Helper()
			to := []maildir.MTAHookAddress{{Address: held.PrimaryAddress}}
			outside, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
				Context:  maildir.MTAHookContext{Stage: "RCPT"},
				Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: "outside@partner.test"}, To: to},
			})
			if err != nil {
				t.Fatal(err)
			}
			local, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
				Context:  maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: sender.OIDCSub}},
				Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: sender.PrimaryAddress}, To: to},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, lookup := svc.LookupDirectoryByRecipient(ctx, held.PrimaryAddress)
			return outside, local, lookup
		}
		expect := func(when string, status int, recent bool) {
			t.Helper()
			outside, local, lookup := answers()
			for from, answer := range map[string]maildir.MTAHookResponse{"outside": outside, "local": local} {
				if answer.Action != "reject" || answer.Response == nil || answer.Response.Status != status {
					t.Fatalf("%s, %s, from %s = %+v, want %d", reason, when, from, answer.Response, status)
				}
			}
			if !errors.Is(lookup, maildir.ErrAccountSuspended) || errors.Is(lookup, maildir.ErrRecentlySuspended) != recent {
				t.Fatalf("%s, %s, lookup = %v, want recent %v", reason, when, lookup, recent)
			}
		}
		if outside, local, lookup := answers(); outside.Action != "accept" || local.Action != "accept" || lookup != nil {
			t.Fatalf("before the suspension = %+v %+v %v", outside, local, lookup)
		}
		if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = $2, suspended_reason = $3, suspended_until = $4 WHERE id = $1`, held.AccountID, clock.Now(), reason, clock.Now().Add(72*time.Hour)); err != nil {
			t.Fatal(err)
		}
		expect("at once", 451, true)
		clock.Advance(48*time.Hour - time.Second)
		expect("just before two days", 451, true)
		clock.Advance(time.Second)
		expect("after two days", 550, false)
		if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NULL, suspended_reason = NULL, suspended_until = NULL WHERE id = $1`, held.AccountID); err != nil {
			t.Fatal(err)
		}
		if outside, local, lookup := answers(); outside.Action != "accept" || local.Action != "accept" || lookup != nil {
			t.Fatalf("after the suspension = %+v %+v %v", outside, local, lookup)
		}
	}
}

func TestInboundAndLocalToLocalPGPKeyAndExpiryGate(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	aliceID := seedAccount(t, store, "alice", true, false)
	bobID := seedAccount(t, store, "bob", true, false)
	alice, _, err := openMailbox(t, svc, store, aliceID, "alice-gate")
	if err != nil {
		t.Fatalf("activate alice: %v", err)
	}
	bob, _, err := openMailbox(t, svc, store, bobID, "bob-gate")
	if err != nil {
		t.Fatalf("activate bob: %v", err)
	}

	inResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: bob.PrimaryAddress}}},
	})
	if err != nil || inResp.Action != "reject" || inResp.Response == nil || inResp.Response.Status != 451 || inResp.Response.Enhanced != "4.7.1" {
		t.Fatalf("external inbound without key got %+v err=%v, want 451 4.7.1 reject", inResp, err)
	}

	localResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context: maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{
			From: &maildir.MTAHookAddress{Address: alice.PrimaryAddress},
			To:   []maildir.MTAHookAddress{{Address: bob.PrimaryAddress}},
		},
	})
	if err != nil || localResp.Action != "reject" || localResp.Response == nil || localResp.Response.Status != 451 {
		t.Fatalf("authenticated local-to-local without recipient key got %+v err=%v, want 451 reject", localResp, err)
	}

	shortKey := newTestPGPKey(t, clock.Now().Add(-time.Minute), 2*time.Hour)
	if _, err := svc.RegisterPublicKey(ctx, bobID, shortKey); err != nil {
		t.Fatalf("register bob key: %v", err)
	}

	okLocal, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context: maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{
			From: &maildir.MTAHookAddress{Address: alice.PrimaryAddress},
			To:   []maildir.MTAHookAddress{{Address: bob.PrimaryAddress}},
		},
		Message: &maildir.MTAHookMessage{Size: 4096, Headers: fromHeader(alice.PrimaryAddress)},
	})
	if err != nil || okLocal.Action != "accept" {
		t.Fatalf("free local-to-local with active key got %+v err=%v, want accept", okLocal, err)
	}

	freeExt, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context: maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{
			From: &maildir.MTAHookAddress{Address: alice.PrimaryAddress},
			To:   []maildir.MTAHookAddress{{Address: "outside@partner.test"}},
		},
	})
	if err != nil || freeExt.Action != "accept" {
		t.Fatalf("verified free external recipient got %+v err=%v, want accept", freeExt, err)
	}

	spoofResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context: maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{
			From: &maildir.MTAHookAddress{Address: bob.PrimaryAddress},
			To:   []maildir.MTAHookAddress{{Address: bob.PrimaryAddress}},
		},
	})
	if err != nil || spoofResp.Action != "reject" {
		t.Fatalf("spoofed envelope.from got %+v err=%v, want reject", spoofResp, err)
	}

	clock.Advance(3 * time.Hour)
	expiredResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: bob.PrimaryAddress}}},
	})
	if err != nil || expiredResp.Action != "reject" || expiredResp.Response == nil || expiredResp.Response.Status != 451 {
		t.Fatalf("expired recipient key got %+v err=%v, want 451 reject", expiredResp, err)
	}
	if _, err := svc.LookupWKDKey(ctx, "mail.example.test", pgpcheck.WKDHash("bob-gate")); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("expired key WKD got %v, want ErrNotFound", err)
	}
}

func TestMultiRecipientBurstTripwireAndFeedbackCeilings(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	paidID := seedAccount(t, store, "paidburst", true, true)
	mb, _, err := openMailbox(t, svc, store, paidID, "burst-sender")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}

	recipients := make([]maildir.MTAHookAddress, 31)
	for i := range recipients {
		recipients[i] = maildir.MTAHookAddress{Address: fmt.Sprintf("ext%d@partner.test", i)}
	}
	resp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: recipients},
		Message:  &maildir.MTAHookMessage{Size: 1024, Headers: fromHeader(mb.PrimaryAddress)},
	})
	if err != nil || resp.Action != "reject" {
		t.Fatalf("31-recipient burst on new mailbox got %+v err=%v, want reject", resp, err)
	}

	subsequent, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: []maildir.MTAHookAddress{{Address: "one@partner.test"}}},
	})
	if err != nil || subsequent.Action != "reject" {
		t.Fatalf("subsequent send after burst pause got %+v err=%v, want reject", subsequent, err)
	}
	alerts, err := svc.ListOperatorAlerts(ctx, mb.ID)
	if err != nil || len(alerts) != 1 || alerts[0].Code != "burst_rate_exceeded" {
		t.Fatalf("operator alerts = %+v err=%v, want 1 burst_rate_exceeded alert", alerts, err)
	}

	delayedID := seedAccount(t, store, "delayedbounce", true, true)
	mb2, _, err := openMailbox(t, svc, store, delayedID, "delayed-sender")
	if err != nil {
		t.Fatalf("activate mb2: %v", err)
	}
	for i := 0; i < 4; i++ {
		res, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{
			MailboxID:      mb2.ID,
			EventType:      maildir.EventBounceHard,
			RecipientCount: 1,
		})
		if err != nil || res.OutboundPaused {
			t.Fatalf("bounce %d should not pause yet: %+v err=%v", i+1, res, err)
		}
	}
	res5, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{
		MailboxID:      mb2.ID,
		EventType:      maildir.EventBounceHard,
		RecipientCount: 1,
	})
	if err != nil || !res5.OutboundPaused || res5.PauseReason != "hard_bounce_threshold_exceeded" {
		t.Fatalf("5th delayed hard bounce should trigger absolute ceiling pause: %+v err=%v", res5, err)
	}

	compID := seedAccount(t, store, "complaint", true, true)
	mb3, _, err := openMailbox(t, svc, store, compID, "complaint-sender")
	if err != nil {
		t.Fatalf("activate mb3: %v", err)
	}
	resComp, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{
		Subject:        mb3.OIDCSub,
		EventType:      maildir.EventComplaint,
		RecipientCount: 2,
	})
	if err != nil || !resComp.OutboundPaused || resComp.PauseReason != "complaint_threshold_exceeded" {
		t.Fatalf("2 complaints should pause: %+v err=%v", resComp, err)
	}
}

func TestOverflowSafeQuotaAndFeedbackValidation(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	accountID := seedAccount(t, store, "overflow", true, false)
	mb, _, err := openMailbox(t, svc, store, accountID, "overflow-box")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.RegisterPublicKey(ctx, accountID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatalf("register key: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_mail_mailboxes SET used_bytes = $2 WHERE id = $1`, mb.ID, int64(512*1024)); err != nil {
		t.Fatalf("set used_bytes: %v", err)
	}

	maxResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}}},
		Message:  &maildir.MTAHookMessage{Size: math.MaxInt64},
	})
	if err != nil || maxResp.Action != "reject" || maxResp.Response == nil || maxResp.Response.Status != 552 {
		t.Fatalf("MaxInt64 message size got %+v err=%v, want 552 reject", maxResp, err)
	}

	negResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}}},
		Message:  &maildir.MTAHookMessage{Size: -5},
	})
	if err != nil || negResp.Action != "reject" {
		t.Fatalf("negative message size got %+v err=%v, want reject", negResp, err)
	}

	if _, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{
		MailboxID:      mb.ID,
		EventType:      maildir.EventBounceHard,
		RecipientCount: math.MaxInt32 + 1,
	}); !errors.Is(err, maildir.ErrInvalidInput) {
		t.Fatalf("oversized recipientCount got %v, want ErrInvalidInput", err)
	}
}

func TestConcurrencyRacesAntiSquattingIDORAndAppPasswordLifecycle(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()

	aliceID := seedAccount(t, store, "race-a", true, true)
	bobID := seedAccount(t, store, "race-b", true, true)
	alice, _, err := openMailbox(t, svc, store, aliceID, "race-alice")
	if err != nil {
		t.Fatalf("activate alice: %v", err)
	}
	_, _, err = openMailbox(t, svc, store, bobID, "race-bob")
	if err != nil {
		t.Fatalf("activate bob: %v", err)
	}
	if _, err := svc.RegisterPublicKey(ctx, aliceID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatalf("register alice key: %v", err)
	}

	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		owner := aliceID
		if i%2 == 1 {
			owner = bobID
		}
		go func(id string) {
			defer wg.Done()
			if _, err := svc.ClaimAlias(ctx, id, "contested-alias", "mail.example.test"); err == nil {
				winners.Add(1)
			}
		}(owner)
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("alias race winners = %d, want 1", winners.Load())
	}

	squatterClaim, err := svc.ClaimCustomDomain(ctx, bobID, "brand.example.test")
	if err != nil {
		t.Fatalf("bob pending claim: %v", err)
	}
	realOwnerClaim, err := svc.ClaimCustomDomain(ctx, aliceID, "brand.example.test")
	if err != nil {
		t.Fatalf("alice pending claim should not be blocked by bob's pending claim: %v", err)
	}
	dns.Set("_sesame-verify.brand.example.test", realOwnerClaim.TXTValue)
	verifiedDomain, err := svc.VerifyCustomDomain(ctx, aliceID, realOwnerClaim.ID)
	if err != nil || verifiedDomain.Status != maildir.DomainStatusVerified {
		t.Fatalf("alice verify custom domain: %+v err=%v", verifiedDomain, err)
	}
	if _, err := svc.ClaimCustomDomain(ctx, bobID, "brand.example.test"); !errors.Is(err, maildir.ErrConflict) {
		t.Fatalf("bob claiming verified domain got %v, want ErrConflict", err)
	}
	if _, err := svc.VerifyCustomDomain(ctx, bobID, squatterClaim.ID); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("bob's stale pending claim should be removed after alice verified, got %v", err)
	}

	customAlias, err := svc.ClaimAlias(ctx, aliceID, "hello", "brand.example.test")
	if err != nil {
		t.Fatalf("claim custom domain alias: %v", err)
	}

	if err := svc.DisableAlias(ctx, bobID, customAlias.ID); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("bob disabling alice alias got %v, want ErrNotFound", err)
	}
	if err := svc.DeleteCustomDomain(ctx, bobID, verifiedDomain.ID); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("bob deleting alice domain got %v, want ErrNotFound", err)
	}

	ap, err := svc.CreateAppPassword(ctx, aliceID, securityGeneration(t, store, aliceID), "Apple Mail")
	if err != nil {
		t.Fatalf("create app password: %v", err)
	}
	if err := svc.RevokeAppPassword(ctx, bobID, ap.ID); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("bob revoking alice app password got %v, want ErrNotFound", err)
	}
	rec, err := svc.VerifyAppPassword(ctx, alice.PrimaryAddress, ap.Secret)
	if err != nil || rec.Subject != alice.OIDCSub {
		t.Fatalf("verify valid app password: %+v err=%v", rec, err)
	}
	if err := svc.DisableAlias(ctx, aliceID, customAlias.ID); err != nil {
		t.Fatalf("alice disable alias: %v", err)
	}
	if _, err := svc.LookupDirectoryByRecipient(ctx, customAlias.Address); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("disabled alias recipient lookup got %v, want ErrNotFound", err)
	}
	if _, err := svc.LookupWKDKey(ctx, "brand.example.test", customAlias.WKDHash); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("disabled alias WKD got %v, want ErrNotFound", err)
	}

	if err := svc.RevokeAppPassword(ctx, aliceID, ap.ID); err != nil {
		t.Fatalf("revoke app password: %v", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, alice.PrimaryAddress, ap.Secret); !errors.Is(err, maildir.ErrAppPasswordInvalid) {
		t.Fatalf("revoked app password should fail, got %v", err)
	}

	ap2, err := svc.CreateAppPassword(ctx, aliceID, securityGeneration(t, store, aliceID), "FairEmail")
	if err != nil {
		t.Fatalf("create ap2: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, aliceID); err != nil {
		t.Fatalf("bump security_generation: %v", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, alice.PrimaryAddress, ap2.Secret); !errors.Is(err, maildir.ErrAppPasswordInvalid) {
		t.Fatalf("app password after password change (security_generation bump) must fail, got %v", err)
	}
}

func TestSuspendedCustomDomainNullSenderAndUnknownStageHardening(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()

	aliceID := seedAccount(t, store, "hard-a", true, true)
	bobID := seedAccount(t, store, "hard-b", true, true)
	alice, _, err := openMailbox(t, svc, store, aliceID, "hard-alice")
	if err != nil {
		t.Fatalf("activate alice: %v", err)
	}
	_, _, err = openMailbox(t, svc, store, bobID, "hard-bob")
	if err != nil {
		t.Fatalf("activate bob: %v", err)
	}
	if _, err := svc.RegisterPublicKey(ctx, aliceID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatalf("register key: %v", err)
	}
	ap, err := svc.CreateAppPassword(ctx, aliceID, securityGeneration(t, store, aliceID), "IMAP")
	if err != nil {
		t.Fatalf("create app password: %v", err)
	}

	claim, err := svc.ClaimCustomDomain(ctx, aliceID, "corp.example.test")
	if err != nil {
		t.Fatalf("claim domain: %v", err)
	}
	dns.Set("_sesame-verify.corp.example.test", claim.TXTValue)
	if _, err := svc.VerifyCustomDomain(ctx, aliceID, claim.ID); err != nil {
		t.Fatalf("verify domain: %v", err)
	}
	corpAlias, err := svc.ClaimAlias(ctx, aliceID, "ceo", "corp.example.test")
	if err != nil {
		t.Fatalf("claim corp alias: %v", err)
	}

	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_mail_custom_domains SET status = 'suspended' WHERE id = $1`, claim.ID); err != nil {
		t.Fatalf("suspend custom domain: %v", err)
	}

	if err := svc.DeleteCustomDomain(ctx, aliceID, claim.ID); !errors.Is(err, maildir.ErrConflict) {
		t.Fatalf("deleting suspended custom domain must fail with ErrConflict, got %v", err)
	}
	if _, err := svc.ClaimCustomDomain(ctx, bobID, "corp.example.test"); !errors.Is(err, maildir.ErrConflict) {
		t.Fatalf("bob claiming suspended custom domain must fail with ErrConflict, got %v", err)
	}
	if _, err := svc.LookupDirectoryBySubject(ctx, corpAlias.Address); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("subject lookup via suspended custom domain alias got %v, want ErrNotFound", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, corpAlias.Address, ap.Secret); !errors.Is(err, maildir.ErrAppPasswordInvalid) {
		t.Fatalf("app password login via suspended custom domain alias got %v, want ErrAppPasswordInvalid", err)
	}
	suspFromResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "MAIL", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: corpAlias.Address}},
	})
	if err != nil || suspFromResp.Action != "reject" {
		t.Fatalf("MAIL FROM on suspended custom domain got %+v err=%v, want reject", suspFromResp, err)
	}

	nullFromResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: ""}, To: []maildir.MTAHookAddress{{Address: "outside@partner.test"}}},
	})
	if err != nil || nullFromResp.Action != "reject" {
		t.Fatalf("authenticated null MAIL FROM:<> got %+v err=%v, want reject", nullFromResp, err)
	}

	unknownStageResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context: maildir.MTAHookContext{Stage: ""},
	})
	if err != nil || unknownStageResp.Action != "reject" {
		t.Fatalf("empty stage must fail closed, got %+v err=%v", unknownStageResp, err)
	}

	ghostLocalResp, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT", SASL: &maildir.MTAHookSASL{Login: alice.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: alice.PrimaryAddress}, To: []maildir.MTAHookAddress{{Address: "nobody@mail.example.test"}}},
	})
	if err != nil || ghostLocalResp.Action != "reject" || ghostLocalResp.Response == nil || ghostLocalResp.Response.Enhanced != "5.1.1" {
		t.Fatalf("non-existent local hosted domain recipient got %+v err=%v, want 5.1.1 reject", ghostLocalResp, err)
	}

	if _, err := svc.ClaimCustomDomain(ctx, aliceID, "sub.mail.example.test"); !errors.Is(err, maildir.ErrInvalidDomain) {
		t.Fatalf("subdomain of system domain must be rejected, got %v", err)
	}

	limitSvc, err := maildir.New(store.DB(), maildir.Config{
		PrimaryDomain:    "mail.example.test",
		OIDCClientID:     "sesame-mail",
		SubjectPepper:    []byte("fictional-maildir-subject-pepper-32bytes!"),
		Names:            testNames(t, store),
		MaxCustomDomains: 2,
		PendingDomainTTL: time.Hour,
		DNSResolver:      dns,
		Now:              clock.Now,
	})
	if err != nil {
		t.Fatalf("new limitSvc: %v", err)
	}
	limUserID := seedAccount(t, store, "domlim", true, true)
	if _, _, err := openMailbox(t, limitSvc, store, limUserID, "domlim-box"); err != nil {
		t.Fatalf("activate domlim: %v", err)
	}
	if _, err := limitSvc.ClaimCustomDomain(ctx, limUserID, "first-lim.example.test"); err != nil {
		t.Fatalf("claim first: %v", err)
	}
	if _, err := limitSvc.ClaimCustomDomain(ctx, limUserID, "second-lim.example.test"); err != nil {
		t.Fatalf("claim second: %v", err)
	}
	clock.Advance(2 * time.Hour)
	if _, err := limitSvc.ClaimCustomDomain(ctx, limUserID, "third-lim.example.test"); err != nil {
		t.Fatalf("claim third after expiry: %v", err)
	}
	if _, err := limitSvc.ClaimCustomDomain(ctx, limUserID, "fourth-lim.example.test"); err != nil {
		t.Fatalf("claim fourth after expiry: %v", err)
	}
	if _, err := limitSvc.ClaimCustomDomain(ctx, limUserID, "first-lim.example.test"); !errors.Is(err, maildir.ErrLimitReached) {
		t.Fatalf("resurrecting expired pending domain past MaxCustomDomains must fail with ErrLimitReached, got %v", err)
	}
}

func TestStaffResumeRestartsFeedbackButPreservesRecipientWindows(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()
	resume := func(mailboxID string) {
		t.Helper()
		if _, err := store.DB().ExecContext(ctx, `
			UPDATE sesame_mail_mailboxes
			SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL, outbound_resumed_at = $2
			WHERE id = $1
		`, mailboxID, clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	send := func(mb maildir.Mailbox, count int) maildir.MTAHookResponse {
		t.Helper()
		recipients := make([]maildir.MTAHookAddress, count)
		for i := range recipients {
			recipients[i] = maildir.MTAHookAddress{Address: fmt.Sprintf("resume%d@partner.test", i)}
		}
		response, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
			Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
			Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: recipients},
			Message:  &maildir.MTAHookMessage{Size: 1024, Headers: fromHeader(mb.PrimaryAddress)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return response
	}

	complainerID := seedAccount(t, store, "resumecomplaint", true, true)
	complainer, _, err := openMailbox(t, svc, store, complainerID, "resume-complaint")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: complainer.ID, EventType: maildir.EventComplaint, RecipientCount: 2}); err != nil || !res.OutboundPaused {
		t.Fatalf("complaints did not pause: %+v %v", res, err)
	}
	clock.Advance(time.Minute)
	resume(complainer.ID)
	clock.Advance(time.Minute)
	if res, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: complainer.ID, EventType: maildir.EventBounceSoft, RecipientCount: 1}); err != nil || res.OutboundPaused {
		t.Fatalf("complaints from before the resume paused the mailbox again: %+v %v", res, err)
	}
	if res, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: complainer.ID, EventType: maildir.EventComplaint, RecipientCount: 2}); err != nil || !res.OutboundPaused || res.PauseReason != "complaint_threshold_exceeded" {
		t.Fatalf("new complaints after the resume did not pause: %+v %v", res, err)
	}

	senderID := seedAccount(t, store, "resumeburst", true, true)
	sender, _, err := openMailbox(t, svc, store, senderID, "resume-burst")
	if err != nil {
		t.Fatal(err)
	}
	if response := send(sender, 30); response.Action == "reject" {
		t.Fatalf("30 recipients on a new Plus mailbox were refused: %+v", response)
	}
	if response := send(sender, 31); response.Action != "reject" {
		t.Fatalf("an oversized burst was accepted: %+v", response)
	}
	clock.Advance(time.Minute)
	resume(sender.ID)
	clock.Advance(time.Minute)
	if response := send(sender, 1); response.Action != "reject" {
		t.Fatalf("a resume cleared the rolling window: %+v", response)
	}
	clock.Advance(58 * time.Minute)
	if response := send(sender, 1); response.Action != "accept" {
		t.Fatalf("an expired hour still blocked sending: %+v", response)
	}
}

type pauseRecorder struct {
	pauses []maildir.AutomatedPause
	fail   error
}

func (r *pauseRecorder) notify(_ context.Context, tx *sql.Tx, pause maildir.AutomatedPause) error {
	if tx == nil {
		return errors.New("pause statement queued outside the pause transaction")
	}
	if r.fail != nil {
		return r.fail
	}
	r.pauses = append(r.pauses, pause)
	return nil
}

func accountEmail(t *testing.T, store *accounts.PostgresStore, accountID string) string {
	t.Helper()
	var email string
	if err := store.DB().QueryRowContext(context.Background(), `SELECT email FROM sesame_accounts WHERE id = $1`, accountID).Scan(&email); err != nil {
		t.Fatalf("account email: %v", err)
	}
	return email
}

func burstRecipients(count int) []maildir.MTAHookAddress {
	recipients := make([]maildir.MTAHookAddress, count)
	for i := range recipients {
		recipients[i] = maildir.MTAHookAddress{Address: fmt.Sprintf("ext%d@partner.test", i)}
	}
	return recipients
}

func burstHook(svc *maildir.Service, mb maildir.Mailbox, count int) (maildir.MTAHookResponse, error) {
	return svc.EvaluateMTAHook(context.Background(), maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: burstRecipients(count)},
		Message:  &maildir.MTAHookMessage{Size: 1024, Headers: fromHeader(mb.PrimaryAddress)},
	})
}

func TestAutomaticPausesQueueOneStatementOfReasons(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	recorder := &pauseRecorder{}
	svc.SetPauseNotifier(recorder.notify)
	ctx := context.Background()

	burstID := seedAccount(t, store, "sorburst", true, true)
	burst, _, err := openMailbox(t, svc, store, burstID, "sor-burst")
	if err != nil {
		t.Fatalf("activate burst: %v", err)
	}
	if resp, err := burstHook(svc, burst, 31); err != nil || resp.Action != "reject" {
		t.Fatalf("burst = %+v err=%v", resp, err)
	}
	if resp, err := burstHook(svc, burst, 1); err != nil || resp.Action != "reject" {
		t.Fatalf("send while paused = %+v err=%v", resp, err)
	}

	complaintID := seedAccount(t, store, "sorcomplaint", true, true)
	complaint, _, err := openMailbox(t, svc, store, complaintID, "sor-complaint")
	if err != nil {
		t.Fatalf("activate complaint: %v", err)
	}
	for range 2 {
		if _, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: complaint.ID, EventType: maildir.EventComplaint, RecipientCount: 2}); err != nil {
			t.Fatalf("complaint feedback: %v", err)
		}
	}

	bounceID := seedAccount(t, store, "sorbounce", true, true)
	bounce, _, err := openMailbox(t, svc, store, bounceID, "sor-bounce")
	if err != nil {
		t.Fatalf("activate bounce: %v", err)
	}
	for range 6 {
		if _, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: bounce.ID, EventType: maildir.EventBounceHard, RecipientCount: 1}); err != nil {
			t.Fatalf("bounce feedback: %v", err)
		}
	}

	ratioID := seedAccount(t, store, "sorratio", true, true)
	ratio, _, err := openMailbox(t, svc, store, ratioID, "sor-ratio")
	if err != nil {
		t.Fatalf("activate ratio: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO sesame_mail_outbound_events (id, mailbox_id, event_type, recipient_count, occurred_at)
		VALUES ('ev_sor_ratio_sent', $1, 'sent', 40, $2)
	`, ratio.ID, clock.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("seed sent events: %v", err)
	}
	for range 2 {
		if _, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: ratio.ID, EventType: maildir.EventBounceHard, RecipientCount: 1}); err != nil {
			t.Fatalf("ratio feedback: %v", err)
		}
	}

	want := []struct {
		account, reason, limit string
	}{
		{burstID, "burst_rate_exceeded", "tried to send to more recipients than its limit of 30 an hour or 150 a day"},
		{complaintID, "complaint_threshold_exceeded", "reported 2 or more messages from your address as spam within 24 hours"},
		{bounceID, "hard_bounce_threshold_exceeded", "5 or more messages from your address went to addresses that do not exist"},
		{ratioID, "hard_bounce_threshold_exceeded", "At least 5% of the messages from your address"},
	}
	if len(recorder.pauses) != len(want) {
		t.Fatalf("statements = %+v, want %d", recorder.pauses, len(want))
	}
	for i, w := range want {
		got := recorder.pauses[i]
		if got.AccountID != w.account || got.Email != accountEmail(t, store, w.account) || got.Reason != w.reason || !strings.Contains(got.Limit, w.limit) {
			t.Fatalf("statement %d = %+v, want account %s reason %s limit %q", i, got, w.account, w.reason, w.limit)
		}
	}
}

func TestDeletingAnAccountAndPausingItsMailNeverAbortEachOther(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	svc.SetPauseNotifier(func(ctx context.Context, tx *sql.Tx, pause maildir.AutomatedPause) error {
		_, err := accounts.RecordNotice(ctx, tx, accounts.NoticeEntry{AccountID: pause.AccountID, Kind: "statement-of-reasons", Subject: "Fictional pause", Body: "Fictional body."})
		return err
	})
	for name, act := range map[string]func(maildir.Mailbox) error{
		"burst": func(mb maildir.Mailbox) error {
			_, err := burstHook(svc, mb, 31)
			return err
		},
		"complaint": func(mb maildir.Mailbox) error {
			_, err := svc.RecordDeliveryFeedback(context.Background(), maildir.DeliveryFeedback{MailboxID: mb.ID, EventType: maildir.EventComplaint, RecipientCount: 2})
			return err
		},
	} {
		id := seedAccount(t, store, "order"+name, true, true)
		mb, _, err := openMailbox(t, svc, store, id, "order-"+name)
		if err != nil {
			t.Fatalf("activate %s: %v", name, err)
		}
		acted, deleted := testdb.RaceWithDeletion(t, store.DB(), id, func() error { return act(mb) }, func() error {
			return testdb.DeleteAccount(context.Background(), store.DB(), id)
		})
		if acted != nil || deleted != nil {
			t.Fatalf("the %s pause ended with %v and the deletion with %v", name, acted, deleted)
		}
	}
}

func TestAutomaticPauseRollsBackWhenTheStatementCannotBeQueued(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	svc.SetPauseNotifier((&pauseRecorder{fail: errors.New("fictional outbox failure")}).notify)
	ctx := context.Background()

	complaintID := seedAccount(t, store, "sorfailc", true, true)
	complaint, _, err := openMailbox(t, svc, store, complaintID, "sor-fail-complaint")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: complaint.ID, EventType: maildir.EventComplaint, RecipientCount: 2}); err == nil {
		t.Fatal("feedback succeeded although the statement could not be queued")
	}
	burstID := seedAccount(t, store, "sorfailb", true, true)
	burst, _, err := openMailbox(t, svc, store, burstID, "sor-fail-burst")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := burstHook(svc, burst, 31); err == nil {
		t.Fatal("hook succeeded although the statement could not be queued")
	}

	for _, id := range []string{complaint.ID, burst.ID} {
		var enabled bool
		var events, alerts int
		if err := store.DB().QueryRowContext(ctx, `
			SELECT m.outbound_enabled,
				(SELECT count(*) FROM sesame_mail_outbound_events e WHERE e.mailbox_id = m.id),
				(SELECT count(*) FROM sesame_mail_operator_alerts a WHERE a.mailbox_id = m.id)
			FROM sesame_mail_mailboxes m WHERE m.id = $1
		`, id).Scan(&enabled, &events, &alerts); err != nil {
			t.Fatalf("mailbox state: %v", err)
		}
		if !enabled || events != 0 || alerts != 0 {
			t.Fatalf("mailbox %s after failed statement: enabled=%v events=%d alerts=%d, want the pause rolled back", id, enabled, events, alerts)
		}
	}
}

func fromHeader(address string, name ...string) [][2]string {
	return [][2]string{{"From", " " + strings.Join(append(name, "<"+address+">"), " ")}}
}

func TestAuthenticatedSubmissionRefusesSenderHeadersTheMailboxDoesNotOwn(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	adaID := seedAccount(t, store, "ada", true, false)
	graceID := seedAccount(t, store, "grace", true, false)
	ada, _, err := openMailbox(t, svc, store, adaID, "ada-header")
	if err != nil {
		t.Fatalf("activate ada: %v", err)
	}
	grace, _, err := openMailbox(t, svc, store, graceID, "grace-header")
	if err != nil {
		t.Fatalf("activate grace: %v", err)
	}
	if _, err := svc.RegisterPublicKey(ctx, graceID, newTestPGPKey(t, clock.Now().Add(-time.Minute), 24*time.Hour)); err != nil {
		t.Fatalf("register grace key: %v", err)
	}
	alias, err := svc.ClaimAlias(ctx, adaID, "ada-header-alias", "mail.example.test")
	if err != nil {
		t.Fatalf("claim alias: %v", err)
	}

	submit := func(headers [][2]string) maildir.MTAHookResponse {
		t.Helper()
		response, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
			Context: maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: ada.OIDCSub}},
			Envelope: maildir.MTAHookEnvelope{
				From: &maildir.MTAHookAddress{Address: ada.PrimaryAddress},
				To:   []maildir.MTAHookAddress{{Address: grace.PrimaryAddress}},
			},
			Message: &maildir.MTAHookMessage{Size: 512, Headers: headers},
		})
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	refused := func(label string, headers [][2]string) {
		t.Helper()
		response := submit(headers)
		if response.Action != "reject" || response.Response == nil || response.Response.Status != 550 || response.Response.Enhanced != "5.7.1" {
			t.Fatalf("%s got %+v, want 550 5.7.1 reject", label, response)
		}
	}

	if response := submit(fromHeader(ada.PrimaryAddress)); response.Action != "accept" {
		t.Fatalf("own From header got %+v, want accept", response)
	}
	if response := submit([][2]string{{"from", " \"Ada =?utf-8?q?L=C3=B6vel?=\"\r\n <" + strings.ToUpper(alias.Address) + ">"}}); response.Action != "accept" {
		t.Fatalf("own alias with a folded encoded name got %+v, want accept", response)
	}
	for charset, name := range map[string]string{
		"windows-1251": "=?windows-1251?B?wOTg?=",
		"ISO-2022-JP":  "=?ISO-2022-JP?B?GyRCJUYlOSVIGyhC?=",
		"windows-1252": "=?windows-1252?Q?Ada_L=F6vel?=",
	} {
		if response := submit(fromHeader(ada.PrimaryAddress, name)); response.Action != "accept" {
			t.Fatalf("own From header with a %s name got %+v, want accept", charset, response)
		}
	}
	if response := submit(fromHeader(grace.PrimaryAddress, "=?windows-1251?B?wOTg?=")); response.Action != "reject" || response.Response == nil || !strings.Contains(response.Response.Message, "not owned by the authenticated mailbox") {
		t.Fatalf("another mailbox behind a windows-1251 name got %+v, want a refusal for an address the mailbox does not own", response)
	}
	if response := submit([][2]string{{"From", " <" + alias.Address + ">"}, {"Sender", " <" + ada.PrimaryAddress + ">"}}); response.Action != "accept" {
		t.Fatalf("own alias with own Sender got %+v, want accept", response)
	}

	refused("another mailbox in From", fromHeader(grace.PrimaryAddress))
	refused("another mailbox among several From addresses", [][2]string{{"From", " <" + ada.PrimaryAddress + ">, <" + grace.PrimaryAddress + ">"}})
	refused("another mailbox in Sender", [][2]string{{"From", " <" + ada.PrimaryAddress + ">"}, {"Sender", " <" + grace.PrimaryAddress + ">"}})
	refused("an outside address in From", fromHeader("ceo@partner.test"))
	refused("a second From header", [][2]string{{"From", " <" + ada.PrimaryAddress + ">"}, {"From", " <" + grace.PrimaryAddress + ">"}})
	refused("no From header", [][2]string{{"Sender", " <" + ada.PrimaryAddress + ">"}})
	refused("no headers at all", nil)
	refused("an unparsable From header", [][2]string{{"From", " undisclosed-recipients:;"}})
	refused("an empty From header", [][2]string{{"From", " "}})

	if err := svc.DisableAlias(ctx, adaID, alias.ID); err != nil {
		t.Fatalf("disable alias: %v", err)
	}
	refused("a disabled alias in From", fromHeader(alias.Address))

	response, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: ada.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: ada.PrimaryAddress}, To: []maildir.MTAHookAddress{{Address: grace.PrimaryAddress}}},
	})
	if err != nil || response.Action != "reject" {
		t.Fatalf("DATA without a message got %+v err=%v, want reject", response, err)
	}
}

func TestMailNamesAreNeverReusedAfterDeletion(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	userDeleted := seedAccount(t, store, "names-user", true, true)
	if _, _, err := openMailbox(t, svc, store, userDeleted, "rasa-user"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, userDeleted, "rasa-alias", "alias.example.test"); err != nil {
		t.Fatalf("alias: %v", err)
	}
	if err := testdb.DeleteAccount(ctx, store.DB(), userDeleted); err != nil {
		t.Fatalf("user delete: %v", err)
	}
	adminDeleted := seedAccount(t, store, "names-admin", true, true)
	if _, _, err := openMailbox(t, svc, store, adminDeleted, "rasa-admin"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, adminDeleted); err != nil {
		t.Fatalf("admin delete: %v", err)
	}

	newcomer := seedAccount(t, store, "names-new", true, true)
	for _, name := range []string{"rasa-user", "RASA-USER", "rasa-alias", "rasa-admin"} {
		if _, _, err := openMailbox(t, svc, store, newcomer, name); !errors.Is(err, names.ErrTaken) {
			t.Fatalf("mailbox %q after deletion: %v, want names.ErrTaken", name, err)
		}
	}
	if _, _, err := openMailbox(t, svc, store, newcomer, "rasa-new"); err != nil {
		t.Fatalf("activate a fresh name: %v", err)
	}
	for _, name := range []string{"rasa-user", "rasa-alias", "rasa-admin"} {
		if _, err := svc.ClaimAlias(ctx, newcomer, name, "mail.example.test"); !errors.Is(err, maildir.ErrConflict) {
			t.Fatalf("alias %q after deletion: %v, want ErrConflict", name, err)
		}
	}
}

func TestRefusedNameClaimLeavesNoMailboxBehind(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	first := seedAccount(t, store, "names-first", true, true)
	if _, _, err := openMailbox(t, svc, store, first, "held-name"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if err := testdb.DeleteAccount(ctx, store.DB(), first); err != nil {
		t.Fatalf("delete: %v", err)
	}
	second := seedAccount(t, store, "names-second", true, true)
	if _, _, err := openMailbox(t, svc, store, second, "held-name"); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("activate a held name: %v, want names.ErrTaken", err)
	}
	var mailboxes, aliases int
	if err := store.DB().QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM sesame_mail_mailboxes WHERE account_id = $1),
			(SELECT COUNT(*) FROM sesame_mail_aliases WHERE local_part = 'held-name')`, second).Scan(&mailboxes, &aliases); err != nil {
		t.Fatalf("count: %v", err)
	}
	if mailboxes != 0 || aliases != 0 {
		t.Fatalf("refused activation left %d mailboxes and %d aliases", mailboxes, aliases)
	}
	if _, _, err := openMailbox(t, svc, store, second, "other-name"); err != nil {
		t.Fatalf("activate another name after the refusal: %v", err)
	}
}

func TestOwnDomainAliasesDoNotUseTheSharedNames(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()

	owner := seedAccount(t, store, "names-owner", true, true)
	if _, _, err := openMailbox(t, svc, store, owner, "domain-owner"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	domainClaim, err := svc.ClaimCustomDomain(ctx, owner, "own.example.test")
	if err != nil {
		t.Fatalf("claim domain: %v", err)
	}
	dns.Set("_sesame-verify.own.example.test", domainClaim.TXTValue)
	if _, err := svc.VerifyCustomDomain(ctx, owner, domainClaim.ID); err != nil {
		t.Fatalf("verify domain: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, owner, "own-name", "own.example.test"); err != nil {
		t.Fatalf("own domain alias: %v", err)
	}
	other := seedAccount(t, store, "names-other", true, true)
	if _, _, err := openMailbox(t, svc, store, other, "own-name"); err != nil {
		t.Fatalf("a Sesame mailbox with a name used only on a person's own domain: %v", err)
	}
}

func TestStartUpRecordsNamesFromBeforeClaims(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()
	claims := testNames(t, store)

	early := seedAccount(t, store, "names-early", true, true)
	if _, _, err := openMailbox(t, svc, store, early, "early-name"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, early, "early-alias", "alias.example.test"); err != nil {
		t.Fatalf("alias: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_name_claims`); err != nil {
		t.Fatalf("forget claims: %v", err)
	}
	forgetNameBackfill(t, store)
	added, err := claims.Backfill(ctx, store.DB(), svc.SystemDomains(), clock.Now())
	if err != nil || added != 2 {
		t.Fatalf("backfill added %d, %v; want 2", added, err)
	}
	again, err := claims.Backfill(ctx, store.DB(), svc.SystemDomains(), clock.Now())
	if err != nil || again != 0 {
		t.Fatalf("second backfill added %d, %v; want 0", again, err)
	}
	if err := testdb.DeleteAccount(ctx, store.DB(), early); err != nil {
		t.Fatalf("delete: %v", err)
	}
	late := seedAccount(t, store, "names-late", true, true)
	for _, name := range []string{"early-name", "early-alias"} {
		if _, _, err := openMailbox(t, svc, store, late, name); !errors.Is(err, names.ErrTaken) {
			t.Fatalf("mailbox %q from before claims: %v, want names.ErrTaken", name, err)
		}
	}
}

func TestBackfillWithoutMailDomainsRecordsSesameNamesOnly(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()
	claims := testNames(t, store)

	owner := seedAccount(t, store, "names-offline", true, true)
	if _, _, err := openMailbox(t, svc, store, owner, "offline-box"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, owner, "offline-alias", "alias.example.test"); err != nil {
		t.Fatalf("alias: %v", err)
	}
	domainClaim, err := svc.ClaimCustomDomain(ctx, owner, "offline.example.test")
	if err != nil {
		t.Fatalf("claim domain: %v", err)
	}
	dns.Set("_sesame-verify.offline.example.test", domainClaim.TXTValue)
	if _, err := svc.VerifyCustomDomain(ctx, owner, domainClaim.ID); err != nil {
		t.Fatalf("verify domain: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, owner, "offline-own", "offline.example.test"); err != nil {
		t.Fatalf("own domain alias: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_name_claims`); err != nil {
		t.Fatalf("forget claims: %v", err)
	}
	forgetNameBackfill(t, store)
	added, err := claims.Backfill(ctx, store.DB(), nil, clock.Now())
	if err != nil || added != 2 {
		t.Fatalf("backfill with no Mail domains added %d, %v; want 2", added, err)
	}
	for name, want := range map[string]bool{"offline-box": true, "offline-alias": true, "offline-own": false} {
		taken, err := claims.Taken(ctx, name)
		if err != nil || taken != want {
			t.Fatalf("%s taken = %v, %v; want %v", name, taken, err, want)
		}
	}
}

func TestADeletedOwnDomainLeavesItsNamesFreeAfterARestart(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()
	claims := testNames(t, store)
	if _, err := claims.Backfill(ctx, store.DB(), svc.SystemDomains(), clock.Now()); err != nil {
		t.Fatalf("first start: %v", err)
	}

	owner := seedAccount(t, store, "names-dropped-domain", true, true)
	if _, _, err := openMailbox(t, svc, store, owner, "dropped-owner"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	domainClaim, err := svc.ClaimCustomDomain(ctx, owner, "dropped.example.test")
	if err != nil {
		t.Fatalf("claim domain: %v", err)
	}
	dns.Set("_sesame-verify.dropped.example.test", domainClaim.TXTValue)
	if _, err := svc.VerifyCustomDomain(ctx, owner, domainClaim.ID); err != nil {
		t.Fatalf("verify domain: %v", err)
	}
	if _, err := svc.ClaimAlias(ctx, owner, "dropped-own", "dropped.example.test"); err != nil {
		t.Fatalf("own domain alias: %v", err)
	}
	if err := svc.DeleteCustomDomain(ctx, owner, domainClaim.ID); err != nil {
		t.Fatalf("delete domain: %v", err)
	}
	for _, domains := range [][]string{svc.SystemDomains(), nil} {
		if added, err := claims.Backfill(ctx, store.DB(), domains, clock.Now()); err != nil || added != 0 {
			t.Fatalf("restart with domains %v added %d, %v; want 0", domains, added, err)
		}
	}
	if taken, err := claims.Taken(ctx, "dropped-own"); err != nil || taken {
		t.Fatalf("a name used only on a deleted own domain taken = %v, %v", taken, err)
	}
	if taken, err := claims.Taken(ctx, "dropped-owner"); err != nil || !taken {
		t.Fatalf("the mailbox name taken = %v, %v", taken, err)
	}
}

func TestAFailedBackfillRunsAgainAtTheNextStart(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()
	claims := testNames(t, store)

	owner := seedAccount(t, store, "names-interrupted", true, true)
	if _, _, err := openMailbox(t, svc, store, owner, "interrupted-box"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `DELETE FROM sesame_name_claims`); err != nil {
		t.Fatalf("forget claims: %v", err)
	}
	dropFault := func() {
		_, _ = store.DB().ExecContext(context.Background(), `DROP TRIGGER IF EXISTS fictional_backfill_fault ON sesame_name_key_check`)
		_, _ = store.DB().ExecContext(context.Background(), `DROP FUNCTION IF EXISTS fictional_backfill_fault()`)
	}
	dropFault()
	t.Cleanup(dropFault)
	if _, err := store.DB().ExecContext(ctx, `
		CREATE FUNCTION fictional_backfill_fault() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'fictional fault while recording the backfill'; END $$`); err != nil {
		t.Fatalf("fault function: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `
		CREATE TRIGGER fictional_backfill_fault BEFORE UPDATE ON sesame_name_key_check
		FOR EACH ROW EXECUTE FUNCTION fictional_backfill_fault()`); err != nil {
		t.Fatalf("fault trigger: %v", err)
	}
	if _, err := claims.Backfill(ctx, store.DB(), svc.SystemDomains(), clock.Now()); err == nil {
		t.Fatal("a backfill that could not record itself reported success")
	}
	if taken, err := claims.Taken(ctx, "interrupted-box"); err != nil || taken {
		t.Fatalf("a failed backfill kept part of its work: taken = %v, %v", taken, err)
	}
	dropFault()
	if added, err := claims.Backfill(ctx, store.DB(), svc.SystemDomains(), clock.Now()); err != nil || added != 1 {
		t.Fatalf("the next start added %d, %v; want 1", added, err)
	}
}

func TestClosedNameClaimsStillOpenANamedMailboxButRefuseAliases(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	ctx := context.Background()
	open := newTestService(t, store, clock, newFakeDNS())
	existing := seedAccount(t, store, "names-existing", true, true)
	if _, _, err := openMailbox(t, open, store, existing, "kept-box"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	closed, err := maildir.New(store.DB(), maildir.Config{
		PrimaryDomain: "mail.example.test",
		OIDCClientID:  "sesame-mail",
		SubjectPepper: []byte("fictional-maildir-subject-pepper-32bytes!"),
		Names:         &names.Claims{},
		Now:           clock.Now,
	})
	if err != nil {
		t.Fatalf("new closed service: %v", err)
	}
	if _, err := closed.GetMailbox(ctx, existing); err != nil {
		t.Fatalf("existing mailbox with claims closed: %v", err)
	}
	fresh := seedAccount(t, store, "names-fresh", true, true)
	if err := chooseTestUsername(store, fresh, "fresh-box"); err != nil {
		t.Fatalf("choose a username: %v", err)
	}
	if mb, _, err := closed.ActivateMailbox(ctx, fresh, ""); err != nil || mb.PrimaryAddress != "fresh-box@mail.example.test" {
		t.Fatalf("a named account with claims closed = %+v, %v; want its mailbox", mb, err)
	}
	if _, err := closed.ClaimAlias(ctx, existing, "fresh-alias", "mail.example.test"); !errors.Is(err, maildir.ErrNamesUnavailable) {
		t.Fatalf("alias with claims closed: %v, want ErrNamesUnavailable", err)
	}
}

func openMailbox(t *testing.T, svc *maildir.Service, store *accounts.PostgresStore, accountID, name string) (maildir.Mailbox, bool, error) {
	t.Helper()
	if err := chooseTestUsername(store, accountID, name); err != nil {
		return maildir.Mailbox{}, false, err
	}
	return svc.ActivateMailbox(context.Background(), accountID, name)
}

func chooseTestUsername(store *accounts.PostgresStore, accountID, name string) error {
	ctx := context.Background()
	var generation int64
	if err := store.DB().QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&generation); err != nil {
		return err
	}
	claims, err := names.Open(ctx, store.DB(), testNameKey)
	if err != nil {
		return err
	}
	_, err = store.ChooseUsername(ctx, accounts.UsernameChoice{
		AccountID:          accountID,
		ExpectedGeneration: generation,
		Username:           name,
		RecoveryCodeHash:   make([]byte, 32),
		Names:              claims,
		Now:                time.Now().UTC(),
	})
	return err
}

func seedUsernameMailAccount(t *testing.T, store *accounts.PostgresStore, username string) string {
	t.Helper()
	ctx := context.Background()
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	accountID := fmt.Sprintf("%x", raw)
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, password_hash, mail_invited) VALUES ($1, $2, 'fictional-mail-hash', TRUE)`, accountID, username); err != nil {
		t.Fatalf("seed username account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO sesame_licences (id, account_id, product, status, source, issued_at)
		VALUES ($1, $2, 'mail', 'active', 'manual', NOW())
	`, "lic-"+accountID, accountID); err != nil {
		t.Fatalf("grant mail licence: %v", err)
	}
	return accountID
}

func TestUsernameAccountsUseMailWithNoEmail(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	recorder := &pauseRecorder{}
	svc.SetPauseNotifier(recorder.notify)
	ctx := context.Background()

	accountID := seedUsernameMailAccount(t, store, "fictional-finch")
	mb, _, err := svc.ActivateMailbox(ctx, accountID, "fictional-finch")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if !mb.Ready {
		t.Fatalf("mailbox = %+v, want ready", mb)
	}
	if _, err := svc.RegisterPublicKey(ctx, accountID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatalf("register key: %v", err)
	}
	if _, err := svc.LookupWKDKey(ctx, "mail.example.test", pgpcheck.WKDHash("fictional-finch")); err != nil {
		t.Fatalf("key directory: %v", err)
	}
	if _, err := svc.LookupDirectoryBySubject(ctx, mb.OIDCSub); err != nil {
		t.Fatalf("directory by subject: %v", err)
	}
	if _, err := svc.LookupDirectoryByRecipient(ctx, mb.PrimaryAddress); err != nil {
		t.Fatalf("directory by recipient: %v", err)
	}

	inbound, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}}},
	})
	if err != nil || inbound.Action == "reject" {
		t.Fatalf("inbound = %+v err=%v, want it accepted", inbound, err)
	}

	claim, err := svc.ClaimCustomDomain(ctx, accountID, "finch.example.test")
	if err != nil {
		t.Fatalf("claim custom domain: %v", err)
	}
	dns.Set("_sesame-verify.finch.example.test", claim.TXTValue)
	if domain, err := svc.VerifyCustomDomain(ctx, accountID, claim.ID); err != nil || domain.Status != maildir.DomainStatusVerified {
		t.Fatalf("verify custom domain = %+v err=%v", domain, err)
	}

	ap, err := svc.CreateAppPassword(ctx, accountID, securityGeneration(t, store, accountID), "Fictional Client")
	if err != nil {
		t.Fatalf("create app password: %v", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, mb.PrimaryAddress, ap.Secret); err != nil {
		t.Fatalf("verify app password: %v", err)
	}
	var usedOnlyADay bool
	if err := store.DB().QueryRowContext(ctx, `SELECT last_used_at = date_trunc('day', last_used_at, 'UTC') FROM sesame_mail_app_passwords WHERE id = $1`, ap.ID).Scan(&usedOnlyADay); err != nil || !usedOnlyADay {
		t.Fatalf("the last use of an app password is stored as a day: %v, %v", usedOnlyADay, err)
	}

	if resp, err := burstHook(svc, mb, 1); err != nil || resp.Action != "reject" || resp.Response == nil || !strings.Contains(resp.Response.Message, "Verify your email") {
		t.Fatalf("unverified Plus submission = %+v err=%v, want verification required", resp, err)
	}
	if result, err := svc.RecordDeliveryFeedback(ctx, maildir.DeliveryFeedback{MailboxID: mb.ID, EventType: maildir.EventComplaint, RecipientCount: 2}); err != nil || !result.OutboundPaused {
		t.Fatalf("complaint pause: %+v %v", result, err)
	}
	if len(recorder.pauses) != 1 || recorder.pauses[0].AccountID != accountID || recorder.pauses[0].Email != "" {
		t.Fatalf("pause statements = %+v, want one with no address", recorder.pauses)
	}
}

func TestAccountsThatAreNotReadyAreRefusedOnEveryMailPath(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	dns := newFakeDNS()
	svc := newTestService(t, store, clock, dns)
	ctx := context.Background()

	pendingID := seedAccount(t, store, "notready-new", false, true)
	if _, _, err := svc.ActivateMailbox(ctx, pendingID, "notready-new"); !errors.Is(err, maildir.ErrEmailUnverified) {
		t.Fatalf("activate for an unverified account = %v, want ErrEmailUnverified", err)
	}

	accountID := seedAccount(t, store, "notready", true, true)
	mb, _, err := openMailbox(t, svc, store, accountID, "notready-box")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := svc.RegisterPublicKey(ctx, accountID, newTestPGPKey(t, clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatalf("register key: %v", err)
	}
	claim, err := svc.ClaimCustomDomain(ctx, accountID, "notready.example.test")
	if err != nil {
		t.Fatalf("claim custom domain: %v", err)
	}
	dns.Set("_sesame-verify.notready.example.test", claim.TXTValue)
	ap, err := svc.CreateAppPassword(ctx, accountID, securityGeneration(t, store, accountID), "Fictional Client")
	if err != nil {
		t.Fatalf("create app password: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NULL, username = NULL WHERE id = $1`, accountID); err != nil {
		t.Fatalf("clear verification: %v", err)
	}

	if _, err := svc.LookupWKDKey(ctx, "mail.example.test", pgpcheck.WKDHash("notready-box")); !errors.Is(err, maildir.ErrNotFound) {
		t.Fatalf("key directory = %v, want ErrNotFound", err)
	}
	if _, err := svc.LookupDirectoryBySubject(ctx, mb.OIDCSub); err == nil {
		t.Fatal("directory by subject answered for an account that is not ready")
	}
	if _, err := svc.LookupDirectoryByRecipient(ctx, mb.PrimaryAddress); err == nil {
		t.Fatal("directory by recipient answered for an account that is not ready")
	}
	inbound, err := svc.EvaluateMTAHook(ctx, maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "RCPT"},
		Envelope: maildir.MTAHookEnvelope{To: []maildir.MTAHookAddress{{Address: mb.PrimaryAddress}}},
	})
	if err != nil || inbound.Response == nil || inbound.Response.Status != 550 {
		t.Fatalf("inbound = %+v err=%v, want 550", inbound, err)
	}
	if resp, err := burstHook(svc, mb, 1); err != nil || resp.Action != "reject" || resp.Response == nil || resp.Response.Status != 550 {
		t.Fatalf("submission = %+v err=%v, want 550", resp, err)
	}
	if _, err := svc.VerifyCustomDomain(ctx, accountID, claim.ID); !errors.Is(err, maildir.ErrEmailUnverified) {
		t.Fatalf("verify custom domain = %v, want ErrEmailUnverified", err)
	}
	if _, err := svc.CreateAppPassword(ctx, accountID, securityGeneration(t, store, accountID), "Second Client"); !errors.Is(err, maildir.ErrEmailUnverified) {
		t.Fatalf("create app password = %v, want ErrEmailUnverified", err)
	}
	if _, err := svc.VerifyAppPassword(ctx, mb.PrimaryAddress, ap.Secret); !errors.Is(err, maildir.ErrAppPasswordInvalid) {
		t.Fatalf("verify app password = %v, want ErrAppPasswordInvalid", err)
	}
	if _, err := svc.ClaimAlias(ctx, accountID, "notready-alias", "mail.example.test"); !errors.Is(err, maildir.ErrEmailUnverified) {
		t.Fatalf("claim alias = %v, want ErrEmailUnverified", err)
	}
}

func countNameClaims(t *testing.T, store *accounts.PostgresStore) int {
	t.Helper()
	var count int
	if err := store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_name_claims`).Scan(&count); err != nil {
		t.Fatalf("count name claims: %v", err)
	}
	return count
}

func mailboxCount(t *testing.T, store *accounts.PostgresStore, accountID string) int {
	t.Helper()
	var count int
	if err := store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_mail_mailboxes WHERE account_id = $1`, accountID).Scan(&count); err != nil {
		t.Fatalf("count mailboxes: %v", err)
	}
	return count
}

func TestAnAccountWithoutAUsernameCannotOpenAMailbox(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()
	claims := testNames(t, store)

	accountID := seedAccount(t, store, "unnamed", true, true)
	before := countNameClaims(t, store)
	for _, requested := range []string{"", "unnamed-box"} {
		if _, _, err := svc.ActivateMailbox(ctx, accountID, requested); !errors.Is(err, maildir.ErrUsernameRequired) {
			t.Fatalf("activate %q without a username = %v, want ErrUsernameRequired", requested, err)
		}
	}
	if count := mailboxCount(t, store, accountID); count != 0 {
		t.Fatalf("mailboxes after the refusal = %d, want 0", count)
	}
	if after := countNameClaims(t, store); after != before {
		t.Fatalf("name claims went from %d to %d", before, after)
	}
	if taken, err := claims.Taken(ctx, "unnamed-box"); err != nil || taken {
		t.Fatalf("unnamed-box taken = %v, %v; want free", taken, err)
	}
}

func TestAMailboxOpensOnlyOnTheAccountsUsername(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()
	claims := testNames(t, store)

	accountID := seedAccount(t, store, "named", true, true)
	if err := chooseTestUsername(store, accountID, "named-owner"); err != nil {
		t.Fatalf("choose a username: %v", err)
	}
	before := countNameClaims(t, store)
	for _, requested := range []string{"someone-else", "not a name"} {
		if _, _, err := svc.ActivateMailbox(ctx, accountID, requested); !errors.Is(err, maildir.ErrMailboxNameMismatch) {
			t.Fatalf("activate %q = %v, want ErrMailboxNameMismatch", requested, err)
		}
	}
	if count := mailboxCount(t, store, accountID); count != 0 {
		t.Fatalf("mailboxes after the refusal = %d, want 0", count)
	}
	if taken, err := claims.Taken(ctx, "someone-else"); err != nil || taken {
		t.Fatalf("someone-else taken = %v, %v; want free", taken, err)
	}
	mb, created, err := svc.ActivateMailbox(ctx, accountID, "")
	if err != nil || !created || mb.PrimaryAddress != "named-owner@mail.example.test" {
		t.Fatalf("activate with no name = %+v created=%v err=%v", mb, created, err)
	}
	if after := countNameClaims(t, store); after != before {
		t.Fatalf("name claims went from %d to %d", before, after)
	}

	matching := seedAccount(t, store, "matching", true, true)
	if err := chooseTestUsername(store, matching, "named-match"); err != nil {
		t.Fatalf("choose a username: %v", err)
	}
	if mb, created, err := svc.ActivateMailbox(ctx, matching, " Named-Match "); err != nil || !created || mb.PrimaryAddress != "named-match@mail.example.test" {
		t.Fatalf("activate with the username = %+v created=%v err=%v", mb, created, err)
	}
}

func TestAnOlderAccountWithAMailboxButNoUsernameKeepsIt(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, newFakeDNS())
	ctx := context.Background()

	accountID := seedAccount(t, store, "older", true, true)
	opened, _, err := openMailbox(t, svc, store, accountID, "older-box")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET username = NULL WHERE id = $1`, accountID); err != nil {
		t.Fatalf("drop the username: %v", err)
	}
	mb, created, err := svc.ActivateMailbox(ctx, accountID, "")
	if err != nil || created || mb.ID != opened.ID || mb.PrimaryAddress != "older-box@mail.example.test" {
		t.Fatalf("activate for an older account = %+v created=%v err=%v, want its mailbox", mb, created, err)
	}
}

func TestAnAppPasswordIsRefusedWhenTheAccountChangedMeanwhile(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	svc := newTestService(t, store, &fakeClock{now: time.Now().UTC()}, newFakeDNS())
	ctx := context.Background()
	accountID := seedAccount(t, store, "apchanged", true, true)
	if _, _, err := openMailbox(t, svc, store, accountID, "apchanged"); err != nil {
		t.Fatalf("open mailbox: %v", err)
	}
	confirmed := securityGeneration(t, store, accountID)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, accountID); err != nil {
		t.Fatalf("change account: %v", err)
	}
	if _, err := svc.CreateAppPassword(ctx, accountID, confirmed, "Fictional Client"); !errors.Is(err, maildir.ErrAccountChanged) {
		t.Fatalf("create app password = %v, want ErrAccountChanged", err)
	}
	if left, err := svc.ListAppPasswords(ctx, accountID); err != nil || len(left) != 0 {
		t.Fatalf("app passwords = %v err=%v", left, err)
	}
}

func TestOnlyAnInvitedAccountOpensAMailbox(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	svc := newTestService(t, store, &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}, newFakeDNS())
	ctx := context.Background()
	setInvited := func(accountID string, invited bool) {
		if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET mail_invited = $2 WHERE id = $1`, accountID, invited); err != nil {
			t.Fatal(err)
		}
	}

	stranger := seedUsernameMailAccount(t, store, "fictional-stranger")
	setInvited(stranger, false)
	if _, _, err := svc.ActivateMailbox(ctx, stranger, "fictional-stranger"); !errors.Is(err, maildir.ErrInvitationRequired) {
		t.Fatalf("activation without an invitation = %v", err)
	}
	if _, err := svc.GetMailbox(ctx, stranger); !errors.Is(err, maildir.ErrInvitationRequired) {
		t.Fatalf("mailbox without an invitation = %v", err)
	}
	var mailboxes int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_mailboxes WHERE account_id = $1`, stranger).Scan(&mailboxes); err != nil || mailboxes != 0 {
		t.Fatalf("the refused account has %d mailboxes, %v", mailboxes, err)
	}

	owner := seedUsernameMailAccount(t, store, "fictional-owner")
	if _, _, err := svc.ActivateMailbox(ctx, owner, "fictional-owner"); err != nil {
		t.Fatalf("activation with an invitation: %v", err)
	}
	setInvited(owner, false)
	if mb, err := svc.GetMailbox(ctx, owner); err != nil || !mb.Ready {
		t.Fatalf("an existing mailbox = %+v, %v", mb, err)
	}
}
