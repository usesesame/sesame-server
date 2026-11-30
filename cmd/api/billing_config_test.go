package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"usesesame.app/backend/internal/httpapi"
)

func TestBillingStartsOnlyUnderTheProjectProfileAndNeverLogsItsSecrets(t *testing.T) {
	const key = "sk_test_startupCanaryFictional00000"
	const secret = "whsec_startupCanaryFictional0000000"
	values := map[string]string{
		"SESAME_STRIPE_SECRET_KEY":     key,
		"SESAME_STRIPE_WEBHOOK_SECRET": secret,
		"SESAME_STRIPE_PRICE_MONTHLY":  "price_fictionalMonthly",
		"SESAME_STRIPE_PRICE_YEARLY":   "price_fictionalYearly",
	}
	getenv := func(name string) string { return values[name] }
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	if client, err := stripeClientFromEnvironment(func(string) string { return "" }, "https://account.example.invalid", httpapi.DeploymentProfileProject); err != nil || client != nil {
		t.Fatalf("no key = %v %v", client, err)
	}
	if _, err := stripeClientFromEnvironment(getenv, "https://account.example.invalid", httpapi.DeploymentProfileOperator); err == nil {
		t.Fatalf("billing started under the operator profile")
	} else {
		slog.Error("Sesame API configuration is invalid", "error", err)
	}
	client, err := stripeClientFromEnvironment(getenv, "https://account.example.invalid", httpapi.DeploymentProfileProject)
	if err != nil || client == nil {
		t.Fatalf("project profile = %v %v", client, err)
	}
	slog.Info("Sesame billing is on", "provider", client.Summary())
	values["SESAME_STRIPE_SECRET_KEY"] = "sk_" + "live_startupCanaryFictional00000"
	if _, err := stripeClientFromEnvironment(getenv, "https://account.example.invalid", httpapi.DeploymentProfileProject); err == nil {
		t.Fatalf("a live key started without the phrase")
	} else {
		slog.Error("Sesame API configuration is invalid", "error", err)
	}
	for _, canary := range []string{"startupCanary", key, secret} {
		if strings.Contains(captured.String(), canary) {
			t.Fatalf("the startup log holds a secret: %s", captured.String())
		}
	}
}
