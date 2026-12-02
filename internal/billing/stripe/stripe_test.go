package stripe

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/billing"
)

const (
	testSecretKey     = "sk_test_fictionalCanaryKey0000000000"
	testWebhookSecret = "whsec_fictionalCanaryWebhookSecret00"
)

func testEnvironment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func fullEnvironment(key, live string) map[string]string {
	return map[string]string{
		"SESAME_STRIPE_SECRET_KEY":     key,
		"SESAME_STRIPE_WEBHOOK_SECRET": testWebhookSecret,
		"SESAME_STRIPE_PRICE_MONTHLY":  "price_fictionalMonthly",
		"SESAME_STRIPE_PRICE_YEARLY":   "price_fictionalYearly",
		"SESAME_BILLING_LIVE":          live,
	}
}

func TestBillingIsOffWithoutASecretKey(t *testing.T) {
	config, enabled, err := ConfigFromEnvironment(testEnvironment(map[string]string{}), "https://account.example.invalid")
	if err != nil || enabled || config.SecretKey != "" {
		t.Fatalf("no key = %+v %v %v", config, enabled, err)
	}
	partial := fullEnvironment("", "")
	if _, _, err := ConfigFromEnvironment(testEnvironment(partial), "https://account.example.invalid"); err == nil {
		t.Fatalf("billing settings without a key were accepted")
	}
}

func TestTheLiveKeyGuardInAllFourCombinations(t *testing.T) {
	cases := []struct {
		key, live string
		ok        bool
		liveMode  bool
	}{
		{"sk_test_fictional1", "", true, false},
		{"rk_test_fictional1", "", true, false},
		{"sk_test_fictional1", LivePhrase, false, false},
		{"sk_live_fictional1", "", false, true},
		{"rk_live_fictional1", "yes", false, true},
		{"sk_live_fictional1", LivePhrase, true, true},
		{"rk_live_fictional1", LivePhrase, true, true},
		{"pk_test_fictional1", "", false, false},
		{"sk_fictional1", "", false, false},
		{"whsec_fictional1", LivePhrase, false, false},
	}
	for _, tc := range cases {
		config, enabled, err := ConfigFromEnvironment(testEnvironment(fullEnvironment(tc.key, tc.live)), "https://account.example.invalid")
		if tc.ok != (err == nil) {
			t.Fatalf("key %s with live %q: err = %v, want ok=%v", tc.key[:8], tc.live, err, tc.ok)
		}
		if err != nil {
			if strings.Contains(err.Error(), tc.key) {
				t.Fatalf("the refusal repeats the key: %v", err)
			}
			continue
		}
		if !enabled || config.Live != tc.liveMode || config.APIBase != DefaultAPIBase {
			t.Fatalf("key %s: %+v", tc.key[:8], config)
		}
	}
	for _, name := range []string{"SESAME_STRIPE_WEBHOOK_SECRET", "SESAME_STRIPE_PRICE_MONTHLY", "SESAME_STRIPE_PRICE_YEARLY"} {
		environment := fullEnvironment("sk_test_fictional1", "")
		environment[name] = ""
		if _, _, err := ConfigFromEnvironment(testEnvironment(environment), "https://account.example.invalid"); err == nil {
			t.Fatalf("a configuration without %s was accepted", name)
		}
	}
	environment := fullEnvironment("sk_test_fictional1", "")
	environment["SESAME_STRIPE_WEBHOOK_SECRET"] = "not-a-webhook-secret"
	if _, _, err := ConfigFromEnvironment(testEnvironment(environment), "https://account.example.invalid"); err == nil {
		t.Fatalf("a webhook secret without the whsec_ prefix was accepted")
	}
}

func TestStartingTheConfigurationNeverLogsTheKeyOrTheSecret(t *testing.T) {
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, live := range []string{"", LivePhrase} {
		config, _, err := ConfigFromEnvironment(testEnvironment(fullEnvironment(testSecretKey, live)), "https://account.example.invalid")
		if err != nil {
			slog.Error("Sesame API configuration is invalid", "error", err)
			continue
		}
		client, err := New(config, nil)
		if err != nil {
			t.Fatal(err)
		}
		slog.Info("Sesame billing is on", "summary", client.Summary())
	}
	if strings.Contains(captured.String(), testSecretKey) || strings.Contains(captured.String(), testWebhookSecret) || strings.Contains(captured.String(), "fictionalCanary") {
		t.Fatalf("the log holds a secret: %s", captured.String())
	}
	if !strings.Contains(captured.String(), "test") {
		t.Fatalf("the summary does not name the mode: %s", captured.String())
	}
}

func signature(secret string, at time.Time, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", at.Unix(), body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookSignatures(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"id":"evt_fictional","type":"invoice.paid","livemode":false,"data":{"object":{"id":"in_fictional","object":"invoice"}}}`)
	good := signature(testWebhookSecret, now, body)
	cases := []struct {
		name   string
		header string
		body   []byte
		ok     bool
	}{
		{"valid", fmt.Sprintf("t=%d,v1=%s", now.Unix(), good), body, true},
		{"wrong secret", fmt.Sprintf("t=%d,v1=%s", now.Unix(), signature("whsec_other", now, body)), body, false},
		{"missing header", "", body, false},
		{"old timestamp", fmt.Sprintf("t=%d,v1=%s", now.Add(-301*time.Second).Unix(), signature(testWebhookSecret, now.Add(-301*time.Second), body)), body, false},
		{"future timestamp", fmt.Sprintf("t=%d,v1=%s", now.Add(301*time.Second).Unix(), signature(testWebhookSecret, now.Add(301*time.Second), body)), body, false},
		{"edge of the tolerance", fmt.Sprintf("t=%d,v1=%s", now.Add(-300*time.Second).Unix(), signature(testWebhookSecret, now.Add(-300*time.Second), body)), body, true},
		{"second v1 is right", fmt.Sprintf("t=%d,v1=%s,v1=%s", now.Unix(), strings.Repeat("0", 64), good), body, true},
		{"other entries are ignored", fmt.Sprintf("t=%d,v0=%s,v1=%s,x=1", now.Unix(), good, good), body, true},
		{"body changed by one byte", fmt.Sprintf("t=%d,v1=%s", now.Unix(), good), append(bytes.Clone(body[:len(body)-1]), ' '), false},
		{"v0 only", fmt.Sprintf("t=%d,v0=%s", now.Unix(), good), body, false},
		{"no timestamp", "v1=" + good, body, false},
		{"two timestamps", fmt.Sprintf("t=%d,t=%d,v1=%s", now.Unix(), now.Unix(), good), body, false},
		{"not hex", fmt.Sprintf("t=%d,v1=%s", now.Unix(), strings.Repeat("z", 64)), body, false},
	}
	for _, tc := range cases {
		err := VerifySignature(tc.header, tc.body, testWebhookSecret, now)
		if tc.ok != (err == nil) {
			t.Fatalf("%s: err = %v", tc.name, err)
		}
		if err != nil && !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("%s: the error tells more than that the signature failed: %v", tc.name, err)
		}
	}
}

func TestParseEventReadsOnlyIdentifiers(t *testing.T) {
	event, err := ParseEvent([]byte(`{"id":"evt_fictional","type":"customer.subscription.updated","livemode":true,"data":{"object":{"id":"sub_fictional","object":"subscription","status":"active","metadata":{"sesame_account":"someone"}}}}`))
	if err != nil || event.ID != "evt_fictional" || event.Type != "customer.subscription.updated" || !event.Livemode || event.ObjectID != "sub_fictional" || event.ObjectKind != "subscription" {
		t.Fatalf("event = %+v %v", event, err)
	}
	for _, bad := range []string{`{}`, `[]`, `{"id":"evt/../x","type":"invoice.paid","data":{"object":{"id":"in_1","object":"invoice"}}}`, `{"id":"evt_1","type":"invoice.paid","data":{"object":{"id":"in_1?x=1","object":"invoice"}}}`, `not json`} {
		if _, err := ParseEvent([]byte(bad)); err == nil {
			t.Fatalf("%s was parsed", bad)
		}
	}
}

type recordedRequest struct {
	method, path string
	form         url.Values
	header       http.Header
}

func fakeStripe(t *testing.T, respond func(recordedRequest) (int, string)) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var requests []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)
		form, _ := url.ParseQuery(string(raw))
		if request.Method == http.MethodGet {
			form = request.URL.Query()
		}
		recorded := recordedRequest{method: request.Method, path: request.URL.Path, form: form, header: request.Header.Clone()}
		requests = append(requests, recorded)
		status, body := respond(recorded)
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(status)
		_, _ = io.WriteString(response, body)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func testClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()
	config, _, err := ConfigFromEnvironment(testEnvironment(fullEnvironment(testSecretKey, "")), "https://account.example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	config.APIBase = server.URL
	client, err := New(config, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCheckoutSellsOnlyTheYearlyPriceWithABillingAddressAndNoForbiddenParameter(t *testing.T) {
	server, requests := fakeStripe(t, func(recordedRequest) (int, string) {
		return 200, `{"id":"cs_test_fictional","object":"checkout.session","url":"https://checkout.stripe.com/c/pay/cs_test_fictional"}`
	})
	client := testClient(t, server)
	_, link, err := client.CreateCheckoutSession(context.Background(), "acct-fictional", IntervalYearly, "", 0)
	if err != nil || link != "https://checkout.stripe.com/c/pay/cs_test_fictional" {
		t.Fatalf("checkout = %q %v", link, err)
	}
	if _, _, err := client.CreateCheckoutSession(context.Background(), "acct-fictional", IntervalYearly, "cus_fictional", 0); err != nil {
		t.Fatal(err)
	}
	for _, interval := range []string{IntervalMonthly, "weekly", ""} {
		if _, _, err := client.CreateCheckoutSession(context.Background(), "acct-fictional", interval, "", 0); !errors.Is(err, ErrIntervalNotOffered) {
			t.Fatalf("the interval %q = %v", interval, err)
		}
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d", len(*requests))
	}
	first, second := (*requests)[0], (*requests)[1]
	want := map[string]string{
		"mode": "subscription", "billing_address_collection": "required", "payment_method_types[0]": "card",
		"line_items[0][price]": "price_fictionalYearly", "line_items[0][quantity]": "1",
		"client_reference_id": "acct-fictional", "subscription_data[metadata][sesame_account]": "acct-fictional",
		"success_url": "https://account.example.invalid/account/billing?checkout=complete", "cancel_url": "https://account.example.invalid/account/billing",
	}
	if first.method != http.MethodPost || first.path != "/v1/checkout/sessions" {
		t.Fatalf("checkout went to %s %s", first.method, first.path)
	}
	for name, value := range want {
		if first.form.Get(name) != value {
			t.Fatalf("%s = %q, want %q", name, first.form.Get(name), value)
		}
	}
	if len(first.form) != len(want) {
		t.Fatalf("the checkout sent extra parameters: %v", first.form)
	}
	for name := range first.form {
		for _, forbidden := range []string{"managed_payments", "automatic_tax", "tax_id_collection", "customer_email", "customer_update", "invoice_creation", "payment_intent_data", "shipping", "consent_collection"} {
			if strings.HasPrefix(name, forbidden) {
				t.Fatalf("the checkout sent the forbidden parameter %s", name)
			}
		}
	}
	if second.form.Get("customer") != "cus_fictional" || second.form.Get("line_items[0][price]") != "price_fictionalYearly" {
		t.Fatalf("the second checkout = %v", second.form)
	}
	for _, request := range *requests {
		if request.header.Get("Stripe-Version") != APIVersion || request.header.Get("Idempotency-Key") == "" || request.header.Get("Authorization") != "Bearer "+testSecretKey {
			t.Fatalf("headers = %v", request.header)
		}
	}
	if first.header.Get("Idempotency-Key") == second.header.Get("Idempotency-Key") {
		t.Fatalf("two checkouts shared an idempotency key")
	}
}

func TestReturnedLinksMustBeHTTPSOnAStripeHost(t *testing.T) {
	for link, ok := range map[string]bool{
		"https://checkout.stripe.com/c/pay/cs_1": true,
		"https://billing.stripe.com/p/session/1": true,
		"https://stripe.com/x":                   true,
		"http://checkout.stripe.com/c/pay/cs_1":  false,
		"https://checkout.stripe.com.evil.test/": false,
		"https://evilstripe.com/":                false,
		"https://user@checkout.stripe.com/":      false,
		"javascript:alert(1)":                    false,
		"":                                       false,
	} {
		server, _ := fakeStripe(t, func(recordedRequest) (int, string) {
			return 200, fmt.Sprintf(`{"id":"bps_1","url":%q}`, link)
		})
		got, err := testClient(t, server).CreatePortalSession(context.Background(), "cus_fictional")
		if ok != (err == nil) || (ok && got != link) {
			t.Fatalf("%q: %q %v", link, got, err)
		}
	}
}

func TestFetchingASubscriptionReadsTheItemPeriodAndRefusesTheWrongMode(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/subscriptions/sub_ok":
			return 200, `{"id":"sub_ok","object":"subscription","status":"active","livemode":false,"customer":"cus_1","cancel_at_period_end":true,"latest_invoice":"in_1","metadata":{"sesame_account":"acct-1"},"items":{"data":[{"current_period_end":1800000000,"price":{"id":"price_fictionalMonthly"}}]}}`
		case "/v1/subscriptions/sub_live":
			return 200, `{"id":"sub_live","object":"subscription","status":"active","livemode":true,"items":{"data":[]}}`
		case "/v1/subscriptions/sub_gone":
			return 404, `{"error":{"code":"resource_missing","type":"invalid_request_error"}}`
		}
		return 500, `{"error":{"type":"api_error"}}`
	})
	client := testClient(t, server)
	got, err := client.FetchSubscription(context.Background(), "sub_ok")
	want := billing.SubscriptionView{SubscriptionID: "sub_ok", CustomerID: "cus_1", AccountID: "acct-1", Status: "active", PriceID: "price_fictionalMonthly", CurrentPeriodEnd: time.Unix(1_800_000_000, 0).UTC(), CancelAtPeriodEnd: true, LatestInvoiceID: "in_1"}
	if err != nil || got != want {
		t.Fatalf("subscription = %+v %v", got, err)
	}
	if _, err := client.FetchSubscription(context.Background(), "sub_live"); err == nil {
		t.Fatalf("a live mode object was accepted by a test mode server")
	}
	if _, err := client.FetchSubscription(context.Background(), "sub_gone"); !errors.Is(err, billing.ErrSubscriptionGone) {
		t.Fatalf("a missing subscription = %v", err)
	}
	if _, err := client.FetchSubscription(context.Background(), "sub_broken"); err == nil {
		t.Fatalf("a provider error was accepted")
	}
	if _, err := client.FetchSubscription(context.Background(), "../v1/customers"); err == nil {
		t.Fatalf("a path was accepted as an id")
	}
	if (*requests)[0].method != http.MethodGet || (*requests)[0].header.Get("Idempotency-Key") != "" {
		t.Fatalf("a read was sent as %s with an idempotency key", (*requests)[0].method)
	}
}

func TestTheCheckoutIdempotencyKeyIsStableForAnAccountIntervalAndDay(t *testing.T) {
	server, requests := fakeStripe(t, func(recordedRequest) (int, string) {
		return 200, `{"id":"cs_test_1","url":"https://checkout.stripe.com/c/pay/cs_test_1"}`
	})
	client := testClient(t, server)
	day := time.Date(2026, 11, 21, 23, 0, 0, 0, time.UTC)
	client.now = func() time.Time { return day }
	for _, call := range []struct{ account, interval string }{{"acct-a", IntervalYearly}, {"acct-a", IntervalYearly}, {"acct-b", IntervalYearly}} {
		if _, _, err := client.CreateCheckoutSession(context.Background(), call.account, call.interval, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	client.now = func() time.Time { return day.Add(2 * time.Hour) }
	if _, _, err := client.CreateCheckoutSession(context.Background(), "acct-a", IntervalYearly, "", 0); err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, request := range *requests {
		keys = append(keys, request.header.Get("Idempotency-Key"))
	}
	if len(keys) != 4 || keys[0] != keys[1] || keys[0] == keys[2] || keys[0] == keys[3] {
		t.Fatalf("idempotency keys = %v", keys)
	}
	for _, key := range keys {
		if strings.Contains(key, "acct-") {
			t.Fatalf("the idempotency key names the account: %s", key)
		}
	}
}

func TestThePortalOriginIsComparedByExactHost(t *testing.T) {
	for origin, ok := range map[string]bool{
		"https://account.example.invalid": true,
		"http://localhost:4175":           true,
		"http://127.0.0.1:4175":           true,
		"http://[::1]:4175":               true,
		"http://localhost.example":        false,
		"http://127.0.0.1.example":        false,
		"http://account.example.invalid":  false,
		"https://user@account.example":    false,
		"ftp://account.example.invalid":   false,
		"":                                false,
	} {
		_, _, err := ConfigFromEnvironment(testEnvironment(fullEnvironment("sk_test_fictional1", "")), origin)
		if ok != (err == nil) {
			t.Fatalf("origin %q: %v", origin, err)
		}
	}
	if _, _, err := ConfigFromEnvironment(testEnvironment(fullEnvironment("sk_live_fictional1", LivePhrase)), "http://localhost:4175"); err == nil {
		t.Fatalf("a live key was accepted with a plain HTTP portal")
	}
}

func TestASignedEventWithNoObjectIdIsIgnored(t *testing.T) {
	event, err := ParseEvent([]byte(`{"id":"evt_fictional","type":"invoice.paid","livemode":false,"data":{"object":{"object":"invoice"}}}`))
	if err != nil || event.ObjectID != "" {
		t.Fatalf("an event with no object id = %+v %v", event, err)
	}
	server, requests := fakeStripe(t, func(recordedRequest) (int, string) { return 500, `{}` })
	resolved, err := testClient(t, server).ResolveEvent(context.Background(), event)
	if err != nil || resolved.SubscriptionID != "" || len(*requests) != 0 {
		t.Fatalf("resolving it = %+v %v, requests %d", resolved, err, len(*requests))
	}
}

func TestOnlyAFullRefundOrAWithdrawingDisputeIsAReversal(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/charges/ch_full":
			return 200, `{"id":"ch_full","livemode":false,"payment_intent":"pi_1","refunded":true,"amount_refunded":100}`
		case "/v1/charges/ch_partial":
			return 200, `{"id":"ch_partial","livemode":false,"payment_intent":"pi_1","refunded":false,"amount_refunded":40}`
		case "/v1/refunds/re_full":
			return 200, `{"id":"re_full","livemode":false,"charge":"ch_full","status":"succeeded"}`
		case "/v1/refunds/re_partial":
			return 200, `{"id":"re_partial","livemode":false,"charge":"ch_partial","status":"succeeded"}`
		case "/v1/disputes/dp_withdrawn":
			return 200, `{"id":"dp_withdrawn","livemode":false,"payment_intent":"pi_1","status":"needs_response"}`
		case "/v1/disputes/dp_review":
			return 200, `{"id":"dp_review","livemode":false,"payment_intent":"pi_1","status":"under_review"}`
		case "/v1/disputes/dp_lost":
			return 200, `{"id":"dp_lost","livemode":false,"payment_intent":"pi_1","status":"lost"}`
		case "/v1/disputes/dp_won":
			return 200, `{"id":"dp_won","livemode":false,"payment_intent":"pi_1","status":"won"}`
		case "/v1/disputes/dp_inquiry":
			return 200, `{"id":"dp_inquiry","livemode":false,"payment_intent":"pi_1","status":"warning_needs_response"}`
		case "/v1/invoice_payments":
			return 200, `{"data":[{"invoice":"in_old"}]}`
		case "/v1/invoices/in_old":
			return 200, `{"id":"in_old","livemode":false,"parent":{"subscription_details":{"subscription":"sub_1"}}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	for _, tc := range []struct {
		eventType, kind, id string
		dispute             bool
		refundedInvoice     string
	}{
		{"charge.refunded", "charge", "ch_full", false, "in_old"},
		{"charge.refunded", "charge", "ch_partial", false, ""},
		{"refund.created", "refund", "re_full", false, "in_old"},
		{"charge.refund.updated", "refund", "re_partial", false, ""},
		{"charge.dispute.created", "dispute", "dp_withdrawn", true, ""},
		{"charge.dispute.funds_withdrawn", "dispute", "dp_withdrawn", true, ""},
		{"charge.dispute.updated", "dispute", "dp_review", true, ""},
		{"charge.dispute.closed", "dispute", "dp_lost", true, ""},
		{"charge.dispute.created", "dispute", "dp_won", false, ""},
		{"charge.dispute.closed", "dispute", "dp_won", false, ""},
		{"charge.dispute.funds_reinstated", "dispute", "dp_won", false, ""},
		{"charge.dispute.created", "dispute", "dp_inquiry", false, ""},
	} {
		resolved, err := client.ResolveEvent(context.Background(), WebhookEvent{ID: "evt_1", Type: tc.eventType, ObjectID: tc.id, ObjectKind: tc.kind})
		if err != nil || resolved.SubscriptionID != "sub_1" || resolved.Reversal != tc.dispute || resolved.RefundedInvoiceID != tc.refundedInvoice {
			t.Fatalf("%s %s = %+v %v, want dispute %v and refunded invoice %q", tc.eventType, tc.id, resolved, err, tc.dispute, tc.refundedInvoice)
		}
	}
}

func TestRefundingAndExpiringCallStripeOnce(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch {
		case request.path == "/v1/subscriptions/sub_1":
			return 200, `{"id":"sub_1","livemode":false,"status":"canceled","latest_invoice":"in_1","items":{"data":[]}}`
		case request.path == "/v1/invoice_payments":
			return 200, `{"data":[{"invoice":"in_1","status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_1"}}]}`
		case request.path == "/v1/refunds":
			return 200, `{"id":"re_1","status":"succeeded"}`
		case request.path == "/v1/checkout/sessions/cs_1/expire":
			return 200, `{"id":"cs_1","status":"expired"}`
		case request.path == "/v1/checkout/sessions/cs_done/expire":
			return 400, `{"error":{"code":"checkout_session_completed"}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	if err := client.RefundLatestPayment(context.Background(), "sub_1"); err != nil {
		t.Fatal(err)
	}
	refund := (*requests)[len(*requests)-1]
	if refund.method != http.MethodPost || refund.path != "/v1/refunds" || refund.form.Get("payment_intent") != "pi_1" || refund.header.Get("Idempotency-Key") != "sesame-refund-in_1" {
		t.Fatalf("refund request = %+v", refund)
	}
	if err := client.ExpireCheckoutSession(context.Background(), "cs_1"); err != nil {
		t.Fatal(err)
	}
	if err := client.ExpireCheckoutSession(context.Background(), "cs_done"); err != nil {
		t.Fatalf("expiring a session that already ended = %v", err)
	}
}

func TestRenewalsPaidAfterTheDeletionAreRefundedEachOnce(t *testing.T) {
	since := time.Unix(1_800_000_000, 0)
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch {
		case request.path == "/v1/invoices":
			return 200, `{"data":[
				{"id":"in_before","livemode":false,"status":"paid","status_transitions":{"paid_at":1799999000},"parent":{"subscription_details":{"subscription":"sub_1"}}},
				{"id":"in_after","livemode":false,"status":"paid","status_transitions":{"paid_at":1800000500},"parent":{"subscription_details":{"subscription":"sub_1"}}},
				{"id":"in_later","livemode":false,"status":"paid","status_transitions":{"paid_at":1800090000},"parent":{"subscription_details":{"subscription":"sub_1"}}}
			]}`
		case request.path == "/v1/invoice_payments":
			invoice := request.form.Get("invoice")
			return 200, `{"data":[{"invoice":"` + invoice + `","status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_` + invoice + `"}}]}`
		case request.path == "/v1/refunds":
			return 200, `{"id":"re_1"}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	if err := client.RefundInvoicesPaidSince(context.Background(), "sub_1", since); err != nil {
		t.Fatal(err)
	}
	var refunded []string
	for _, request := range *requests {
		if request.path == "/v1/invoices" && (request.form.Get("subscription") != "sub_1" || request.form.Get("status") != "paid") {
			t.Fatalf("the invoice list asked for %v", request.form)
		}
		if request.path == "/v1/refunds" {
			refunded = append(refunded, request.form.Get("payment_intent")+" "+request.header.Get("Idempotency-Key"))
		}
	}
	if strings.Join(refunded, ",") != "pi_in_after sesame-refund-in_after,pi_in_later sesame-refund-in_later" {
		t.Fatalf("refunds = %v", refunded)
	}
}

func TestRenewalRefundsPageAndSkipInvoicesOfOtherSubscriptions(t *testing.T) {
	since := time.Unix(1_800_000_000, 0)
	invoice := func(id, subscription string) string {
		return `{"id":"` + id + `","livemode":false,"status":"paid","status_transitions":{"paid_at":1800000500},"parent":{"subscription_details":{"subscription":"` + subscription + `"}}}`
	}
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch {
		case request.path == "/v1/invoices" && request.form.Get("starting_after") == "":
			return 200, `{"has_more":true,"data":[` + invoice("in_page_one", "sub_1") + `,` + invoice("in_foreign", "sub_other") + `]}`
		case request.path == "/v1/invoices" && request.form.Get("starting_after") == "in_foreign":
			return 200, `{"has_more":false,"data":[` + invoice("in_page_two", "sub_1") + `]}`
		case request.path == "/v1/invoice_payments":
			id := request.form.Get("invoice")
			return 200, `{"data":[{"invoice":"` + id + `","status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_` + id + `"}}]}`
		case request.path == "/v1/refunds":
			return 200, `{"id":"re_1"}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	if err := testClient(t, server).RefundInvoicesPaidSince(context.Background(), "sub_1", since); err != nil {
		t.Fatal(err)
	}
	var refunded []string
	for _, request := range *requests {
		if request.path == "/v1/refunds" {
			refunded = append(refunded, request.form.Get("payment_intent"))
		}
	}
	if strings.Join(refunded, ",") != "pi_in_page_one,pi_in_page_two" {
		t.Fatalf("refunds = %v, want both pages and nothing of another subscription", refunded)
	}
}

func TestRenewalRefundsStopAfterTheirPageLimitAndSaySo(t *testing.T) {
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	pages := 0
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		if request.path == "/v1/invoices" {
			pages++
			return 200, fmt.Sprintf(`{"has_more":true,"data":[{"id":"in_p%d","livemode":false,"status":"paid","status_transitions":{"paid_at":1},"parent":{"subscription_details":{"subscription":"sub_1"}}}]}`, pages)
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	if err := testClient(t, server).RefundInvoicesPaidSince(context.Background(), "sub_1", time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	if pages != maxInvoicePages {
		t.Fatalf("read %d pages, want the limit of %d", pages, maxInvoicePages)
	}
	if !strings.Contains(captured.String(), "older invoices") || strings.Contains(captured.String(), "later invoices") || !strings.Contains(captured.String(), "count=") || strings.Contains(captured.String(), "sub_1") {
		t.Fatalf("the stop was not logged with a count and without ids: %s", captured.String())
	}
}

func TestListingSubscriptionsPagesAndReadsTheAccountField(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		if request.path != "/v1/subscriptions" {
			return 404, `{"error":{"code":"resource_missing"}}`
		}
		if request.form.Get("starting_after") == "" {
			return 200, `{"has_more":true,"data":[{"id":"sub_a","livemode":false,"status":"active","metadata":{"sesame_account":"acct-a"}},{"id":"sub_b","livemode":false,"status":"past_due","metadata":{}}]}`
		}
		return 200, `{"has_more":false,"data":[{"id":"sub_c","livemode":false,"status":"trialing","metadata":{"sesame_account":"acct-c"}}]}`
	})
	client := testClient(t, server)
	first, next, err := client.ListSubscriptions(context.Background(), "active", "")
	if err != nil || next != "sub_b" || len(first) != 2 || first[0] != (billing.ListedSubscription{ID: "sub_a", AccountID: "acct-a", Status: "active"}) || first[1].AccountID != "" {
		t.Fatalf("first page = %+v %q %v", first, next, err)
	}
	second, next, err := client.ListSubscriptions(context.Background(), "active", next)
	if err != nil || next != "" || len(second) != 1 || second[0].ID != "sub_c" {
		t.Fatalf("second page = %+v %q %v", second, next, err)
	}
	if (*requests)[0].form.Get("status") != "active" || (*requests)[0].form.Get("limit") != "100" || (*requests)[1].form.Get("starting_after") != "sub_b" {
		t.Fatalf("list queries = %v %v", (*requests)[0].form, (*requests)[1].form)
	}
}

func TestListingSubscriptionsRefusesObjectsFromTheOtherMode(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		return 200, `{"has_more":false,"data":[{"id":"sub_live","livemode":true,"status":"active","metadata":{"sesame_account":"acct-a"}}]}`
	})
	if listed, _, err := testClient(t, server).ListSubscriptions(context.Background(), "active", ""); err == nil {
		t.Fatalf("a live subscription was listed by a test mode server: %+v", listed)
	}
	if _, _, err := testClient(t, server).ListSubscriptions(context.Background(), "all", ""); err == nil {
		t.Fatalf("a status that is not live was listed")
	}
}

func TestRetiredPricesAreReadAndMustBePrices(t *testing.T) {
	environment := fullEnvironment("sk_test_fictional1", "")
	environment["SESAME_STRIPE_RETIRED_PRICES"] = "price_oldMonthly, price_oldYearly"
	config, _, err := ConfigFromEnvironment(testEnvironment(environment), "https://account.example.invalid")
	if err != nil || strings.Join(config.RetiredPrices, ",") != "price_oldMonthly,price_oldYearly" {
		t.Fatalf("retired prices = %v %v", config.RetiredPrices, err)
	}
	for _, bad := range []string{"not_a_price", "price_fictionalMonthly"} {
		environment["SESAME_STRIPE_RETIRED_PRICES"] = bad
		if _, _, err := ConfigFromEnvironment(testEnvironment(environment), "https://account.example.invalid"); err == nil {
			t.Fatalf("retired prices %q were accepted", bad)
		}
	}
}

func TestTheCheckoutKeyChangesWithThePriceAndTheGeneration(t *testing.T) {
	day := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	base := checkoutKey("acct-a", IntervalMonthly, "", "price_a", 0, day)
	if again := checkoutKey("acct-a", IntervalMonthly, "", "price_a", 0, day.Add(time.Hour)); again != base {
		t.Fatalf("the same checkout on the same day got another key")
	}
	if checkoutKey("acct-a", IntervalMonthly, "", "price_b", 0, day) == base {
		t.Fatalf("a price change kept the key, so Stripe would refuse the new parameters")
	}
	if checkoutKey("acct-a", IntervalMonthly, "", "price_a", 1, day) == base {
		t.Fatalf("a new checkout after the last one ended kept the key, so Stripe would replay the old session")
	}
}

func TestTheCheckoutKeyChangesWithTheRequestFormat(t *testing.T) {
	day := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	earlier := sha256.Sum256([]byte("acct-a" + "\x00" + IntervalYearly + "\x00" + "" + "\x00" + "price_a" + "\x00" + "0" + "\x00" + day.Format("2006-01-02")))
	if checkoutKey("acct-a", IntervalYearly, "", "price_a", 0, day) == "sesame-checkout-"+hex.EncodeToString(earlier[:]) {
		t.Fatalf("a checkout in the new request format reused the key of the earlier format, so Stripe would refuse a same-day retry after a deploy")
	}
}

func TestACheckoutForACustomerStripeDeletedSaysSo(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		if request.form.Get("customer") != "" {
			return 400, `{"error":{"code":"resource_missing","param":"customer","type":"invalid_request_error"}}`
		}
		return 200, `{"id":"cs_test_1","url":"https://checkout.stripe.com/c/pay/cs_test_1"}`
	})
	client := testClient(t, server)
	if _, _, err := client.CreateCheckoutSession(context.Background(), "acct-a", IntervalYearly, "cus_deleted", 0); !errors.Is(err, billing.ErrCustomerGone) {
		t.Fatalf("a deleted customer = %v, want ErrCustomerGone", err)
	}
	if _, _, err := client.CreateCheckoutSession(context.Background(), "acct-a", IntervalYearly, "", 0); err != nil {
		t.Fatalf("a checkout without the customer = %v", err)
	}
}

func TestTheCheckoutSessionBehindASubscriptionIsLookedUp(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		if request.path != "/v1/checkout/sessions" {
			return 404, `{"error":{"code":"resource_missing"}}`
		}
		if request.form.Get("subscription") == "sub_none" {
			return 200, `{"data":[]}`
		}
		return 200, `{"data":[{"id":"cs_behind","livemode":false}]}`
	})
	client := testClient(t, server)
	if session, err := client.CheckoutSessionOf(context.Background(), "sub_1"); err != nil || session != "cs_behind" {
		t.Fatalf("session = %q %v", session, err)
	}
	if session, err := client.CheckoutSessionOf(context.Background(), "sub_none"); err != nil || session != "" {
		t.Fatalf("no session = %q %v", session, err)
	}
	if (*requests)[0].method != http.MethodGet || (*requests)[0].form.Get("subscription") != "sub_1" {
		t.Fatalf("lookup = %+v", (*requests)[0])
	}
}

func TestASubscriptionWithoutTheAccountFieldParsesWithNoAccount(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		return 200, `{"id":"sub_nofield","object":"subscription","status":"active","livemode":false,"customer":"cus_1","metadata":{"other_product":"x"},"items":{"data":[{"current_period_end":1800000000,"price":{"id":"price_fictionalMonthly"}}]}}`
	})
	view, err := testClient(t, server).FetchSubscription(context.Background(), "sub_nofield")
	if err != nil || view.AccountID != "" || view.Status != "active" {
		t.Fatalf("a subscription without the field = %+v %v", view, err)
	}
}

func TestOnlyAMissingCustomerIsReportedAsAMissingCustomer(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		return 400, `{"error":{"code":"resource_missing","param":"line_items[0][price]","type":"invalid_request_error"}}`
	})
	_, _, err := testClient(t, server).CreateCheckoutSession(context.Background(), "acct-a", IntervalYearly, "cus_still_here", 0)
	var apiErr *APIError
	if err == nil || errors.Is(err, billing.ErrCustomerGone) || !errors.As(err, &apiErr) || apiErr.Param != "line_items[0][price]" {
		t.Fatalf("a missing price = %v, want an API error naming the price and not a missing customer", err)
	}
}

func TestTheFailureTimeComesFromTheLatestInvoice(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		return 200, `{"id":"sub_due","object":"subscription","status":"past_due","livemode":false,"customer":"cus_1","metadata":{"sesame_account":"acct-1"},"latest_invoice":{"id":"in_due","status_transitions":{"finalized_at":1799900000}},"items":{"data":[{"current_period_start":1799800000,"current_period_end":1802500000,"price":{"id":"price_fictionalMonthly"}}]}}`
	})
	view, err := testClient(t, server).FetchSubscription(context.Background(), "sub_due")
	if err != nil || view.LatestInvoiceID != "in_due" || !view.FailedAt.Equal(time.Unix(1_799_900_000, 0).UTC()) {
		t.Fatalf("view = %+v %v", view, err)
	}
	if (*requests)[0].form.Get("expand[]") != "latest_invoice" {
		t.Fatalf("the latest invoice was not expanded: %v", (*requests)[0].form)
	}
	server, _ = fakeStripe(t, func(request recordedRequest) (int, string) {
		return 200, `{"id":"sub_due","object":"subscription","status":"past_due","livemode":false,"latest_invoice":"in_due","items":{"data":[{"current_period_start":1799800000,"current_period_end":1802500000,"price":{"id":"price_fictionalMonthly"}}]}}`
	})
	view, err = testClient(t, server).FetchSubscription(context.Background(), "sub_due")
	if err != nil || !view.FailedAt.Equal(time.Unix(1_799_800_000, 0).UTC()) {
		t.Fatalf("without an invoice time the failure time = %v %v, want the period start", view.FailedAt, err)
	}
}

func TestTheSubscriptionStartComesFromStartDateAndIsEmptyWithoutIt(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/subscriptions/sub_started":
			return 200, `{"id":"sub_started","object":"subscription","status":"active","livemode":false,"start_date":1800000000,"items":{"data":[]}}`
		case "/v1/subscriptions/sub_unknown":
			return 200, `{"id":"sub_unknown","object":"subscription","status":"active","livemode":false,"items":{"data":[]}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	started, err := client.FetchSubscription(context.Background(), "sub_started")
	if err != nil || !started.StartedAt.Equal(time.Unix(1_800_000_000, 0)) {
		t.Fatalf("start = %v %v", started.StartedAt, err)
	}
	unknown, err := client.FetchSubscription(context.Background(), "sub_unknown")
	if err != nil || !unknown.StartedAt.IsZero() {
		t.Fatalf("a subscription without start_date has a start of %v %v", unknown.StartedAt, err)
	}
}

func TestARefundStripeAlreadyMadeCountsAsDone(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/invoices":
			return 200, `{"data":[{"id":"in_done","livemode":false,"status":"paid","status_transitions":{"paid_at":1800000500},"parent":{"subscription_details":{"subscription":"sub_1"}}}]}`
		case "/v1/invoice_payments":
			return 200, `{"data":[{"invoice":"in_done","status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_done"}}]}`
		case "/v1/refunds":
			return 400, `{"error":{"code":"charge_already_refunded","type":"invalid_request_error"}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	if err := client.RefundInvoicesPaidSince(context.Background(), "sub_1", time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatalf("a payment refunded in the dashboard = %v", err)
	}
	refunds := 0
	for _, request := range *requests {
		if request.path == "/v1/refunds" {
			refunds++
		}
	}
	if refunds != 1 {
		t.Fatalf("refund calls = %d", refunds)
	}
}

func TestOnlyAStripeRefusalThatWillNotChangeIsPermanent(t *testing.T) {
	for status, want := range map[int]bool{400: true, 402: true, 404: true, 409: false, 429: false, 500: false, 503: false} {
		if got := (&APIError{Status: status}).Permanent(); got != want {
			t.Fatalf("a %d answer is permanent = %t", status, got)
		}
	}
}

func TestAFailedRefundIsReportedAsAnError(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/refunds/re_failed":
			return 200, `{"id":"re_failed","object":"refund","livemode":false,"status":"failed","payment_intent":"pi_failed"}`
		case "/v1/invoice_payments":
			return 200, `{"data":[]}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	if _, err := testClient(t, server).ResolveEvent(context.Background(), WebhookEvent{ID: "evt_refund_failed", Type: "refund.failed", ObjectID: "re_failed", ObjectKind: "refund"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(captured.String(), "level=ERROR") || !strings.Contains(captured.String(), "refund it another way") || strings.Contains(captured.String(), "pi_failed") {
		t.Fatalf("a failed refund was logged as %q", captured.String())
	}
}

func TestTheMonthlyPriceStillEntitlesAndNamesItsInterval(t *testing.T) {
	server, _ := fakeStripe(t, func(recordedRequest) (int, string) { return 404, `{}` })
	client := testClient(t, server)
	prices := client.Prices()
	if len(prices) != 2 || prices[0] != "price_fictionalMonthly" || prices[1] != "price_fictionalYearly" {
		t.Fatalf("entitling prices = %v", prices)
	}
	if client.IntervalForPrice("price_fictionalMonthly") != IntervalMonthly || client.IntervalForPrice("price_fictionalYearly") != IntervalYearly {
		t.Fatalf("the intervals of the configured prices are lost")
	}
}

func TestTheCheckoutCountryIsDecidedOnlyForACompleteOrMissingSession(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/checkout/sessions/cs_open":
			return 200, `{"id":"cs_open","livemode":false,"status":"open","customer_details":null}`
		case "/v1/checkout/sessions/cs_done":
			return 200, `{"id":"cs_done","livemode":false,"status":"complete","customer_details":{"address":{"country":"LT"}}}`
		case "/v1/checkout/sessions/cs_expired":
			return 200, `{"id":"cs_expired","livemode":false,"status":"expired","customer_details":null}`
		case "/v1/checkout/sessions/cs_live":
			return 200, `{"id":"cs_live","livemode":true,"status":"complete","customer_details":{"address":{"country":"LT"}}}`
		case "/v1/checkout/sessions/cs_broken":
			return 500, `{"error":{"type":"api_error"}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	for session, want := range map[string][2]string{"cs_open": {"", "open"}, "cs_done": {"LT", "complete"}, "cs_expired": {"", "expired"}, "cs_gone": {"", "missing"}} {
		if country, status, err := client.CheckoutCountry(context.Background(), session); err != nil || country != want[0] || status != want[1] {
			t.Fatalf("%s = %q %q %v", session, country, status, err)
		}
	}
	if _, _, err := client.CheckoutCountry(context.Background(), "cs_live"); err == nil {
		t.Fatalf("a live session was read by a test server")
	}
	if _, _, err := client.CheckoutCountry(context.Background(), "cs_broken"); err == nil {
		t.Fatalf("an outage was read as an answer")
	}
}

func TestTheLatestInvoiceIsReadWithItsAmountAndRefusedFromTheOtherMode(t *testing.T) {
	server, _ := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.path {
		case "/v1/subscriptions/sub_paid":
			return 200, `{"id":"sub_paid","livemode":false,"latest_invoice":{"id":"in_paid","livemode":false,"status":"paid","amount_paid":1000,"currency":"eur","status_transitions":{"paid_at":1800000000},"customer_email":"canary@example.invalid"}}`
		case "/v1/subscriptions/sub_live_invoice":
			return 200, `{"id":"sub_live_invoice","livemode":false,"latest_invoice":{"id":"in_live","livemode":true,"status":"paid","amount_paid":1000,"currency":"eur"}}`
		case "/v1/subscriptions/sub_bad_currency":
			return 200, `{"id":"sub_bad_currency","livemode":false,"latest_invoice":{"id":"in_bad","livemode":false,"status":"paid","amount_paid":1000,"currency":"EURO"}}`
		case "/v1/subscriptions/sub_none":
			return 200, `{"id":"sub_none","livemode":false,"latest_invoice":null}`
		case "/v1/invoice_payments":
			return 200, `{"data":[{"invoice":"in_paid","status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_paid"}}]}`
		case "/v1/payment_intents/pi_paid":
			return 200, `{"id":"pi_paid","livemode":false,"latest_charge":{"id":"ch_paid","amount_refunded":250,"disputed":true}}`
		}
		return 404, `{"error":{"code":"resource_missing"}}`
	})
	client := testClient(t, server)
	invoice, err := client.LatestInvoice(context.Background(), "sub_paid")
	if err != nil || invoice != (billing.Invoice{ID: "in_paid", Status: "paid", AmountPaid: 1000, Currency: "eur", PaidAt: time.Unix(1_800_000_000, 0).UTC(), RefundedMinor: 250, Disputed: true, RefundablePayments: 1}) {
		t.Fatalf("the latest invoice = %+v %v", invoice, err)
	}
	for _, id := range []string{"sub_live_invoice", "sub_bad_currency"} {
		if _, err := client.LatestInvoice(context.Background(), id); err == nil {
			t.Fatalf("%s was accepted", id)
		}
	}
	if invoice, err := client.LatestInvoice(context.Background(), "sub_none"); err != nil || invoice.ID != "" {
		t.Fatalf("a subscription with no invoice = %+v %v", invoice, err)
	}
	if _, err := client.LatestInvoice(context.Background(), "sub_gone"); !errors.Is(err, billing.ErrSubscriptionGone) {
		t.Fatalf("a missing subscription = %v", err)
	}
}

func TestRecentInvoicesAreReadForTheSubscriptionAndChecked(t *testing.T) {
	server, requests := fakeStripe(t, func(request recordedRequest) (int, string) {
		switch request.form.Get("subscription") {
		case "sub_good":
			return 200, `{"data":[{"id":"in_1","number":"FIC-0001","livemode":false,"status":"paid","amount_due":1000,"amount_paid":1000,"currency":"eur","created":1800000000,"status_transitions":{"paid_at":1800000100},"customer_email":"canary@example.invalid"}]}`
		case "sub_bad_status":
			return 200, `{"data":[{"id":"in_2","number":"FIC-0002","livemode":false,"status":"<b>","amount_due":1000,"amount_paid":0,"currency":"eur","created":1800000000}]}`
		case "sub_bad_number":
			return 200, `{"data":[{"id":"in_3","number":"FIC 0003<script>","livemode":false,"status":"open","amount_due":1000,"amount_paid":0,"currency":"eur","created":1800000000}]}`
		case "sub_live":
			return 200, `{"data":[{"id":"in_4","number":"FIC-0004","livemode":true,"status":"paid","amount_due":1000,"amount_paid":1000,"currency":"eur","created":1800000000}]}`
		}
		return 500, `{"error":{"type":"api_error"}}`
	})
	client := testClient(t, server)
	invoices, err := client.RecentInvoices(context.Background(), "sub_good")
	if err != nil || len(invoices) != 1 || invoices[0] != (billing.InvoiceSummary{ID: "in_1", Number: "FIC-0001", Status: "paid", AmountDue: 1000, AmountPaid: 1000, Currency: "eur", Created: time.Unix(1_800_000_000, 0).UTC(), PaidAt: time.Unix(1_800_000_100, 0).UTC()}) {
		t.Fatalf("invoices = %+v %v", invoices, err)
	}
	if (*requests)[0].form.Get("limit") != "5" {
		t.Fatalf("the invoice list asked for %v", (*requests)[0].form)
	}
	for _, customer := range []string{"sub_bad_status", "sub_bad_number", "sub_live", "sub_down"} {
		if _, err := client.RecentInvoices(context.Background(), customer); err == nil {
			t.Fatalf("%s was accepted", customer)
		}
	}
}
