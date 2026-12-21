package azure

import (
	"net/http"
	"strings"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

func TestProtection(t *testing.T) {
	yes, no := true, false
	open, old, noAction, manyRules := network(), network(), network(), network(rule("192.0.2.1/32"), rule("198.51.100.0/24"))
	open["defaultAction"], old["defaultAction"] = "Allow", "deny"
	delete(noAction, "defaultAction")
	for name, tt := range map[string]struct {
		set  func(*fakeazure.Vault)
		want Protection
	}{
		"an old vault": {func(v *fakeazure.Vault) { v.Forgets, v.RBAC = true, nil }, Protection{SoftDelete: Off, Reach: Internet}},
		"as Microsoft advises": {
			func(v *fakeazure.Vault) {
				v.Protected, v.RBAC, v.PublicAccess, v.Network = true, &yes, "Disabled", manyRules
			},
			Protection{SoftDelete: On, Days: 90, PurgeProtection: true, Roles: true, Reach: Private, Trusted: true},
		},
		"days of its own": {func(v *fakeazure.Vault) { v.Keeps, v.RBAC = 7, &no }, Protection{SoftDelete: On, Days: 7, Reach: Internet}},
		"a firewall": {
			func(v *fakeazure.Vault) { v.PublicAccess, v.Network = "Enabled", manyRules },
			Protection{SoftDelete: On, Days: 90, Reach: Chosen, Addresses: 2, Subnets: 1, Trusted: true},
		},
		"an old firewall":  {func(v *fakeazure.Vault) { v.Network = old }, Protection{SoftDelete: On, Days: 90, Reach: Chosen, Subnets: 1, Trusted: true}},
		"lets everyone in": {func(v *fakeazure.Vault) { v.PublicAccess, v.Network = "enabled", open }, Protection{SoftDelete: On, Days: 90, Reach: Internet}},
		"says nothing":     {func(v *fakeazure.Vault) { v.Network = noAction }, Protection{SoftDelete: On, Days: 90, Reach: Internet}},
		"in a perimeter":   {func(v *fakeazure.Vault) { v.PublicAccess, v.Network = "SecuredByPerimeter", network() }, Protection{SoftDelete: On, Days: 90, Reach: Perimeter}},
		"something new":    {func(v *fakeazure.Vault) { v.PublicAccess, v.Network = "Sometimes", network() }, Protection{SoftDelete: On, Days: 90, Reach: Unclear}},
		// Without soft delete there is nothing that a purge could be kept from.
		"protected in vain": {func(v *fakeazure.Vault) { v.Forgets, v.Protected = true, true }, Protection{SoftDelete: Off, Reach: Internet}},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			tt.set(v)
			client, az, known := listed(t, v)
			got, err := client.Protection(t.Context(), known)
			if err != nil || got != tt.want {
				t.Errorf("got  %+v, %v\nwant %+v", got, err, tt.want)
			}
			if c := changes(az); len(c) != 0 {
				t.Errorf("sent %v", c)
			}
			// It is about the vault, and nothing in it is asked for.
			for _, r := range az.Requests() {
				if strings.Contains(r, " myvault ") {
					t.Errorf("asked the vault itself: %s", r)
				}
			}
		})
	}
}

// says has Azure answer the question about myvault with these words.
func says(az *fakeazure.Azure, answer string) {
	az.Change(func() {
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/vaults/myvault") {
				return false
			}
			_, _ = w.Write([]byte(answer))
			return true
		}
	})
}

// What the dialog says comes from these words of Azure's, so each is read as
// Microsoft describes it, and one that is not known here is not guessed at.
func TestProtectionInAzuresWords(t *testing.T) {
	client, az, known := listed(t, vault("myvault"))
	on := Protection{SoftDelete: On, Days: 90}
	with := func(p Protection, change func(*Protection)) Protection { change(&p); return p }
	for properties, want := range map[string]Protection{
		// Very old vaults do not say whether what is deleted can come back.
		`{}`:                               {Reach: Internet},
		`{"softDeleteRetentionInDays":30}`: {Reach: Internet},
		`{"enablePurgeProtection":true}`:   {PurgeProtection: true, Reach: Internet},
		`{"enableSoftDelete":false}`:       {SoftDelete: Off, Reach: Internet},
		`{"enableSoftDelete":true}`:        with(on, func(p *Protection) { p.Reach = Internet }),
		`{"enableSoftDelete":true,"softDeleteRetentionInDays":7,"enablePurgeProtection":true,"enableRbacAuthorization":true}`: {SoftDelete: On, Days: 7, PurgeProtection: true, Roles: true, Reach: Internet},
		// Microsoft's own services get past a firewall unless the vault says no.
		`{"enableSoftDelete":true,"publicNetworkAccess":"Disabled"}`:                                                         with(on, func(p *Protection) { p.Reach, p.Trusted = Private, true }),
		`{"enableSoftDelete":true,"publicNetworkAccess":"disabled","networkAcls":{"bypass":"AzureServices"}}`:                with(on, func(p *Protection) { p.Reach, p.Trusted = Private, true }),
		`{"enableSoftDelete":true,"publicNetworkAccess":"DISABLED","networkAcls":{"bypass":"None"}}`:                         with(on, func(p *Protection) { p.Reach = Private }),
		`{"enableSoftDelete":true,"networkAcls":{"defaultAction":"Deny"}}`:                                                   with(on, func(p *Protection) { p.Reach, p.Trusted = Chosen, true }),
		`{"enableSoftDelete":true,"networkAcls":{"defaultAction":"DENY","bypass":"none","ipRules":[{"value":"192.0.2.1"}]}}`: with(on, func(p *Protection) { p.Reach, p.Addresses = Chosen, 1 }),
		// A rule for a virtual network names one subnet of it.
		`{"enableSoftDelete":true,"networkAcls":{"defaultAction":"Deny","virtualNetworkRules":[{"id":"/x/virtualNetworks/a/subnets/one"},{"id":"/x/virtualNetworks/a/subnets/two"}]}}`: with(on, func(p *Protection) { p.Reach, p.Subnets, p.Trusted = Chosen, 2, true }),
		`{"enableSoftDelete":true,"networkAcls":{"defaultAction":"allow","bypass":"None","ipRules":[{"value":"192.0.2.1"}]}}`:                                                          with(on, func(p *Protection) { p.Reach = Internet }),
		`{"enableSoftDelete":true,"publicNetworkAccess":"securedbyperimeter"}`:                                                                                                         with(on, func(p *Protection) { p.Reach = Perimeter }),
		// What Azure says in a way that is not known here is not called open.
		`{"enableSoftDelete":true,"networkAcls":{"defaultAction":"Audit"}}`:                                  with(on, func(p *Protection) { p.Reach = Unclear }),
		`{"enableSoftDelete":true,"publicNetworkAccess":"Sometimes","networkAcls":{"defaultAction":"Deny"}}`: with(on, func(p *Protection) { p.Reach = Unclear }),
	} {
		says(az, `{"name":"MyVault","properties":`+properties+`}`)
		if got, err := client.Protection(t.Context(), known); err != nil || got != want {
			t.Errorf("%s\ngot  %+v, %v\nwant %+v", properties, got, err, want)
		}
	}
}

func TestProtectionThatCannotBeRead(t *testing.T) {
	v := vault("myvault")
	client, az, known := listed(t, v)
	for _, answer := range []string{
		`{"name":"myvault","properties":{"enableSoftDelete":true,"networkAcls":{"defaultAction":"Deny","ipRules":"all of them"}}}`,
		`{"name":"myvault","properties":{"enableSoftDelete":true,"networkAcls":{"defaultAction":"Deny","virtualNetworkRules":{"id":"one"}}}}`,
		`{"name":"myvault","properties":{"networkAcls":{"defaultAction":["Deny"]}}}`,
		`{"name":"myvault","properties":{"networkAcls":{"bypass":7}}}`,
		// An answer that is not about the vault says nothing about it.
		`{}`,
		`{"properties":{"enableSoftDelete":true,"enablePurgeProtection":true,"enableRbacAuthorization":true,"publicNetworkAccess":"Disabled"}}`,
		`{"name":"another","properties":{"enableSoftDelete":true}}`,
	} {
		says(az, answer)
		if got, err := client.Protection(t.Context(), known); err == nil || got != (Protection{}) {
			t.Errorf("%s: got %+v, %v", answer, got, err)
		}
	}
	// Somebody who may use a vault need not be allowed to read how it is set up.
	az.Change(func() {
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/vaults/myvault") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"AuthorizationFailed","message":"The client does not have authorization to perform action 'Microsoft.KeyVault/vaults/read'."}}`))
			return true
		}
	})
	if got, err := client.Protection(t.Context(), known); err == nil || Explain(err).Reason != NotAllowed || got != (Protection{}) {
		t.Errorf("got %+v, %v", got, err)
	}
}
