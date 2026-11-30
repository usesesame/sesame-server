package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
)

func bootstrapBilling(t *testing.T, env *syncHostEnv, session string) bool {
	t.Helper()
	recorder := env.web(http.MethodGet, "/v1/account/bootstrap", session, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	value, present := body.Capabilities["billing"]
	if !present {
		t.Fatalf("bootstrap capabilities have no billing field: %s", recorder.Body.String())
	}
	enabled, isBool := value.(bool)
	if !isBool {
		t.Fatalf("capabilities.billing = %#v, want a boolean", value)
	}
	return enabled
}

func TestBootstrapSaysBillingIsAvailableWhenTheBillingRoutesExist(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("bootstrap-billing-on")
	if !bootstrapBilling(t, env.syncHostEnv, session) {
		t.Fatalf("bootstrap says billing is off for %s while the billing routes exist", account.id)
	}
	if plan := env.web(http.MethodGet, "/v1/account/billing", session, nil); plan.Code != http.StatusOK {
		t.Fatalf("billing state = %d while bootstrap says billing is on", plan.Code)
	}
}

func TestBootstrapSaysBillingIsOffWithoutBillingOrUnderTheOperatorProfile(t *testing.T) {
	fake := newFakeStripe(t)
	for name, option := range map[string]func(*Config){
		"project without a key": func(config *Config) { config.DeploymentProfile = DeploymentProfileProject },
		"operator with a Stripe client": func(config *Config) {
			config.DeploymentProfile = DeploymentProfileOperator
			config.Stripe = fake.client(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := newSyncHostEnv(t, option, func(config *Config) {
				config.Billing = billing.NewStore(config.Accounts.(*accounts.PostgresStore).DB())
			})
			off := env.newAccount("bootstrap-billing-off-"+strings.ReplaceAll(name, " ", "-"), false)
			session := env.webSession(off.id)
			if bootstrapBilling(t, env, session) {
				t.Fatalf("bootstrap says billing is on with %s", name)
			}
			if plan := env.web(http.MethodGet, "/v1/account/billing", session, nil); plan.Code != http.StatusNotFound {
				t.Fatalf("billing state = %d while bootstrap says billing is off", plan.Code)
			}
		})
	}
	if len(fake.requests) != 0 {
		t.Fatalf("Stripe was called %d times while billing was off", len(fake.requests))
	}
}

func TestAdminUserDetailListsSyncLicencesWithTheirSourceAndNoProviderReference(t *testing.T) {
	env := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
	account := env.newAccount("admin-detail-licences", false)
	ctx := context.Background()
	ends := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	graceEnds := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	for _, row := range []struct {
		id, product, status, source, receipt string
		expires, grace                       any
	}{
		{account.id + "-manual", "sync", "active", "manual", "admin:fictional-admin", ends, nil},
		{account.id + "-billing", "sync", "grace_period", "billing", "sub_fictionalCanary0001", ends, graceEnds},
		{account.id + "-old", "sync", "revoked", "manual", "admin:fictional-admin", nil, nil},
		{account.id + "-desktop", "desktop", "active", "manual", "receipt_fictionalOther", nil, nil},
	} {
		if _, err := env.db.ExecContext(ctx, `INSERT INTO sesame_licences (id, account_id, product, status, source, receipt_reference, expires_at, grace_ends_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, row.id, account.id, row.product, row.status, row.source, row.receipt, row.expires, row.grace); err != nil {
			t.Fatalf("seed %s: %v", row.id, err)
		}
	}
	reader := env.seedAdmin("admin-detail-readonly", adminstore.RoleReadonly)
	recorder := env.adminCall(reader, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+account.id, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("user detail = %d %s", recorder.Code, recorder.Body.String())
	}
	raw := recorder.Body.String()
	for _, secret := range []string{"sub_fictionalCanary0001", "receipt_fictionalOther", "admin:fictional-admin", "receipt"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the user detail carries %q: %s", secret, raw)
		}
	}
	var body struct {
		User struct {
			Licences []struct {
				ID          string     `json:"id"`
				Product     string     `json:"product"`
				Source      string     `json:"source"`
				Status      string     `json:"status"`
				IssuedAt    time.Time  `json:"issuedAt"`
				ExpiresAt   *time.Time `json:"expiresAt"`
				GraceEndsAt *time.Time `json:"graceEndsAt"`
			} `json:"licences"`
		} `json:"user"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	licences := body.User.Licences
	if len(licences) != 3 {
		t.Fatalf("user detail lists %d licences, want the three Sync ones: %s", len(licences), raw)
	}
	byID := map[string]int{}
	for index, licence := range licences {
		if licence.Product != "sync" {
			t.Fatalf("licence %s is for %q", licence.ID, licence.Product)
		}
		if licence.IssuedAt.IsZero() {
			t.Fatalf("licence %s has no issue time", licence.ID)
		}
		byID[licence.ID] = index
	}
	if licences[len(licences)-1].ID != account.id+"-old" {
		t.Fatalf("the ended licence is not listed after the live ones: %+v", licences)
	}
	manual := licences[byID[account.id+"-manual"]]
	if manual.Source != "manual" || manual.Status != "active" || manual.ExpiresAt == nil || !manual.ExpiresAt.Equal(ends) || manual.GraceEndsAt != nil {
		t.Fatalf("manual licence = %+v", manual)
	}
	paid := licences[byID[account.id+"-billing"]]
	if paid.Source != "billing" || paid.Status != "grace_period" || paid.GraceEndsAt == nil || !paid.GraceEndsAt.Equal(graceEnds) {
		t.Fatalf("billing licence = %+v", paid)
	}
	old := licences[byID[account.id+"-old"]]
	if old.Source != "manual" || old.Status != "revoked" || old.ExpiresAt != nil {
		t.Fatalf("ended licence = %+v", old)
	}

	empty := env.newAccount("admin-detail-no-licences", false)
	none := env.adminCall(reader, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+empty.id, nil)
	if none.Code != http.StatusOK || !strings.Contains(none.Body.String(), `"licences":[]`) {
		t.Fatalf("an account with no licence = %d %s", none.Code, none.Body.String())
	}
}
