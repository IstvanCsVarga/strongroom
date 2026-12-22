// Package demo makes up a company and its vaults, so that people can try
// Strongroom without Azure, and so that every state of the window can be seen.
package demo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

const (
	fabrikam = "22222222-2222-2222-2222-222222222222"
	lab      = "33333333-3333-3333-3333-333333333333"
)

// Auth signs the demo's only user in. Fabrikam wants to be asked first.
type Auth struct{ welcome atomic.Bool }

func (a *Auth) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if o.TenantID == fabrikam && !a.welcome.Load() {
		return azcore.AccessToken{}, &auth.SignInRequiredError{Request: o, Err: errors.New("Fabrikam requires multi-factor authentication")}
	}
	return fakeazure.Credential{}.GetToken(ctx, o)
}

func (a *Auth) FromCLI(ctx context.Context, tenant auth.TenantID) (*auth.Session, error) {
	return auth.Open(ctx, auth.MethodCLI, a, tenant)
}

func (a *Auth) Resume(ctx context.Context, _ auth.App, _ json.RawMessage, tenant auth.TenantID) (*auth.Session, error) {
	return auth.Open(ctx, auth.MethodBrowser, a, tenant)
}

// SignIn takes as long as somebody who is quick in the browser.
func (a *Auth) SignIn(ctx context.Context, _ auth.App, request policy.TokenRequestOptions, _ string) (*auth.Session, json.RawMessage, error) {
	select {
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if request.TenantID == fabrikam {
		a.welcome.Store(true)
	}
	s, err := auth.Open(ctx, auth.MethodBrowser, a, auth.TenantID(request.TenantID))
	return s, json.RawMessage(`{"username":"` + fakeazure.User + `"}`), err
}

func (a *Auth) SignOut(context.Context) error {
	a.welcome.Store(false)
	return nil
}

// Azure returns the company's vaults.
func Azure() *fakeazure.Azure {
	const (
		production  = "00000000-0000-0000-0000-000000000001"
		staging     = "00000000-0000-0000-0000-000000000002"
		development = "00000000-0000-0000-0000-000000000003"
		partner     = "00000000-0000-0000-0000-000000000004"
	)
	names := map[string]string{production: "Contoso Production", staging: "Contoso Staging", development: "Contoso Development"}
	yes, no := true, false
	vault := func(name, subscription, group string, change func(*fakeazure.Vault)) *fakeazure.Vault {
		v := &fakeazure.Vault{Name: name, Subscription: names[subscription], SubscriptionID: subscription, ResourceGroup: group, Location: "westeurope", RBAC: &yes}
		if subscription == development {
			v.Location = "northeurope" // with one region for all, nobody would see the filter by region do anything
		}
		if change != nil {
			change(v)
		}
		return v
	}

	a := fakeazure.New(
		// Production keeps what is deleted until its day.
		vault("payments-prod", production, "rg-payments-prod", func(v *fakeazure.Vault) { payments(v); v.Protected = true }),
		vault("web-prod", production, "rg-web-prod", web),
		vault("identity-prod", production, "rg-identity-prod", web),
		vault("data-platform-prod", production, "rg-data-prod", large),
		// The user has to activate a role before they can read this one. The
		// narrow role wants a reason, is not for a whole day's work and opens the
		// secrets only. Somebody has to approve the wide one, which opens the rest.
		// The one for the vault alone shows all that is in it, and no secret's value.
		vault("people-prod", production, "rg-people", func(v *fakeazure.Vault) {
			web(v)
			v.Refuse = fakeazure.NoRole
			v.Eligible = []*fakeazure.Eligible{
				{ID: "e3a9d4c1-6b2f-4d0a-b8c7-1f5e9a7d3c62", Role: fakeazure.Reader, Scope: v.ID(), Place: v.Name},
				{ID: "5c6f2a0e-7d1b-4b7e-9a57-2f0c3d1e8a41", Role: fakeazure.SecretsUser, Scope: "/subscriptions/" + production + "/resourceGroups/rg-people", Place: "rg-people", Reason: true, Longest: 4 * time.Hour},
				{ID: "b1d5c7f3-2e4a-4c8d-8f3b-6a9e0d2c4b75", Role: fakeazure.Administrator, Scope: "/subscriptions/" + production, Place: names[production], Until: time.Now().AddDate(0, 3, 0), Status: "PendingApproval"},
			}
		}),
		vault("finance-prod", production, "rg-finance", func(v *fakeazure.Vault) {
			web(v)
			v.Refuse, v.PublicAccess = fakeazure.Firewall, "Enabled"
			v.Network = map[string]any{"bypass": "AzureServices", "defaultAction": "Deny", "ipRules": []any{map[string]any{"value": "198.51.100.0/24"}}, "virtualNetworkRules": []any{}}
		}),
		vault("core-network-prod", production, "rg-network", func(v *fakeazure.Vault) { v.Refuse, v.PublicAccess = fakeazure.PrivateOnly, "Disabled" }),
		vault("billing-legacy", production, "rg-billing", func(v *fakeazure.Vault) { v.Refuse, v.RBAC = fakeazure.NoPolicy, &no }),
		// From before roles as well. Its access policies name a team and a
		// service, and not the user. But the user may change the vault, and so
		// can give themselves a policy.
		vault("invoices-legacy", production, "rg-billing", func(v *fakeazure.Vault) {
			web(v)
			v.Refuse, v.RBAC, v.Manages = fakeazure.NoPolicy, &no, []string{fakeazure.VaultContributor}
			v.Policies = []*fakeazure.Policy{
				{ObjectID: "3d9a6c1e-5b7f-4e2a-9c84-1f0b6d7a2e53", Permissions: map[string][]string{"secrets": {"get", "list", "set", "delete"}, "keys": {"get", "list"}, "certificates": {"get", "list"}}},
				{ObjectID: "a84e2f6b-0c3d-4a19-b7e5-9d2c1f8a6b40", Permissions: map[string][]string{"secrets": {"get"}}},
			}
		}),
		vault("reports-2019", production, "rg-billing", func(v *fakeazure.Vault) { v.Refuse, v.RBAC = fakeazure.Gone, nil }),
		vault("payments-stg", staging, "rg-payments-stg", func(v *fakeazure.Vault) { drifted(v); v.ReadOnly, v.Fixed = true, true }),
		vault("web-stg", staging, "rg-web-stg", web),
		vault("payments-dev", development, "rg-payments-dev", payments),
		vault("web-dev", development, "rg-web-dev", web),
		vault("sandbox", development, "rg-sandbox", nil),
		vault("shared-with-partner", partner, "rg-partner", web),
		// Opened by name only, because the user has no more than data roles.
		vault("build-agents", production, "rg-build", func(v *fakeazure.Vault) { web(v); v.Unlisted = true }),
		vault("fabrikam-shared", partner, "rg-shared", func(v *fakeazure.Vault) { web(v); v.Tenant, v.Unlisted = fabrikam, true }),
		vault("fabrikam-shop", partner, "rg-shop", func(v *fakeazure.Vault) { web(v); v.Tenant = fabrikam }),
	)
	a.Delay = 120 * time.Millisecond
	a.Propagation = 20 * time.Second // the real one takes minutes for a role, and less for an access policy
	a.Tenants = []map[string]string{
		{"tenantId": fakeazure.Tenant, "displayName": "Contoso", "defaultDomain": "contoso.com"},
		{"tenantId": fabrikam, "displayName": "Fabrikam", "defaultDomain": "fabrikam.com"},
		{"tenantId": lab, "displayName": "Contoso Lab", "defaultDomain": "contosolab.onmicrosoft.com"},
	}
	return a
}

var now = time.Now().Truncate(time.Second)

func days(n int) time.Time { return now.Add(time.Duration(n) * 24 * time.Hour) }

// made returns an object with a version from each of the given days ago.
func made(name, contentType string, value func() string, ago ...int) *fakeazure.Object {
	o := &fakeazure.Object{Name: name}
	for _, n := range ago {
		o.Versions = append(o.Versions, &fakeazure.Version{
			ID: fakeazure.VersionID(), Value: value(), ContentType: contentType, Created: days(-n), Updated: days(-n),
		})
	}
	return o
}

// with changes an object's newest version.
func with(o *fakeazure.Object, change func(v *fakeazure.Version)) *fakeazure.Object {
	change(o.Versions[len(o.Versions)-1])
	return o
}

func password() string { return "demo-" + rand.Text() }

func connection() string {
	return "Server=tcp:demo.example,1433;Database=orders;User ID=app;Password=" + password() + ";Encrypt=True"
}

func account() string {
	b, _ := json.MarshalIndent(map[string]any{
		"type": "service_account", "project": "contoso-demo", "client_email": "robot@contoso.example", "key": password(), "scopes": []string{"read", "write"},
	}, "", "  ")
	return string(b)
}

func payments(v *fakeazure.Vault) {
	v.Secrets = []*fakeazure.Object{
		with(made("stripe-api-key", "", password, 400, 220, 41), func(v *fakeazure.Version) {
			v.Tags = map[string]string{"owner": "payments-team", "rotation": "quarterly"}
			v.Expires = days(9)
		}),
		with(made("stripe-webhook-secret", "", password, 220), func(v *fakeazure.Version) { v.Tags = map[string]string{"owner": "payments-team"} }),
		made("orders-db-connection-string", "text/plain", connection, 612, 433, 301, 180, 62),
		made("orders-db-password", "text/plain", password, 612, 62),
		with(made("orders-db-password-old", "text/plain", password, 900), func(v *fakeazure.Version) { v.Disabled = true }),
		with(made("paypal-client-secret", "", password, 377), func(v *fakeazure.Version) { v.Expires = days(-12) }),
		made("paypal-client-id", "", password, 377),
		made("ledger-service-account", "application/json", account, 90),
		with(made("ledger-signing-seed", "", password, 5), func(v *fakeazure.Version) { v.NotBefore = days(2) }),
		made("kafka-sasl-password", "", password, 130, 12),
		made("kafka-sasl-username", "", func() string { return "payments" }, 130),
		made("redis-primary-key", "", password, 77),
		made("redis-secondary-key", "", password, 77),
		// A classic: pasted with a line break at the end.
		made("fraud-api-token", "", func() string { return password() + "\n" }, 33),
		with(made("bank-sftp-password", "", password, 250), func(v *fakeazure.Version) {
			v.Tags = map[string]string{"contact": "Zoë <zoe@contoso.example>", "note": "<b>Ask before changing.</b> The bank needs two days."}
			v.Expires = days(71)
		}),
		made("smtp-password", "", password, 501),
	}
	for name, ago := range map[string]int{"orders-db-password-2023": 3, "fraud-api-token-test": 41} {
		v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: made(name, "", password, 700), At: days(-ago)})
	}
	v.Keys = []*fakeazure.Object{
		key("card-data-encryption", 700, 335),
		with(key("receipt-signing", 150), func(v *fakeazure.Version) { v.Expires = days(215) }),
	}
	certificate(v, "pay-contoso-example", -340, 25)
	certificate(v, "bank-mutual-tls", -100, 265)
	// What was replaced, and deleted once nothing used it any more.
	v.DeletedKeys = append(v.DeletedKeys, &fakeazure.Deleted{Object: key("receipt-signing-2022", 900), At: days(-12)})
	certificate(v, "pay-contoso-example-2024", -700, -335)
	v.DeleteCertificate("pay-contoso-example-2024", days(-20))
}

// drifted is payments as staging has it: apart from the others in every way
// that a comparison of two vaults can find.
func drifted(v *fakeazure.Vault) {
	payments(v)
	newest := func(name string) *fakeazure.Version {
		o := v.Secrets[slices.IndexFunc(v.Secrets, func(o *fakeazure.Object) bool { return o.Name == name })]
		return o.Versions[len(o.Versions)-1]
	}
	newest("stripe-api-key").Expires = days(40)
	newest("stripe-webhook-secret").Tags = map[string]string{"owner": "payments-team", "stage": "staging"}
	newest("orders-db-password-old").Disabled = false
	newest("ledger-service-account").ContentType = ""
	// One that the others do not have yet, and one that it never got.
	v.Secrets = slices.DeleteFunc(v.Secrets, func(o *fakeazure.Object) bool { return o.Name == "ledger-signing-seed" })
	v.Secrets = append(v.Secrets, made("fraud-api-url", "", func() string { return "https://fraud.contoso.example/v2" }, 3))
}

func web(v *fakeazure.Vault) {
	v.Secrets = []*fakeazure.Object{
		made("session-cookie-key", "", password, 210, 29),
		made("cdn-purge-token", "", password, 365),
		made("search-admin-key", "", password, 48),
		made("analytics-write-key", "", password, 160),
		with(made("maps-api-key", "", password, 420), func(v *fakeazure.Version) { v.Disabled = true }),
		made("storage-connection-string", "text/plain", connection, 88),
	}
	v.Keys = []*fakeazure.Object{key("token-signing", 300, 120)}
	certificate(v, "www-contoso-example", -400, -35)
}

// large fills the vault that everybody has somewhere.
func large(v *fakeazure.Vault) {
	services := strings.Fields("airflow atlas billing-export catalog cdc-orders cdc-users clickstream databricks dbt events-hub fivetran flink forecast glue-legacy grafana ingest-api jupyter kafka-connect lake-prod lake-raw looker marquez metabase ml-features ml-serving notebooks pipelines power-bi presto privacy quality reports scheduler snowflake spark streams superset synapse trino warehouse")
	kinds := strings.Fields("admin-password api-token audit-token backup-key client-id client-secret connection-string db-host db-name db-password db-user deploy-token encryption-key event-hub-key git-token jdbc-url license-key metrics-token oauth-secret pager-key password-old proxy-password read-replica refresh-token root-ca sas-token service-principal smtp-password ssh-key storage-key webhook")
	for i, service := range services {
		for j, kind := range kinds {
			o := made(service+"-"+kind, "", password, 1+(i*31+j*17)%900)
			switch n := i*len(kinds) + j; {
			case n%97 == 5:
				o.Versions[0].Expires = days(-n % 60)
			case n%89 == 3:
				o.Versions[0].Expires = days(n % 30)
			case kind == "password-old":
				o.Versions[0].Disabled = true
			}
			v.Secrets = append(v.Secrets, o)
		}
	}
	slices.SortFunc(v.Secrets, func(a, b *fakeazure.Object) int { return strings.Compare(a.Name, b.Name) })
}

func key(name string, ago ...int) *fakeazure.Object {
	o := made(name, "", func() string { return "" }, ago...)
	for _, v := range o.Versions {
		v.Key = fakeazure.NewKey()
	}
	return o
}

func certificate(v *fakeazure.Vault, name string, from, to int) {
	v.AddCertificate(name, strings.ReplaceAll(name, "-", "."), days(from), days(to))
}
