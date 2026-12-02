package stripe

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"usesesame.app/backend/internal/billing"
)

type objectMode struct {
	Livemode bool `json:"livemode"`
}

func (c *Client) fetch(ctx context.Context, path, id string, query url.Values, target any) error {
	if err := validID(id); err != nil {
		return err
	}
	return c.call(ctx, http.MethodGet, path+id, query, "", target)
}

func (c *Client) ResolveEvent(ctx context.Context, event WebhookEvent) (billing.Event, error) {
	resolved := billing.Event{ID: event.ID, Type: event.Type}
	if event.ObjectID == "" {
		return resolved, nil
	}
	switch {
	case strings.HasPrefix(event.Type, "customer.subscription.") && event.ObjectKind == "subscription":
		resolved.SubscriptionID = event.ObjectID
	case strings.HasPrefix(event.Type, "invoice.") && event.ObjectKind == "invoice":
		subscription, err := c.invoiceSubscription(ctx, event.ObjectID)
		if err != nil {
			return billing.Event{}, err
		}
		resolved.SubscriptionID = subscription
	case strings.HasPrefix(event.Type, "checkout.session.") && event.ObjectKind == "checkout.session":
		var session struct {
			objectMode
			Subscription      json.RawMessage `json:"subscription"`
			ClientReferenceID string          `json:"client_reference_id"`
		}
		if err := c.fetch(ctx, "/v1/checkout/sessions/", event.ObjectID, nil, &session); err != nil {
			return billing.Event{}, err
		}
		if session.Livemode != c.config.Live {
			return billing.Event{}, errModeMismatch
		}
		resolved.SubscriptionID = idOf(session.Subscription)
		resolved.ReferenceAccountID = session.ClientReferenceID
		resolved.CheckoutSessionID = event.ObjectID
	case strings.HasPrefix(event.Type, "charge.dispute.") && event.ObjectKind == "dispute":
		var dispute struct {
			objectMode
			Status        string          `json:"status"`
			Charge        json.RawMessage `json:"charge"`
			PaymentIntent json.RawMessage `json:"payment_intent"`
		}
		if err := c.fetch(ctx, "/v1/disputes/", event.ObjectID, nil, &dispute); err != nil {
			return billing.Event{}, err
		}
		if dispute.Livemode != c.config.Live {
			return billing.Event{}, errModeMismatch
		}
		withdraws := dispute.Status == "needs_response" || dispute.Status == "under_review" || dispute.Status == "lost"
		return c.paymentEvent(ctx, resolved, idOf(dispute.PaymentIntent), idOf(dispute.Charge), withdraws, false)
	case (strings.HasPrefix(event.Type, "refund.") || strings.HasPrefix(event.Type, "charge.refund.")) && event.ObjectKind == "refund":
		var refund struct {
			objectMode
			Status        string          `json:"status"`
			Charge        json.RawMessage `json:"charge"`
			PaymentIntent json.RawMessage `json:"payment_intent"`
		}
		if err := c.fetch(ctx, "/v1/refunds/", event.ObjectID, nil, &refund); err != nil {
			return billing.Event{}, err
		}
		if refund.Livemode != c.config.Live {
			return billing.Event{}, errModeMismatch
		}
		if refund.Status == "failed" {
			slog.Error("Sesame billing saw a refund fail at Stripe, so a person must refund it another way", "count", 1)
		}
		counts := refund.Status == "succeeded" || refund.Status == "pending" || refund.Status == "requires_action"
		chargeID := idOf(refund.Charge)
		full := false
		paymentIntent := idOf(refund.PaymentIntent)
		if chargeID != "" {
			var charge struct {
				Refunded      bool            `json:"refunded"`
				PaymentIntent json.RawMessage `json:"payment_intent"`
			}
			if err := c.fetch(ctx, "/v1/charges/", chargeID, nil, &charge); err != nil {
				return billing.Event{}, err
			}
			full = charge.Refunded
			if paymentIntent == "" {
				paymentIntent = idOf(charge.PaymentIntent)
			}
		}
		return c.paymentEvent(ctx, resolved, paymentIntent, "", false, counts && full)
	case strings.HasPrefix(event.Type, "charge.") && event.ObjectKind == "charge":
		var charge struct {
			objectMode
			Refunded      bool            `json:"refunded"`
			PaymentIntent json.RawMessage `json:"payment_intent"`
		}
		if err := c.fetch(ctx, "/v1/charges/", event.ObjectID, nil, &charge); err != nil {
			return billing.Event{}, err
		}
		if charge.Livemode != c.config.Live {
			return billing.Event{}, errModeMismatch
		}
		return c.paymentEvent(ctx, resolved, idOf(charge.PaymentIntent), "", false, event.Type == "charge.refunded" && charge.Refunded)
	}
	return resolved, nil
}

func (c *Client) paymentEvent(ctx context.Context, resolved billing.Event, paymentIntent, chargeID string, dispute, fullRefund bool) (billing.Event, error) {
	if paymentIntent == "" && chargeID != "" {
		var charge struct {
			PaymentIntent json.RawMessage `json:"payment_intent"`
		}
		if err := c.fetch(ctx, "/v1/charges/", chargeID, nil, &charge); err != nil {
			return billing.Event{}, err
		}
		paymentIntent = idOf(charge.PaymentIntent)
	}
	if paymentIntent == "" {
		return resolved, nil
	}
	if err := validID(paymentIntent); err != nil {
		return billing.Event{}, err
	}
	query := url.Values{}
	query.Set("payment[type]", "payment_intent")
	query.Set("payment[payment_intent]", paymentIntent)
	query.Set("limit", "1")
	var payments struct {
		Data []struct {
			Invoice json.RawMessage `json:"invoice"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/invoice_payments", query, "", &payments); err != nil {
		return billing.Event{}, err
	}
	if len(payments.Data) == 0 {
		return resolved, nil
	}
	invoiceID := idOf(payments.Data[0].Invoice)
	if invoiceID == "" {
		return resolved, nil
	}
	subscription, err := c.invoiceSubscription(ctx, invoiceID)
	if err != nil {
		return billing.Event{}, err
	}
	resolved.SubscriptionID = subscription
	resolved.Reversal = dispute
	if fullRefund {
		resolved.RefundedInvoiceID = invoiceID
	}
	return resolved, nil
}

func (c *Client) invoiceSubscription(ctx context.Context, invoiceID string) (string, error) {
	var invoice struct {
		objectMode
		Parent struct {
			SubscriptionDetails struct {
				Subscription json.RawMessage `json:"subscription"`
			} `json:"subscription_details"`
		} `json:"parent"`
	}
	if err := c.fetch(ctx, "/v1/invoices/", invoiceID, nil, &invoice); err != nil {
		return "", err
	}
	if invoice.Livemode != c.config.Live {
		return "", errModeMismatch
	}
	return idOf(invoice.Parent.SubscriptionDetails.Subscription), nil
}
