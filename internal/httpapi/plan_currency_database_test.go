package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/product"
)

func TestPlansCarryTheirCurrencyAndTheAnnualPriceIsValidated(t *testing.T) {
	env := newSupportTestEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
	ctx := context.Background()
	if _, err := env.db.ExecContext(ctx, `
		INSERT INTO sesame_product_plans (id, name, price, annual_price, billing, description, available, includes)
		VALUES ('sync', 'Sesame Sync', '1.00', '10.00', 'monthly', 'Fictional plan for the currency test.', FALSE, '["Fictional"]')
		ON CONFLICT (id) DO NOTHING
	`); err != nil {
		t.Fatalf("seed the Sync plan: %v", err)
	}
	var original adminstore.Plan
	plans, err := env.adminStore.Plans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range plans {
		if plan.ID == "sync" {
			original = plan
		}
	}
	if original.ID == "" || original.Currency != "EUR" {
		t.Fatalf("the stored Sync plan = %+v, want currency EUR", original)
	}
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_product_plans SET annual_price = $2, price = $3 WHERE id = $1`, original.ID, original.AnnualPrice, original.Price); err != nil {
			t.Error(err)
		}
	})

	public := env.request(http.MethodGet, "/v1/plans", nil)
	var body struct {
		Plans []struct {
			ID       string `json:"id"`
			Currency string `json:"currency"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(public.Body.Bytes(), &body); err != nil || public.Code != http.StatusOK || len(body.Plans) == 0 {
		t.Fatalf("GET /v1/plans = %d %s", public.Code, public.Body.String())
	}
	for _, plan := range body.Plans {
		if plan.Currency != "EUR" {
			t.Fatalf("plan %s has currency %q", plan.ID, plan.Currency)
		}
	}
	for _, plan := range product.Plans() {
		if plan.Currency != "EUR" {
			t.Fatalf("the built-in plan %s has currency %q", plan.ID, plan.Currency)
		}
	}

	billing := env.seedAdmin(t, "plan-currency-billing", "plan-currency-billing@example.invalid", adminstore.RoleBilling)
	update := func(annual, currency string) int {
		input := map[string]any{"name": original.Name, "price": original.Price, "annualPrice": annual, "billing": original.Billing, "description": original.Description, "available": original.Available, "includes": original.Includes}
		if currency != "" {
			input["currency"] = currency
		}
		return env.adminRequest(t, billing, http.MethodPatch, "/v1/admin/plans/sync", input).Code
	}
	for _, bad := range []string{"ten", "10.000", "-1", "1e3", "10.00 EUR", "1234567.00"} {
		if status := update(bad, ""); status != http.StatusBadRequest {
			t.Fatalf("annualPrice %q = %d, want 400", bad, status)
		}
	}
	for _, bad := range []string{"eur", "EURO", "E1"} {
		if status := update("10.00", bad); status != http.StatusBadRequest {
			t.Fatalf("currency %q = %d, want 400", bad, status)
		}
	}
	if status := update("12.50", ""); status != http.StatusNoContent {
		t.Fatalf("a valid annual price = %d", status)
	}
	if status := update("", ""); status != http.StatusNoContent {
		t.Fatalf("an empty annual price = %d", status)
	}
	var currency string
	if err := env.db.QueryRowContext(ctx, `SELECT currency FROM sesame_product_plans WHERE id = 'sync'`).Scan(&currency); err != nil || currency != "EUR" {
		t.Fatalf("an update without a currency changed it to %q: %v", currency, err)
	}
}
