package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"usesesame.app/backend/internal/authkit"
)

const (
	StatusIncomplete        = "incomplete"
	StatusIncompleteExpired = "incomplete_expired"
	StatusTrialing          = "trialing"
	StatusActive            = "active"
	StatusPastDue           = "past_due"
	StatusCanceled          = "canceled"
	StatusUnpaid            = "unpaid"
	StatusPaused            = "paused"
)

const (
	ActiveMargin     = 24 * time.Hour
	GracePeriod      = 72 * time.Hour
	eventRetention   = 30 * 24 * time.Hour
	boundCancelLimit = 7 * 24 * time.Hour
	syncProduct      = "sync"
)

var (
	ErrUnknownStatus    = errors.New("the provider reported a subscription status this server does not know")
	ErrBindingConflict  = errors.New("the subscription or customer is bound to another account")
	ErrAccountNotFound  = errors.New("the account does not exist")
	ErrSubscriptionGone = errors.New("the provider has no such subscription")
	ErrCustomerGone     = errors.New("the provider has no such customer")
)

type SubscriptionView struct {
	SubscriptionID    string
	CustomerID        string
	AccountID         string
	Status            string
	PriceID           string
	CurrentPeriodEnd  time.Time
	CancelAtPeriodEnd bool
	LatestInvoiceID   string
	FailedAt          time.Time
	StartedAt         time.Time
}

type Provider interface {
	Name() string
	FetchSubscription(context.Context, string) (SubscriptionView, error)
	CancelSubscription(context.Context, string) (SubscriptionView, error)
	RefundLatestPayment(context.Context, string) error
	ExpireCheckoutSession(context.Context, string) error
	CheckoutCountry(context.Context, string) (string, string, error)
	RefundInvoicesPaidSince(context.Context, string, time.Time) error
	ListSubscriptions(context.Context, string, string) ([]ListedSubscription, string, error)
	CheckoutSessionOf(context.Context, string) (string, error)
}

type ListedSubscription struct {
	ID        string
	AccountID string
	Status    string
}

type Store struct {
	db      *sql.DB
	now     func() time.Time
	prices  map[string]string
	retired map[string]bool
	live    bool
	text    *authkit.TextSealer

	discoveryMu       sync.Mutex
	discoveryAfter    time.Time
	discoveryFailures int
	discoveryStatus   int
	discoveryCursor   string
	discoveryBudget   time.Duration
	discoveryIgnored  map[string]time.Time
}

func NewStore(db *sql.DB, entitlingPrices ...string) *Store {
	prices := make(map[string]string, len(entitlingPrices))
	for _, price := range entitlingPrices {
		if price != "" {
			prices[price] = syncProduct
		}
	}
	return &Store{db: db, now: func() time.Time { return time.Now().UTC() }, prices: prices, retired: map[string]bool{}, discoveryBudget: defaultDiscoveryBudget}
}

func (s *Store) WithProductPrices(product string, priceIDs ...string) *Store {
	if product == "" {
		return s
	}
	for _, price := range priceIDs {
		if price != "" {
			s.prices[price] = product
		}
	}
	return s
}

func (s *Store) WithTextSealer(sealer *authkit.TextSealer) *Store {
	s.text = sealer
	return s
}

func (s *Store) WithLiveMode(live bool) *Store {
	s.live = live
	return s
}

func (s *Store) WithRetiredPrices(priceIDs ...string) *Store {
	for _, price := range priceIDs {
		if price != "" {
			s.retired[price] = true
		}
	}
	return s
}

func (s *Store) productFor(priceID string) (string, bool) {
	if s.retired[priceID] {
		return "", false
	}
	product, ok := s.prices[priceID]
	return product, ok && product != ""
}

func SafeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "the operation ran out of time"
	}
	var described interface{ SafeDescription() string }
	if errors.As(err, &described) {
		return described.SafeDescription()
	}
	var database interface{ SQLState() string }
	if errors.As(err, &database) {
		return "database error SQLSTATE " + database.SQLState()
	}
	for _, known := range []error{ErrUnknownStatus, ErrBindingConflict, ErrAccountNotFound, ErrSubscriptionGone, ErrCustomerGone, sql.ErrNoRows, sql.ErrTxDone, sql.ErrConnDone} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "the operation failed"
}

var euCountries = map[string]bool{
	"AT": true, "BE": true, "BG": true, "CY": true, "CZ": true, "DE": true, "DK": true, "EE": true, "ES": true,
	"FI": true, "FR": true, "GR": true, "HR": true, "HU": true, "IE": true, "IT": true, "LT": true, "LU": true,
	"LV": true, "MT": true, "NL": true, "PL": true, "PT": true, "RO": true, "SE": true, "SI": true, "SK": true,
}

const (
	SessionComplete = "complete"
	SessionExpired  = "expired"
	SessionMissing  = "missing"
)

func sessionDecided(status string, view SubscriptionView) bool {
	return status == SessionComplete || ((status == SessionExpired || status == SessionMissing) && live(view.Status))
}

func SellsTo(country string) bool {
	return euCountries[country]
}

func knownStatus(status string) bool {
	switch status {
	case StatusIncomplete, StatusIncompleteExpired, StatusTrialing, StatusActive, StatusPastDue, StatusCanceled, StatusUnpaid, StatusPaused:
		return true
	}
	return false
}

func paying(status string) bool {
	return status == StatusActive || status == StatusTrialing
}

func live(status string) bool {
	return paying(status) || status == StatusPastDue
}

func finished(status string) bool {
	return status == StatusCanceled || status == StatusIncompleteExpired
}

func newID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func nullTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.UTC()
}

func sameTime(stored sql.NullTime, value time.Time) bool {
	if value.IsZero() {
		return !stored.Valid
	}
	return stored.Valid && stored.Time.Equal(value)
}
