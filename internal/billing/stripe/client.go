package stripe

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"usesesame.app/backend/internal/billing"
)

const (
	IntervalMonthly  = "monthly"
	IntervalYearly   = "yearly"
	maxResponseBytes = 1 << 20
	requestTimeout   = 8 * time.Second
)

type failure string

func (f failure) Error() string { return string(f) }

func (f failure) SafeDescription() string { return string(f) }

var errModeMismatch error = failure("the Stripe object comes from the other mode")

var ErrModeMismatch = errModeMismatch

var errUnreadableAnswer error = failure("the Stripe answer could not be read")

var ErrInvalidInvoice error = failure("the Stripe invoice is not valid")

type APIError struct {
	Status int
	Code   string
	Param  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Stripe answered %d %s", e.Status, e.Code)
}

func (e *APIError) SafeDescription() string { return e.Error() }

func APIStatus(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status
	}
	return 0
}

func PermissionRefused(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

func (e *APIError) Permanent() bool {
	return e.Status >= 400 && e.Status < 500 && e.Status != http.StatusTooManyRequests && e.Status != http.StatusConflict
}

type Client struct {
	config Config
	http   *http.Client
	now    func() time.Time
}

func New(config Config, httpClient *http.Client) (*Client, error) {
	if config.SecretKey == "" || config.WebhookSecret == "" {
		return nil, errors.New("the Stripe client needs a key and a webhook secret")
	}
	if config.APIBase == "" {
		config.APIBase = DefaultAPIBase
	}
	config.APIBase = strings.TrimSuffix(config.APIBase, "/")
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}
	return &Client{config: config, http: httpClient, now: time.Now}, nil
}

func (c *Client) Name() string { return "stripe" }

func (c *Client) Live() bool { return c.config.Live }

func (c *Client) Summary() string {
	return "Stripe in " + c.config.mode() + " mode"
}

func (c *Client) WebhookSecret() string { return c.config.WebhookSecret }

func (c *Client) Prices() []string { return []string{c.config.PriceMonthly, c.config.PriceYearly} }

func (c *Client) CheckoutSessionOf(ctx context.Context, subscriptionID string) (string, error) {
	if err := validID(subscriptionID); err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("subscription", subscriptionID)
	query.Set("limit", "1")
	var sessions struct {
		Data []struct {
			ID       string `json:"id"`
			Livemode bool   `json:"livemode"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/checkout/sessions", query, "", &sessions); err != nil {
		return "", err
	}
	if len(sessions.Data) == 0 {
		return "", nil
	}
	if sessions.Data[0].Livemode != c.config.Live {
		return "", errModeMismatch
	}
	if err := validID(sessions.Data[0].ID); err != nil {
		return "", err
	}
	return sessions.Data[0].ID, nil
}

func (c *Client) RetiredPrices() []string { return append([]string(nil), c.config.RetiredPrices...) }

func (c *Client) ListSubscriptions(ctx context.Context, status, after string) ([]billing.ListedSubscription, string, error) {
	switch status {
	case billing.StatusActive, billing.StatusTrialing, billing.StatusPastDue:
	default:
		return nil, "", failure("only live subscription statuses are listed")
	}
	query := url.Values{}
	query.Set("status", status)
	query.Set("limit", "100")
	if after != "" {
		if err := validID(after); err != nil {
			return nil, "", err
		}
		query.Set("starting_after", after)
	}
	var page struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID       string            `json:"id"`
			Livemode bool              `json:"livemode"`
			Status   string            `json:"status"`
			Metadata map[string]string `json:"metadata"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/subscriptions", query, "", &page); err != nil {
		return nil, "", err
	}
	listed := make([]billing.ListedSubscription, 0, len(page.Data))
	last := ""
	for _, item := range page.Data {
		if item.Livemode != c.config.Live {
			return nil, "", errModeMismatch
		}
		if err := validID(item.ID); err != nil {
			return nil, "", err
		}
		last = item.ID
		listed = append(listed, billing.ListedSubscription{ID: item.ID, AccountID: item.Metadata["sesame_account"], Status: item.Status})
	}
	if !page.HasMore || last == "" {
		return listed, "", nil
	}
	return listed, last, nil
}

func (c *Client) IntervalForPrice(priceID string) string {
	switch priceID {
	case c.config.PriceMonthly:
		return IntervalMonthly
	case c.config.PriceYearly:
		return IntervalYearly
	}
	return ""
}

func randomKey() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (c *Client) call(ctx context.Context, method, path string, form url.Values, idempotencyKey string, target any) error {
	var body io.Reader
	endpoint := c.config.APIBase + path
	if method == http.MethodGet {
		if len(form) > 0 {
			endpoint += "?" + form.Encode()
		}
	} else if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return failure("the Stripe request could not be built")
	}
	request.Header.Set("Authorization", "Bearer "+c.config.SecretKey)
	request.Header.Set("Stripe-Version", APIVersion)
	if body != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return failure("the Stripe API could not be reached")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return errUnreadableAnswer
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		var failure struct {
			Error struct {
				Code  string `json:"code"`
				Param string `json:"param"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &failure)
		code := failure.Error.Code
		if !idPattern.MatchString(code) {
			code = ""
		}
		param := failure.Error.Param
		if !paramPattern.MatchString(param) {
			param = ""
		}
		return &APIError{Status: response.StatusCode, Code: code, Param: param}
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return errUnreadableAnswer
	}
	return nil
}

func missing(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

func idOf(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	var object struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return object.ID
	}
	return ""
}

func validID(id string) error {
	if !idPattern.MatchString(id) {
		return failure("the Stripe id is not valid")
	}
	return nil
}

func checkedURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return "", failure("the Stripe link is not HTTPS on stripe.com")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "stripe.com" && !strings.HasSuffix(host, ".stripe.com") {
		return "", failure("the Stripe link is not HTTPS on stripe.com")
	}
	return raw, nil
}

const checkoutFormat = "eu-yearly-card-1"

func checkoutKey(accountID, interval, customerID, priceID string, generation int64, now time.Time) string {
	digest := sha256.Sum256([]byte(checkoutFormat + "\x00" + accountID + "\x00" + interval + "\x00" + customerID + "\x00" + priceID + "\x00" + strconv.FormatInt(generation, 10) + "\x00" + now.UTC().Format("2006-01-02")))
	return "sesame-checkout-" + hex.EncodeToString(digest[:])
}

var ErrIntervalNotOffered error = failure("Sesame Sync is not sold at this interval")

func Offered(interval string) bool {
	return interval == IntervalYearly
}

func (c *Client) CreateCheckoutSession(ctx context.Context, accountID, interval, customerID string, generation int64) (string, string, error) {
	if !Offered(interval) {
		return "", "", ErrIntervalNotOffered
	}
	price := c.config.PriceYearly
	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("billing_address_collection", "required")
	form.Set("payment_method_types[0]", "card")
	form.Set("line_items[0][price]", price)
	form.Set("line_items[0][quantity]", "1")
	form.Set("client_reference_id", accountID)
	form.Set("subscription_data[metadata][sesame_account]", accountID)
	form.Set("success_url", c.config.PortalOrigin+"/account/billing?checkout=complete")
	form.Set("cancel_url", c.config.PortalOrigin+"/account/billing")
	if customerID != "" {
		if err := validID(customerID); err != nil {
			return "", "", err
		}
		form.Set("customer", customerID)
	}
	var session struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := c.call(ctx, http.MethodPost, "/v1/checkout/sessions", form, checkoutKey(accountID, interval, customerID, price, generation, c.now()), &session); err != nil {
		var apiErr *APIError
		if customerID != "" && errors.As(err, &apiErr) && apiErr.Code == "resource_missing" && apiErr.Param == "customer" {
			return "", "", billing.ErrCustomerGone
		}
		return "", "", err
	}
	if err := validID(session.ID); err != nil {
		return "", "", err
	}
	link, err := checkedURL(session.URL)
	return session.ID, link, err
}

func (c *Client) CreatePortalSession(ctx context.Context, customerID string) (string, error) {
	if err := validID(customerID); err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("customer", customerID)
	form.Set("return_url", c.config.PortalOrigin+"/account/billing")
	key, err := randomKey()
	if err != nil {
		return "", err
	}
	var session struct {
		URL string `json:"url"`
	}
	if err := c.call(ctx, http.MethodPost, "/v1/billing_portal/sessions", form, "sesame-portal-"+key, &session); err != nil {
		return "", err
	}
	return checkedURL(session.URL)
}

type subscriptionObject struct {
	ID                string            `json:"id"`
	Object            string            `json:"object"`
	Status            string            `json:"status"`
	Livemode          bool              `json:"livemode"`
	Customer          json.RawMessage   `json:"customer"`
	CancelAtPeriodEnd bool              `json:"cancel_at_period_end"`
	StartDate         int64             `json:"start_date"`
	LatestInvoice     json.RawMessage   `json:"latest_invoice"`
	Metadata          map[string]string `json:"metadata"`
	Items             struct {
		Data []struct {
			CurrentPeriodStart int64 `json:"current_period_start"`
			CurrentPeriodEnd   int64 `json:"current_period_end"`
			Price              struct {
				ID string `json:"id"`
			} `json:"price"`
		} `json:"data"`
	} `json:"items"`
}

func (c *Client) view(object subscriptionObject) (billing.SubscriptionView, error) {
	if object.Livemode != c.config.Live {
		return billing.SubscriptionView{}, errModeMismatch
	}
	view := billing.SubscriptionView{
		SubscriptionID:    object.ID,
		CustomerID:        idOf(object.Customer),
		AccountID:         object.Metadata["sesame_account"],
		Status:            object.Status,
		CancelAtPeriodEnd: object.CancelAtPeriodEnd,
		LatestInvoiceID:   idOf(object.LatestInvoice),
	}
	if object.StartDate > 0 {
		view.StartedAt = time.Unix(object.StartDate, 0).UTC()
	}
	if len(object.Items.Data) > 0 {
		item := object.Items.Data[0]
		view.PriceID = item.Price.ID
		if item.CurrentPeriodEnd > 0 {
			view.CurrentPeriodEnd = time.Unix(item.CurrentPeriodEnd, 0).UTC()
		}
		if item.CurrentPeriodStart > 0 {
			view.FailedAt = time.Unix(item.CurrentPeriodStart, 0).UTC()
		}
	}
	var invoice struct {
		StatusTransitions struct {
			FinalizedAt int64 `json:"finalized_at"`
		} `json:"status_transitions"`
	}
	if json.Unmarshal(object.LatestInvoice, &invoice) == nil && invoice.StatusTransitions.FinalizedAt > 0 {
		view.FailedAt = time.Unix(invoice.StatusTransitions.FinalizedAt, 0).UTC()
	}
	if view.CustomerID != "" && validID(view.CustomerID) != nil {
		return billing.SubscriptionView{}, failure("the Stripe customer id is not valid")
	}
	if view.PriceID != "" && validID(view.PriceID) != nil {
		return billing.SubscriptionView{}, failure("the Stripe price id is not valid")
	}
	return view, nil
}

func (c *Client) FetchSubscription(ctx context.Context, id string) (billing.SubscriptionView, error) {
	if err := validID(id); err != nil {
		return billing.SubscriptionView{}, err
	}
	var object subscriptionObject
	query := url.Values{}
	query.Set("expand[]", "latest_invoice")
	if err := c.call(ctx, http.MethodGet, "/v1/subscriptions/"+id, query, "", &object); err != nil {
		if missing(err) {
			return billing.SubscriptionView{}, billing.ErrSubscriptionGone
		}
		return billing.SubscriptionView{}, err
	}
	return c.view(object)
}

func (c *Client) CancelSubscription(ctx context.Context, id string) (billing.SubscriptionView, error) {
	if err := validID(id); err != nil {
		return billing.SubscriptionView{}, err
	}
	var object subscriptionObject
	if err := c.call(ctx, http.MethodDelete, "/v1/subscriptions/"+id, nil, "sesame-cancel-"+id, &object); err != nil {
		if missing(err) {
			return billing.SubscriptionView{}, billing.ErrSubscriptionGone
		}
		return billing.SubscriptionView{}, err
	}
	return c.view(object)
}

func (c *Client) CheckoutCountry(ctx context.Context, sessionID string) (string, string, error) {
	var session struct {
		Livemode        bool   `json:"livemode"`
		Status          string `json:"status"`
		CustomerDetails struct {
			Address struct {
				Country string `json:"country"`
			} `json:"address"`
		} `json:"customer_details"`
	}
	if err := c.fetch(ctx, "/v1/checkout/sessions/", sessionID, nil, &session); err != nil {
		if missing(err) {
			return "", billing.SessionMissing, nil
		}
		return "", "", err
	}
	if session.Livemode != c.config.Live {
		return "", "", errModeMismatch
	}
	return session.CustomerDetails.Address.Country, session.Status, nil
}

func (c *Client) ExpireCheckoutSession(ctx context.Context, id string) error {
	if err := validID(id); err != nil {
		return err
	}
	var session struct {
		Status string `json:"status"`
	}
	err := c.call(ctx, http.MethodPost, "/v1/checkout/sessions/"+id+"/expire", url.Values{}, "sesame-expire-"+id, &session)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusBadRequest || apiErr.Status == http.StatusNotFound) {
		return nil
	}
	return err
}

func (c *Client) LatestInvoice(ctx context.Context, subscriptionID string) (billing.Invoice, error) {
	if err := validID(subscriptionID); err != nil {
		return billing.Invoice{}, err
	}
	var object struct {
		Livemode bool `json:"livemode"`
		Items    struct {
			Data []struct {
				CurrentPeriodEnd int64 `json:"current_period_end"`
			} `json:"data"`
		} `json:"items"`
		LatestInvoice struct {
			ID                string `json:"id"`
			Livemode          bool   `json:"livemode"`
			Status            string `json:"status"`
			AmountPaid        int64  `json:"amount_paid"`
			Currency          string `json:"currency"`
			StatusTransitions struct {
				PaidAt int64 `json:"paid_at"`
			} `json:"status_transitions"`
		} `json:"latest_invoice"`
	}
	query := url.Values{}
	query.Set("expand[]", "latest_invoice")
	if err := c.call(ctx, http.MethodGet, "/v1/subscriptions/"+subscriptionID, query, "", &object); err != nil {
		if missing(err) {
			return billing.Invoice{}, billing.ErrSubscriptionGone
		}
		return billing.Invoice{}, err
	}
	latest := object.LatestInvoice
	if object.Livemode != c.config.Live || (latest.ID != "" && latest.Livemode != c.config.Live) {
		return billing.Invoice{}, errModeMismatch
	}
	if latest.ID == "" {
		return billing.Invoice{}, nil
	}
	if err := validID(latest.ID); err != nil {
		return billing.Invoice{}, err
	}
	if !currencyPattern.MatchString(latest.Currency) {
		return billing.Invoice{}, failure("the Stripe currency is not valid")
	}
	invoice := billing.Invoice{ID: latest.ID, Status: latest.Status, AmountPaid: latest.AmountPaid, Currency: latest.Currency}
	if latest.StatusTransitions.PaidAt > 0 {
		invoice.PaidAt = time.Unix(latest.StatusTransitions.PaidAt, 0).UTC()
	}
	if len(object.Items.Data) > 0 && object.Items.Data[0].CurrentPeriodEnd > 0 {
		invoice.PeriodEnd = time.Unix(object.Items.Data[0].CurrentPeriodEnd, 0).UTC()
	}
	if invoice.Status != "paid" {
		return invoice, nil
	}
	refunded, disputed, payments, err := c.invoiceCharge(ctx, latest.ID)
	if err != nil {
		return billing.Invoice{}, err
	}
	invoice.RefundedMinor = refunded
	invoice.Disputed = disputed
	invoice.RefundablePayments = payments
	return invoice, nil
}

func (c *Client) invoiceCharge(ctx context.Context, invoiceID string) (int64, bool, int, error) {
	query := url.Values{}
	query.Set("invoice", invoiceID)
	query.Set("limit", "10")
	var payments struct {
		Data []struct {
			Status  string `json:"status"`
			Payment struct {
				PaymentIntent json.RawMessage `json:"payment_intent"`
			} `json:"payment"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/invoice_payments", query, "", &payments); err != nil {
		return 0, false, 0, err
	}
	var refunded int64
	disputed := false
	count := 0
	for _, payment := range payments.Data {
		intent := idOf(payment.Payment.PaymentIntent)
		if payment.Status != "paid" || intent == "" {
			continue
		}
		var object struct {
			Livemode     bool `json:"livemode"`
			LatestCharge struct {
				AmountRefunded int64 `json:"amount_refunded"`
				Disputed       bool  `json:"disputed"`
			} `json:"latest_charge"`
		}
		expand := url.Values{}
		expand.Set("expand[]", "latest_charge")
		if err := c.fetch(ctx, "/v1/payment_intents/", intent, expand, &object); err != nil {
			return 0, false, 0, err
		}
		if object.Livemode != c.config.Live {
			return 0, false, 0, errModeMismatch
		}
		refunded += object.LatestCharge.AmountRefunded
		disputed = disputed || object.LatestCharge.Disputed
		count++
	}
	return refunded, disputed, count, nil
}

const adminInvoiceCount = 5

func (c *Client) RecentInvoices(ctx context.Context, subscriptionID string) ([]billing.InvoiceSummary, error) {
	if err := validID(subscriptionID); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("subscription", subscriptionID)
	query.Set("limit", strconv.Itoa(adminInvoiceCount))
	var page struct {
		Data []struct {
			ID                string `json:"id"`
			Number            string `json:"number"`
			Livemode          bool   `json:"livemode"`
			Status            string `json:"status"`
			AmountDue         int64  `json:"amount_due"`
			AmountPaid        int64  `json:"amount_paid"`
			Currency          string `json:"currency"`
			Created           int64  `json:"created"`
			StatusTransitions struct {
				PaidAt int64 `json:"paid_at"`
			} `json:"status_transitions"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/invoices", query, "", &page); err != nil {
		if errors.Is(err, errUnreadableAnswer) {
			return nil, ErrInvalidInvoice
		}
		return nil, err
	}
	invoices := make([]billing.InvoiceSummary, 0, len(page.Data))
	for _, item := range page.Data {
		if item.Livemode != c.config.Live {
			return nil, errModeMismatch
		}
		if err := validID(item.ID); err != nil {
			return nil, ErrInvalidInvoice
		}
		if !currencyPattern.MatchString(item.Currency) || !invoiceNumberPattern.MatchString(item.Number) || !invoiceStatusPattern.MatchString(item.Status) {
			return nil, ErrInvalidInvoice
		}
		invoice := billing.InvoiceSummary{ID: item.ID, Number: item.Number, Status: item.Status, AmountDue: item.AmountDue, AmountPaid: item.AmountPaid, Currency: item.Currency, Created: time.Unix(item.Created, 0).UTC()}
		if item.StatusTransitions.PaidAt > 0 {
			invoice.PaidAt = time.Unix(item.StatusTransitions.PaidAt, 0).UTC()
		}
		invoices = append(invoices, invoice)
		if len(invoices) == adminInvoiceCount {
			break
		}
	}
	return invoices, nil
}

func (c *Client) RefundLatestPayment(ctx context.Context, subscriptionID string) error {
	if err := validID(subscriptionID); err != nil {
		return err
	}
	var object subscriptionObject
	if err := c.call(ctx, http.MethodGet, "/v1/subscriptions/"+subscriptionID, nil, "", &object); err != nil {
		if missing(err) {
			return billing.ErrSubscriptionGone
		}
		return err
	}
	if object.Livemode != c.config.Live {
		return errModeMismatch
	}
	invoiceID := idOf(object.LatestInvoice)
	if invoiceID == "" {
		return nil
	}
	if err := validID(invoiceID); err != nil {
		return err
	}
	return c.refundInvoice(ctx, invoiceID)
}

const maxInvoicePages = 10

func (c *Client) RefundInvoicesPaidSince(ctx context.Context, subscriptionID string, since time.Time) error {
	if err := validID(subscriptionID); err != nil {
		return err
	}
	after := ""
	for range maxInvoicePages {
		query := url.Values{}
		query.Set("subscription", subscriptionID)
		query.Set("status", "paid")
		query.Set("limit", "100")
		if after != "" {
			query.Set("starting_after", after)
		}
		var invoices struct {
			HasMore bool `json:"has_more"`
			Data    []struct {
				ID       string `json:"id"`
				Livemode bool   `json:"livemode"`
				Paid     struct {
					PaidAt int64 `json:"paid_at"`
				} `json:"status_transitions"`
				Parent struct {
					SubscriptionDetails struct {
						Subscription json.RawMessage `json:"subscription"`
					} `json:"subscription_details"`
				} `json:"parent"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, "/v1/invoices", query, "", &invoices); err != nil {
			if missing(err) {
				return billing.ErrSubscriptionGone
			}
			return err
		}
		for _, invoice := range invoices.Data {
			if invoice.Livemode != c.config.Live {
				return errModeMismatch
			}
			after = invoice.ID
			if idOf(invoice.Parent.SubscriptionDetails.Subscription) != subscriptionID || invoice.Paid.PaidAt < since.Unix() {
				continue
			}
			if err := c.refundInvoice(ctx, invoice.ID); err != nil {
				return err
			}
		}
		if !invoices.HasMore || len(invoices.Data) == 0 {
			return nil
		}
	}
	slog.Warn("Sesame billing stopped refunding renewals after its page limit, and older invoices of this subscription were not checked", "count", maxInvoicePages*100)
	return nil
}

func (c *Client) refundInvoice(ctx context.Context, invoiceID string) error {
	if err := validID(invoiceID); err != nil {
		return err
	}
	query := url.Values{}
	query.Set("invoice", invoiceID)
	query.Set("limit", "10")
	var payments struct {
		Data []struct {
			Status  string `json:"status"`
			Payment struct {
				PaymentIntent json.RawMessage `json:"payment_intent"`
			} `json:"payment"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/invoice_payments", query, "", &payments); err != nil {
		return err
	}
	for _, payment := range payments.Data {
		intent := idOf(payment.Payment.PaymentIntent)
		if payment.Status != "paid" || intent == "" {
			continue
		}
		if err := validID(intent); err != nil {
			return err
		}
		form := url.Values{}
		form.Set("payment_intent", intent)
		var refund struct {
			ID string `json:"id"`
		}
		err := c.call(ctx, http.MethodPost, "/v1/refunds", form, "sesame-refund-"+invoiceID, &refund)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code == "charge_already_refunded" {
			return nil
		}
		return err
	}
	return nil
}
