package stripe

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

const (
	LivePhrase     = "charge-real-cards"
	DefaultAPIBase = "https://api.stripe.com"
	APIVersion     = "2026-11-18.endive"
)

var (
	keyPattern           = regexp.MustCompile(`^(sk|rk)_(test|live)_[A-Za-z0-9]{1,250}$`)
	webhookPattern       = regexp.MustCompile(`^whsec_[A-Za-z0-9]{1,250}$`)
	pricePattern         = regexp.MustCompile(`^price_[A-Za-z0-9]{1,250}$`)
	idPattern            = regexp.MustCompile(`^[A-Za-z0-9_]{1,255}$`)
	paramPattern         = regexp.MustCompile(`^[A-Za-z0-9_\[\]]{1,128}$`)
	currencyPattern      = regexp.MustCompile(`^[a-z]{3}$`)
	invoiceNumberPattern = regexp.MustCompile(`^[A-Za-z0-9-]{0,64}$`)
	invoiceStatusPattern = regexp.MustCompile(`^(draft|open|paid|uncollectible|void)$`)
)

type Config struct {
	SecretKey     string
	WebhookSecret string
	PriceMonthly  string
	PriceYearly   string
	Live          bool
	APIBase       string
	PortalOrigin  string
	RetiredPrices []string
}

func ConfigFromEnvironment(getenv func(string) string, portalOrigin string) (Config, bool, error) {
	key := strings.TrimSpace(getenv("SESAME_STRIPE_SECRET_KEY"))
	config := Config{
		SecretKey:     key,
		WebhookSecret: strings.TrimSpace(getenv("SESAME_STRIPE_WEBHOOK_SECRET")),
		PriceMonthly:  strings.TrimSpace(getenv("SESAME_STRIPE_PRICE_MONTHLY")),
		PriceYearly:   strings.TrimSpace(getenv("SESAME_STRIPE_PRICE_YEARLY")),
		APIBase:       DefaultAPIBase,
		PortalOrigin:  strings.TrimSuffix(strings.TrimSpace(portalOrigin), "/"),
	}
	livePhrase := getenv("SESAME_BILLING_LIVE")
	if key == "" {
		if config.WebhookSecret != "" || config.PriceMonthly != "" || config.PriceYearly != "" || livePhrase != "" {
			return Config{}, false, errors.New("SESAME_STRIPE_SECRET_KEY is empty while other billing settings are set; set all of them or none")
		}
		return Config{}, false, nil
	}
	if !keyPattern.MatchString(key) {
		return Config{}, false, errors.New("SESAME_STRIPE_SECRET_KEY must be a Stripe secret or restricted key that starts with sk_test_, rk_test_, sk_live_ or rk_live_")
	}
	config.Live = strings.Contains(key[:8], "_live_")
	switch {
	case config.Live && livePhrase != LivePhrase:
		return Config{}, false, errors.New("SESAME_STRIPE_SECRET_KEY is a live key, so the server refuses to start unless SESAME_BILLING_LIVE is set to the phrase in DEPLOYMENT.md")
	case !config.Live && livePhrase != "":
		return Config{}, false, errors.New("SESAME_BILLING_LIVE is set but SESAME_STRIPE_SECRET_KEY is a test key; use a live key or clear SESAME_BILLING_LIVE")
	}
	if !webhookPattern.MatchString(config.WebhookSecret) {
		return Config{}, false, errors.New("SESAME_STRIPE_WEBHOOK_SECRET must be the endpoint signing secret that starts with whsec_")
	}
	if !pricePattern.MatchString(config.PriceMonthly) || !pricePattern.MatchString(config.PriceYearly) || config.PriceMonthly == config.PriceYearly {
		return Config{}, false, errors.New("SESAME_STRIPE_PRICE_MONTHLY and SESAME_STRIPE_PRICE_YEARLY must be two different Stripe price ids that start with price_")
	}
	if err := validPortalOrigin(config.PortalOrigin, config.Live); err != nil {
		return Config{}, false, err
	}
	for _, raw := range strings.Split(getenv("SESAME_STRIPE_RETIRED_PRICES"), ",") {
		price := strings.TrimSpace(raw)
		if price == "" {
			continue
		}
		if !pricePattern.MatchString(price) || price == config.PriceMonthly || price == config.PriceYearly {
			return Config{}, false, errors.New("SESAME_STRIPE_RETIRED_PRICES must list Stripe price ids that start with price_ and are not the configured prices")
		}
		config.RetiredPrices = append(config.RetiredPrices, price)
	}
	return config, true, nil
}

func (c Config) mode() string {
	if c.Live {
		return "live"
	}
	return "test"
}

func validPortalOrigin(origin string, live bool) error {
	refusal := errors.New("billing needs SESAME_WEB_ORIGIN to be the HTTPS account portal origin, or plain HTTP on localhost or a loopback address with a test key")
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return refusal
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		host := parsed.Hostname()
		if !live && (host == "localhost" || host == "127.0.0.1" || host == "::1") {
			return nil
		}
	}
	return refusal
}
