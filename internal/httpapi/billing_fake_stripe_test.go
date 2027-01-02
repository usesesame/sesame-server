package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
)

const (
	canaryStripeKey     = "sk_test_canaryKeyFictional0000000000000"
	canaryWebhookSecret = "whsec_canarySecretFictional000000000000"
	canaryCardNumber    = "4000000000009995"
	canaryBillingEmail  = "canary-billing-person@example.invalid"
	canaryName          = "Fictional Canary Person"
	canaryAddress       = "1 Fictional Canary Street"
)

type fakeSubscription struct {
	Status        string
	Account       string
	Customer      string
	PeriodEnd     time.Time
	CancelAtEnd   bool
	LatestInvoice string
	Price         string
	StartDate     time.Time
}

type fakePaidInvoice struct {
	ID     string
	PaidAt time.Time
	Amount int64
}

func metadataFor(account string) string {
	if account == "" {
		return `{"other_product":"fictional"}`
	}
	return fmt.Sprintf(`{"sesame_account":%q}`, account)
}

func priceOr(price string) string {
	if price == "" {
		return "price_fictionalMonthly"
	}
	return price
}

func (f *fakeStripe) refundedFor(invoice string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, intent := range f.refunded {
		if intent == "pi_for_"+invoice {
			return true
		}
	}
	return false
}

type fakeCharge struct {
	PaymentIntent string
	Refunded      int64
	Full          bool
}

type fakeStripe struct {
	t                   *testing.T
	server              *httptest.Server
	mu                  sync.Mutex
	down                bool
	subs                map[string]*fakeSubscription
	sessions            map[string]struct{ Subscription, Reference string }
	invoices            map[string]string
	charges             map[string]fakeCharge
	refunds             map[string]struct{ PaymentIntent, Status string }
	disputes            map[string]string
	payments            map[string]string
	requests            []recordedStripeRequest
	checkouts           int
	gate                chan struct{}
	checkoutGate        chan struct{}
	checkoutArrived     atomic.Int32
	subscriptionArrived atomic.Int32
	endlessInvoices     atomic.Bool
	hang                atomic.Bool
	deletedCustomers    map[string]bool
	disputeStatus       map[string]string
	missingPrice        atomic.Bool
	db                  *sql.DB
	countries           map[string]string
	openSessions        map[string]bool
	refundKeys          map[string]bool
	refundedOutside     map[string]int64
	noPayments          map[string]bool
	splitPayments       map[string]bool
	keyRefused          atomic.Bool
	liveInvoices        atomic.Bool
	badInvoiceNumbers   atomic.Bool
	invoicesRefused     atomic.Bool
	invoicesMissing     atomic.Bool
	invoicesRevoked     atomic.Bool
	invoicesGarbled     atomic.Bool
	invoiceDelay        atomic.Int64
	disputedIntents     map[string]bool
	sessionOf           map[string]string
	delay               time.Duration
	refunded            []string
	expired             []string
	idempo              map[string]string
	paid                map[string][]fakePaidInvoice
	refundsDown         atomic.Bool
	onCancel            func()
}

type recordedStripeRequest struct {
	Method, Path string
	Form         url.Values
}

func newFakeStripe(t *testing.T) *fakeStripe {
	t.Helper()
	fake := &fakeStripe{
		t: t, subs: map[string]*fakeSubscription{}, sessions: map[string]struct{ Subscription, Reference string }{},
		invoices: map[string]string{}, refunds: map[string]struct{ PaymentIntent, Status string }{}, disputes: map[string]string{}, payments: map[string]string{},
		charges: map[string]fakeCharge{},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeStripe) customerDetails() string {
	return f.customerDetailsIn("LT")
}

func (f *fakeStripe) customerDetailsIn(country string) string {
	return fmt.Sprintf(`"customer_details":{"email":%q,"name":%q,"address":{"line1":%q,"country":%q}},"payment_method_details":{"card":{"number":%q,"last4":"9995"}}`, canaryBillingEmail, canaryName, canaryAddress, country, canaryCardNumber)
}

func (f *fakeStripe) countryOf(session string) string {
	if country, ok := f.countries[session]; ok {
		return country
	}
	return "LT"
}

func (f *fakeStripe) setCountry(session, country string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.countries == nil {
		f.countries = map[string]string{}
	}
	f.countries[session] = country
}

func (f *fakeStripe) subscriptionJSON(id string, sub *fakeSubscription) string {
	start := ""
	if !sub.StartDate.IsZero() {
		start = fmt.Sprintf(`"start_date":%d,`, sub.StartDate.Unix())
	}
	latest := `""`
	if sub.LatestInvoice != "" {
		latest = fmt.Sprintf(`{"id":%q,"object":"invoice","livemode":false,"status":"open","amount_paid":0,"currency":"eur","status_transitions":{},"customer_email":%q}`, sub.LatestInvoice, canaryBillingEmail)
	}
	for _, invoice := range f.paid[id] {
		if invoice.ID == sub.LatestInvoice {
			latest = fmt.Sprintf(`{"id":%q,"object":"invoice","livemode":false,"status":"paid","amount_paid":%d,"currency":"eur","status_transitions":{"paid_at":%d},"customer_email":%q}`, invoice.ID, invoice.Amount, invoice.PaidAt.Unix(), canaryBillingEmail)
		}
	}
	return fmt.Sprintf(`{"id":%q,"object":"subscription","livemode":false,"status":%q,%s"customer":{"id":%q,"email":%q,"name":%q},"cancel_at_period_end":%t,"latest_invoice":%s,"metadata":%s,"items":{"data":[{"current_period_end":%d,"price":{"id":%q}}]},%s}`,
		id, sub.Status, start, sub.Customer, canaryBillingEmail, canaryName, sub.CancelAtEnd, latest, metadataFor(sub.Account), sub.PeriodEnd.Unix(), priceOr(sub.Price), f.customerDetails())
}

func (f *fakeStripe) paidInvoicesJSON(subscription string) string {
	items := make([]string, 0, len(f.paid[subscription]))
	for index, invoice := range f.paid[subscription] {
		number := fmt.Sprintf("FIC-%04d", index+1)
		if f.badInvoiceNumbers.Load() {
			number = "FIC <bad>"
		}
		items = append(items, fmt.Sprintf(`{"id":%q,"number":%q,"livemode":%t,"status":"paid","amount_due":%d,"amount_paid":%d,"currency":"eur","created":%d,"status_transitions":{"paid_at":%d},"customer_email":%q,"customer_name":%q,"customer_address":{"line1":%q},"payment_intent":"pi_for_%s","parent":{"subscription_details":{"subscription":%q}}}`, invoice.ID, number, f.liveInvoices.Load(), invoice.Amount, invoice.Amount, invoice.PaidAt.Unix(), invoice.PaidAt.Unix(), canaryBillingEmail, canaryName, canaryAddress, invoice.ID, subscription))
	}
	return `{"object":"list","has_more":false,"data":[` + strings.Join(items, ",") + `]}`
}

func (f *fakeStripe) addPaidInvoice(subscription, invoice string, paidAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.paid == nil {
		f.paid = map[string][]fakePaidInvoice{}
	}
	f.paid[subscription] = append(f.paid[subscription], fakePaidInvoice{ID: invoice, PaidAt: paidAt, Amount: 1000})
	f.invoices[invoice] = subscription
}

func (f *fakeStripe) refundCount(intent string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, value := range f.refunded {
		if value == intent {
			n++
		}
	}
	return n
}

func (f *fakeStripe) serve(response http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodPost && request.URL.Path == "/v1/checkout/sessions" && f.checkoutGate != nil {
		f.checkoutArrived.Add(1)
		<-f.checkoutGate
	}
	if delay := time.Duration(f.invoiceDelay.Load()); request.Method == http.MethodGet && request.URL.Path == "/v1/invoices" && delay > 0 {
		select {
		case <-time.After(delay):
		case <-request.Context().Done():
			return
		}
	}
	if request.Method == http.MethodDelete && f.onCancel != nil {
		f.onCancel()
	}
	if f.hang.Load() && (request.Method == http.MethodDelete || strings.HasSuffix(request.URL.Path, "/expire")) {
		<-request.Context().Done()
		return
	}
	if request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, "/v1/subscriptions/") {
		f.subscriptionArrived.Add(1)
		if f.gate != nil {
			<-f.gate
		}
		if f.delay > 0 {
			time.Sleep(f.delay)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(request.Body)
	form, _ := url.ParseQuery(string(raw))
	if request.Method == http.MethodGet {
		form = request.URL.Query()
	}
	f.requests = append(f.requests, recordedStripeRequest{Method: request.Method, Path: request.URL.Path, Form: form})
	if request.Header.Get("Authorization") != "Bearer "+canaryStripeKey || request.Header.Get("Stripe-Version") != stripe.APIVersion {
		f.write(response, 401, `{"error":{"type":"invalid_request_error"}}`)
		return
	}
	if f.down {
		f.write(response, 503, `{"error":{"type":"api_error"}}`)
		return
	}
	path := request.URL.Path
	id := path[strings.LastIndex(path, "/")+1:]
	switch {
	case request.Method == http.MethodPost && path == "/v1/checkout/sessions":
		if f.missingPrice.Load() {
			f.write(response, 400, `{"error":{"code":"resource_missing","param":"line_items[0][price]","type":"invalid_request_error"}}`)
			return
		}
		if customer := form.Get("customer"); customer != "" && f.deletedCustomers[customer] {
			f.write(response, 400, `{"error":{"code":"resource_missing","param":"customer","type":"invalid_request_error"}}`)
			return
		}
		if f.idempo == nil {
			f.idempo = map[string]string{}
		}
		if existing, ok := f.idempo[request.Header.Get("Idempotency-Key")]; ok {
			f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"checkout.session","url":"https://checkout.stripe.com/c/pay/%s"}`, existing, existing))
			return
		}
		f.checkouts++
		session := fmt.Sprintf("cs_test_fake%d", f.checkouts)
		f.idempo[request.Header.Get("Idempotency-Key")] = session
		f.sessions[session] = struct{ Subscription, Reference string }{"", form.Get("client_reference_id")}
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"checkout.session","url":"https://checkout.stripe.com/c/pay/%s",%s}`, session, session, f.customerDetails()))
	case request.Method == http.MethodPost && path == "/v1/billing_portal/sessions":
		f.write(response, 200, fmt.Sprintf(`{"id":"bps_fake","url":"https://billing.stripe.com/p/session/bps_%s"}`, strings.TrimPrefix(form.Get("customer"), "cus_")))
	case strings.HasPrefix(path, "/v1/subscriptions/"):
		sub, ok := f.subs[id]
		if !ok {
			f.write(response, 404, `{"error":{"code":"resource_missing","type":"invalid_request_error"}}`)
			return
		}
		if request.Method == http.MethodDelete {
			sub.Status = billing.StatusCanceled
		}
		f.write(response, 200, f.subscriptionJSON(id, sub))
	case request.Method == http.MethodPost && strings.HasSuffix(path, "/expire"):
		f.expired = append(f.expired, strings.TrimSuffix(strings.TrimPrefix(path, "/v1/checkout/sessions/"), "/expire"))
		f.write(response, 200, `{"status":"expired"}`)
	case request.Method == http.MethodPost && path == "/v1/refunds" && f.refundsDown.Load():
		f.write(response, 503, `{"error":{"type":"api_error"}}`)
	case request.Method == http.MethodPost && path == "/v1/refunds" && f.refundKeys[request.Header.Get("Idempotency-Key")]:
		f.write(response, 200, `{"id":"re_fake","status":"succeeded"}`)
	case request.Method == http.MethodPost && path == "/v1/refunds":
		if f.refundKeys == nil {
			f.refundKeys = map[string]bool{}
		}
		f.refundKeys[request.Header.Get("Idempotency-Key")] = true
		f.refunded = append(f.refunded, form.Get("payment_intent"))
		f.write(response, 200, `{"id":"re_fake","status":"succeeded"}`)
	case strings.HasPrefix(path, "/v1/checkout/sessions/"):
		session, ok := f.sessions[id]
		if !ok {
			for subscription, auto := range f.sessionOf {
				if auto == id {
					session, ok = struct{ Subscription, Reference string }{subscription, f.subs[subscription].Account}, true
				}
			}
		}
		if !ok {
			f.write(response, 404, `{"error":{"code":"resource_missing"}}`)
			return
		}
		subscription := "null"
		if session.Subscription != "" {
			subscription = fmt.Sprintf("%q", session.Subscription)
		}
		status, details := "complete", f.customerDetailsIn(f.countryOf(id))
		if f.openSessions[id] {
			status, details = "open", `"customer_details":null`
		}
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"checkout.session","livemode":false,"status":%q,"subscription":%s,"client_reference_id":%q,%s}`, id, status, subscription, session.Reference, details))
	case strings.HasPrefix(path, "/v1/invoices/"):
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"invoice","livemode":false,"customer_email":%q,"parent":{"subscription_details":{"subscription":%q}}}`, id, canaryBillingEmail, f.invoices[id]))
	case strings.HasPrefix(path, "/v1/charges/"):
		charge := f.charges[id]
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"charge","livemode":false,"payment_intent":%q,"amount_refunded":%d,"refunded":%t,"billing_details":{"email":%q,"name":%q},%s}`, id, charge.PaymentIntent, charge.Refunded, charge.Full, canaryBillingEmail, canaryName, f.customerDetails()))
	case request.Method == http.MethodGet && strings.HasPrefix(path, "/v1/payment_intents/") && f.keyRefused.Load():
		f.write(response, 403, `{"error":{"type":"invalid_request_error","code":"secret_key_required"}}`)
	case request.Method == http.MethodGet && strings.HasPrefix(path, "/v1/payment_intents/"):
		refunded := f.refundedOutside[id]
		for _, intent := range f.refunded {
			if intent == id {
				refunded = 1000
			}
		}
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"payment_intent","livemode":false,"latest_charge":{"id":"ch_for_%s","amount_refunded":%d,"disputed":%t,"billing_details":{"email":%q},%s}}`, id, id, refunded, f.disputedIntents[id], canaryBillingEmail, f.customerDetails()))
	case strings.HasPrefix(path, "/v1/refunds/"):
		refund := f.refunds[id]
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"refund","livemode":false,"payment_intent":%q,"status":%q}`, id, refund.PaymentIntent, refund.Status))
	case strings.HasPrefix(path, "/v1/disputes/"):
		status := f.disputeStatus[id]
		if status == "" {
			status = "needs_response"
		}
		f.write(response, 200, fmt.Sprintf(`{"id":%q,"object":"dispute","livemode":false,"payment_intent":%q,"status":%q,"evidence":{"customer_email_address":%q}}`, id, f.disputes[id], status, canaryBillingEmail))
	case request.Method == http.MethodGet && path == "/v1/checkout/sessions":
		if session := f.sessionOf[form.Get("subscription")]; session != "" {
			f.write(response, 200, fmt.Sprintf(`{"object":"list","data":[{"id":%q,"livemode":false}]}`, session))
			return
		}
		for id, session := range f.sessions {
			if session.Subscription == form.Get("subscription") {
				f.write(response, 200, fmt.Sprintf(`{"object":"list","data":[{"id":%q,"livemode":false}]}`, id))
				return
			}
		}
		f.write(response, 200, `{"object":"list","data":[]}`)
	case request.Method == http.MethodGet && path == "/v1/subscriptions":
		f.write(response, 200, `{"object":"list","has_more":false,"data":[]}`)
	case request.Method == http.MethodGet && path == "/v1/invoices" && f.endlessInvoices.Load():
		f.write(response, 200, fmt.Sprintf(`{"object":"list","has_more":true,"data":[{"id":"in_page_%d","livemode":false,"status":"paid","status_transitions":{"paid_at":1},"parent":{"subscription_details":{"subscription":%q}}}]}`, len(f.requests), form.Get("subscription")))
	case request.Method == http.MethodGet && path == "/v1/invoices" && form.Get("subscription") != "" && f.invoicesMissing.Load():
		f.write(response, 404, `{"error":{"type":"invalid_request_error","code":"resource_missing"}}`)
	case request.Method == http.MethodGet && path == "/v1/invoices" && form.Get("subscription") != "" && f.invoicesRevoked.Load():
		f.write(response, 401, `{"error":{"type":"invalid_request_error"}}`)
	case request.Method == http.MethodGet && path == "/v1/invoices" && form.Get("subscription") != "" && f.invoicesGarbled.Load():
		f.write(response, 200, `{"data":[{"id":"in_garbled","amount_due":"ten"}]}`)
	case request.Method == http.MethodGet && path == "/v1/invoices" && f.invoicesRefused.Load():
		f.write(response, 403, `{"error":{"type":"invalid_request_error","code":"secret_key_required"}}`)
	case request.Method == http.MethodGet && path == "/v1/invoices":
		f.write(response, 200, f.paidInvoicesJSON(form.Get("subscription")))
	case path == "/v1/invoice_payments" && f.splitPayments[form.Get("invoice")]:
		f.write(response, 200, fmt.Sprintf(`{"object":"list","data":[{"invoice":%q,"status":"paid","payment":{"payment_intent":"pi_split_a"}},{"invoice":%q,"status":"paid","payment":{"payment_intent":"pi_split_b"}}]}`, form.Get("invoice"), form.Get("invoice")))
	case path == "/v1/invoice_payments" && f.noPayments[form.Get("invoice")]:
		f.write(response, 200, `{"object":"list","data":[]}`)
	case path == "/v1/invoice_payments" && form.Get("invoice") != "":
		f.write(response, 200, fmt.Sprintf(`{"object":"list","data":[{"id":"inpay_fake","invoice":%q,"status":"paid","payment":{"type":"payment_intent","payment_intent":"pi_for_%s"}}]}`, form.Get("invoice"), form.Get("invoice")))
	case path == "/v1/invoice_payments":
		invoice := f.payments[form.Get("payment[payment_intent]")]
		f.write(response, 200, fmt.Sprintf(`{"object":"list","data":[{"id":"inpay_fake","invoice":%q}]}`, invoice))
	default:
		f.write(response, 404, `{"error":{"code":"resource_missing"}}`)
	}
}

func (f *fakeStripe) write(response http.ResponseWriter, status int, body string) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_, _ = io.WriteString(response, body)
}

func (f *fakeStripe) setSubscription(id string, sub fakeSubscription) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := sub
	f.subs[id] = &copied
	if sub.Account == "" || f.db == nil || f.sessionOf[id] != "" {
		return
	}
	for _, session := range f.sessions {
		if session.Subscription == id {
			return
		}
	}
	if f.sessionOf == nil {
		f.sessionOf = map[string]string{}
	}
	f.sessionOf[id] = "cs_auto_" + id
	if _, err := f.db.Exec(`INSERT INTO sesame_billing_created_checkouts (provider_session_id, provider) VALUES ($1, 'stripe') ON CONFLICT DO NOTHING`, "cs_auto_"+id); err != nil {
		panic(err)
	}
}

func (f *fakeStripe) completeCheckout(session, subscription string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value := f.sessions[session]
	value.Subscription = subscription
	f.sessions[session] = value
}

func (f *fakeStripe) status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subs[id].Status
}

func (f *fakeStripe) count(method, prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, request := range f.requests {
		if request.Method == method && strings.HasPrefix(request.Path, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeStripe) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeStripe) client(t *testing.T) *stripe.Client {
	t.Helper()
	config, _, err := stripe.ConfigFromEnvironment(func(name string) string {
		return map[string]string{
			"SESAME_STRIPE_SECRET_KEY":     canaryStripeKey,
			"SESAME_STRIPE_WEBHOOK_SECRET": canaryWebhookSecret,
			"SESAME_STRIPE_PRICE_MONTHLY":  "price_fictionalMonthly",
			"SESAME_STRIPE_PRICE_YEARLY":   "price_fictionalYearly",
		}[name]
	}, syncHostTestOrigin)
	if err != nil {
		t.Fatal(err)
	}
	config.APIBase = f.server.URL
	client, err := stripe.New(config, f.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

type billingEnv struct {
	*syncHostEnv
	stripe  *fakeStripe
	billing *billing.Store
	client  *stripe.Client
	started time.Time
}

func newBillingEnv(t *testing.T, options ...func(*Config)) *billingEnv {
	t.Helper()
	fake := newFakeStripe(t)
	client := fake.client(t)
	var store *billing.Store
	env := newSyncHostEnv(t, append([]func(*Config){func(config *Config) {
		config.DeploymentProfile = DeploymentProfileProject
		config.AdminStepUpTTL = time.Minute
		store = billing.NewStore(config.Accounts.(*accounts.PostgresStore).DB(), "price_fictionalMonthly", "price_fictionalYearly")
		config.Billing = store
		config.Stripe = client
	}}, options...)...)
	env.api.config.Billing = store
	env.api.config.BillingProvider = client
	if _, err := env.db.ExecContext(context.Background(), `TRUNCATE sesame_billing_events, sesame_billing_pending_cancels, sesame_billing_checkouts, sesame_billing_prices`); err != nil {
		t.Fatal(err)
	}
	clearBudgets := func() {
		if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_rate_limits WHERE key LIKE 'billing-%' OR key LIKE 'account-delete:%'`); err != nil {
			t.Error(err)
		}
	}
	clearBudgets()
	t.Cleanup(clearBudgets)
	if _, err := env.db.ExecContext(context.Background(), `
		INSERT INTO sesame_product_plans (id, name, price, annual_price, billing, description, available, includes)
		VALUES ('sync', 'Sesame Sync', '1.00', '10.00', 'monthly', 'Fictional plan for the billing tests.', TRUE, '["Fictional"]')
		ON CONFLICT (id) DO UPDATE SET price = '1.00', annual_price = '10.00', billing = 'monthly', available = TRUE
	`); err != nil {
		t.Fatal(err)
	}
	env.t.Cleanup(env.makeSyncFree)
	fake.db = env.db
	var started time.Time
	if err := env.db.QueryRowContext(context.Background(), `SELECT NOW()`).Scan(&started); err != nil {
		t.Fatal(err)
	}
	return &billingEnv{syncHostEnv: env, stripe: fake, billing: store, client: client, started: started}
}

func (e *syncHostEnv) makeSyncFree() {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_product_plans SET price = '0', annual_price = NULL, billing = 'none' WHERE id = 'sync'`); err != nil {
		e.t.Error(err)
	}
}

func (e *billingEnv) webhook(eventID, eventType, objectKind, objectID string, extra string, at time.Time) *httptest.ResponseRecorder {
	e.t.Helper()
	body := fmt.Sprintf(`{"id":%q,"object":"event","type":%q,"livemode":false,"data":{"object":{"id":%q,"object":%q%s}}}`, eventID, eventType, objectID, objectKind, extra)
	return e.postWebhook([]byte(body), signWebhook(canaryWebhookSecret, at, []byte(body)))
}

func signWebhook(secret string, at time.Time, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", at.Unix(), body)
	return fmt.Sprintf("t=%d,v1=%s", at.Unix(), hex.EncodeToString(mac.Sum(nil)))
}

func (e *billingEnv) postWebhook(body []byte, header string) *httptest.ResponseRecorder {
	e.t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/billing/stripe/webhook", bytes.NewReader(body))
	request.RemoteAddr = e.nextIP()
	request.Header.Set("Content-Type", "application/json")
	if header != "" {
		request.Header.Set("Stripe-Signature", header)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	e.keepBody(recorder)
	return recorder
}

func (e *syncHostEnv) web(method, path, session string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.RemoteAddr = e.nextIP()
	request.Header.Set("Origin", syncHostTestOrigin)
	request.Header.Set("X-Sesame-CSRF", "test-csrf")
	request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "test-csrf"})
	if session != "" {
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	e.keepBody(recorder)
	return recorder
}

func (e *syncHostEnv) keepBody(recorder *httptest.ResponseRecorder) {
	if e.bodies != nil {
		*e.bodies = append(*e.bodies, recorder.Body.String())
	}
}

func (e *billingEnv) verifiedAccount(id string) (syncHostAccount, string) {
	e.t.Helper()
	account := e.newAccount(id, false)
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET email_verified_at = NOW(), beta_access = TRUE WHERE id = $1`, account.id); err != nil {
		e.t.Fatal(err)
	}
	return account, e.webSession(account.id)
}

func (e *billingEnv) paidForSync(account syncHostAccount) bool {
	e.t.Helper()
	products, err := e.accounts.ActiveProducts(context.Background(), account.id)
	if err != nil {
		e.t.Fatal(err)
	}
	return slices.Contains(products, accounts.SyncProduct)
}

func (e *billingEnv) subscribe(account syncHostAccount, session, subscription string) {
	e.t.Helper()
	e.subscribeAt(account, session, subscription, time.Time{})
}

func (e *billingEnv) subscribeAt(account syncHostAccount, session, subscription string, startDate time.Time) {
	e.t.Helper()
	started := e.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if started.Code != http.StatusOK {
		e.t.Fatalf("checkout = %d %s", started.Code, started.Body.String())
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(started.Body.Bytes(), &body); err != nil {
		e.t.Fatal(err)
	}
	checkout := body.URL[strings.LastIndex(body.URL, "/")+1:]
	e.stripe.setSubscription(subscription, fakeSubscription{Status: "active", Account: account.id, Customer: "cus_" + strings.TrimPrefix(subscription, "sub_"), PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_" + strings.TrimPrefix(subscription, "sub_"), StartDate: startDate})
	e.stripe.mu.Lock()
	e.stripe.invoices["in_"+strings.TrimPrefix(subscription, "sub_")] = subscription
	e.stripe.mu.Unlock()
	if !startDate.IsZero() {
		e.stripe.addPaidInvoice(subscription, "in_"+strings.TrimPrefix(subscription, "sub_"), startDate.Add(5*time.Second))
	}
	e.stripe.completeCheckout(checkout, subscription)
	if done := e.webhook("evt_done_"+subscription, "checkout.session.completed", "checkout.session", checkout, "", time.Now()); done.Code != http.StatusOK {
		e.t.Fatalf("checkout webhook = %d %s", done.Code, done.Body.String())
	}
}

func newSyncHostEnvHandler(env *billingEnv, budget time.Duration) http.Handler {
	config := env.config
	config.BillingWebhookBudget = budget
	return New(config)
}

func (e *billingEnv) webhookTo(handler http.Handler, eventID, eventType, objectKind, objectID string) *httptest.ResponseRecorder {
	e.t.Helper()
	body := []byte(fmt.Sprintf(`{"id":%q,"object":"event","type":%q,"livemode":false,"data":{"object":{"id":%q,"object":%q}}}`, eventID, eventType, objectID, objectKind))
	request := httptest.NewRequest(http.MethodPost, "/v1/billing/stripe/webhook", bytes.NewReader(body))
	request.RemoteAddr = e.nextIP()
	request.Header.Set("Stripe-Signature", signWebhook(canaryWebhookSecret, time.Now(), body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func (e *syncHostEnv) deleteThroughTheRoute(accountID, session string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.web(http.MethodPost, "/v1/account/delete", session, map[string]string{"password": deletionTestPassword})
}

func (e *syncHostEnv) setDeletionPassword(accountID string) {
	e.t.Helper()
	passwordHash, err := accounts.HashPassword(deletionTestPassword)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET password_hash = $2 WHERE id = $1`, accountID, passwordHash); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncHostEnv) waitForAdvisoryWaiters(count int) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := e.db.QueryRowContext(context.Background(), `
			SELECT COUNT(*) FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted AND NOT (classid = 0 AND objid = 762374923)
		`).Scan(&waiting); err != nil {
			e.t.Fatal(err)
		}
		if waiting >= count {
			return
		}
		runtime.Gosched()
	}
	e.t.Fatalf("fewer than %d requests started waiting for an account lock", count)
}
