package fakeazure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

const (
	group = "bbbbbbbb-0000-0000-0000-000000000002"
	robot = "cccccccc-0000-0000-0000-000000000003"
	app   = "eeeeeeee-0000-0000-0000-000000000005" // not the one that the fake's user comes through
)

// old is a vault from before Azure had roles for what is in a vault.
func old(policies ...*Policy) *Vault {
	return &Vault{
		Name: "oldvault", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "rg", Refuse: NoPolicy, Policies: policies,
		Secrets: []*Object{{Name: "a", Versions: []*Version{{ID: strings.Repeat("a", 32), Value: "x"}}}},
		Deleted: []*Deleted{{Object: &Object{Name: "gone", Versions: []*Version{{ID: strings.Repeat("b", 32), Value: "x"}}}}},
	}
}

func entry(object string, secrets ...string) *Policy {
	return &Policy{ObjectID: object, Permissions: map[string][]string{"secrets": secrets}}
}

// ask sends a request as the fake's user and returns the status and what came
// back.
func ask(t *testing.T, a *Azure, method, url string, body any) (int, map[string]any) {
	t.Helper()
	return askAs(t, a, Credential{}, "", method, url, body)
}

// askAs is ask for somebody with these tokens, who comes from this tenant.
func askAs(t *testing.T, a *Azure, who Credential, tenant, method, url string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	token, err := who.GetToken(context.Background(), policy.TokenRequestOptions{TenantID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token.Token)
	resp, err := a.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&answer) // a yes can have no words
	return resp.StatusCode, answer
}

func manage(v *Vault, rest string) string {
	return "https://management.azure.com" + v.ID() + rest + "?api-version=2026-02-01"
}

func send(policies ...*Policy) map[string]any {
	for _, p := range policies {
		p.Tenant = Tenant
	}
	return map[string]any{"properties": map[string]any{"accessPolicies": policies}}
}

// entries is what the vault's access policies are, as "object: its secrets".
func entries(v *Vault) []string {
	var all []string
	for _, p := range v.Policies {
		who := p.ObjectID
		if p.Application != "" {
			who += " through " + p.Application
		}
		all = append(all, who+": "+strings.Join(p.Permissions["secrets"], " "))
	}
	return all
}

func TestAccessPolicies(t *testing.T) {
	for _, replaces := range []bool{false, true} {
		v := old(entry(group, "get", "list"), &Policy{ObjectID: ObjectID, Application: app, Permissions: map[string][]string{"secrets": {"purge"}}})
		a := New(v)
		a.ReplacesPolicies = replaces

		// The vault says which tenant it belongs to, and what its policies are.
		status, got := ask(t, a, http.MethodGet, manage(v, ""), nil)
		properties, _ := got["properties"].(map[string]any)
		policies, _ := properties["accessPolicies"].([]any)
		if status != http.StatusOK || properties["tenantId"] != Tenant || len(policies) != 2 || policies[0].(map[string]any)["tenantId"] != Tenant {
			t.Fatalf("got %d %v", status, got)
		}

		// A new entry comes after the others, which stay as they are.
		status, got = ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(ObjectID, "get")))
		want := []string{group + ": get list", ObjectID + " through " + app + ": purge", ObjectID + ": get"}
		if status != http.StatusCreated || !reflect.DeepEqual(entries(v), want) || got["id"] != v.ID()+"/accessPolicies/" {
			t.Fatalf("got %d %v, now %v", status, got, entries(v))
		}
		// More for somebody who has an entry goes into that entry.
		status, _ = ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(strings.ToUpper(ObjectID), "LIST", "Get")))
		want[2] = ObjectID + ": get LIST"
		if replaces {
			want[2] = ObjectID + ": LIST Get"
		}
		if status != http.StatusOK || !reflect.DeepEqual(entries(v), want) {
			t.Fatalf("replaces %v: got %d, now %v", replaces, status, entries(v))
		}
		// What the request names goes, and nothing else.
		status, _ = ask(t, a, http.MethodPut, manage(v, "/accessPolicies/remove"), send(entry(group)))
		if status != http.StatusOK || !reflect.DeepEqual(entries(v), want[1:]) {
			t.Fatalf("got %d, now %v", status, entries(v))
		}
		// Only this one takes the place of all that is there.
		status, _ = ask(t, a, http.MethodPut, manage(v, "/accessPolicies/replace"), send(entry(robot, "get")))
		if status != http.StatusOK || !reflect.DeepEqual(entries(v), []string{robot + ": get"}) {
			t.Fatalf("got %d, now %v", status, entries(v))
		}
	}
}

func TestAccessPoliciesThatAzureRefuses(t *testing.T) {
	many := make([]*Policy, 17)
	for i := range many {
		many[i] = entry(fmt.Sprintf("dddddddd-0000-0000-0000-%012d", i), "get")
	}
	elsewhere := entry(ObjectID, "get")
	for name, body := range map[string]any{
		"no entries":             map[string]any{"properties": map[string]any{}},
		"more than 16 at a time": send(many...),
		"what no vault allows":   send(entry(ObjectID, "get", "read")),
		"what only keys allow":   send(entry(ObjectID, "sign")),
		"nobody":                 send(entry("", "get")),
		"an application by name": send(&Policy{ObjectID: ObjectID, Application: "az", Permissions: map[string][]string{}}),
		"another tenant":         map[string]any{"properties": map[string]any{"accessPolicies": []any{map[string]any{"tenantId": "22222222-2222-2222-2222-222222222222", "objectId": elsewhere.ObjectID, "permissions": elsewhere.Permissions}}}},
	} {
		v := old(entry(group, "get"))
		a := New(v)
		status, got := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), body)
		code, _ := got["error"].(map[string]any)
		if status != http.StatusBadRequest || code["code"] != "BadRequest" || len(v.Policies) != 1 {
			t.Errorf("%s: got %d %v, now %v", name, status, got, entries(v))
		}
	}

	// A vault has room for 1024 entries. One that is there can still get more.
	v := old()
	for i := range 1023 {
		v.Policies = append(v.Policies, entry(fmt.Sprintf("dddddddd-0000-0000-0000-%012d", i), "get"))
	}
	a := New(v)
	if status, _ := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(ObjectID, "get"))); status != http.StatusCreated {
		t.Fatalf("the 1024th entry: got %d", status)
	}
	if status, _ := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(robot, "get"))); status != http.StatusBadRequest || len(v.Policies) != 1024 {
		t.Errorf("the 1025th entry: got %d, now %d entries", status, len(v.Policies))
	}
	if status, _ := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(ObjectID, "list"))); status != http.StatusOK || len(v.Policies) != 1024 {
		t.Errorf("more for the 1024th entry: got %d, now %d entries", status, len(v.Policies))
	}
	if status, _ := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/other"), send(entry(ObjectID, "get"))); status != http.StatusBadRequest {
		t.Errorf("an operation that Azure does not have: got %d", status)
	}
}

// Whoever may change a vault may change its access policies, and so open it
// for themselves. Who may only look at it may not, and neither role is enough
// to give somebody a role.
func TestWhoMayChangeAccessPolicies(t *testing.T) {
	for _, tt := range []struct {
		name     string
		change   func(*Vault)
		policies int // what comes back for a new access policy
		roles    int // and for a new role
	}{
		{"nothing said", func(*Vault) {}, http.StatusCreated, http.StatusCreated},
		{"Owner", func(v *Vault) { v.Manages = []string{Owner} }, http.StatusCreated, http.StatusCreated},
		{"Contributor", func(v *Vault) { v.Manages = []string{Contributor} }, http.StatusCreated, http.StatusForbidden},
		{"Key Vault Contributor", func(v *Vault) { v.Manages = []string{VaultContributor} }, http.StatusCreated, http.StatusForbidden},
		{"Reader", func(v *Vault) { v.Manages = []string{PlainReader} }, http.StatusForbidden, http.StatusForbidden},
		{"Reader and Key Vault Contributor", func(v *Vault) { v.Manages = []string{PlainReader, VaultContributor} }, http.StatusCreated, http.StatusForbidden},
		{"fixed", func(v *Vault) { v.Fixed = true }, http.StatusForbidden, http.StatusForbidden},
	} {
		v := old()
		tt.change(v)
		a := New(v)
		status, got := ask(t, a, http.MethodPut, manage(v, "/accessPolicies/add"), send(entry(ObjectID, "get")))
		if e, _ := got["error"].(map[string]any); status != tt.policies || status == http.StatusForbidden && (e["code"] != "AuthorizationFailed" || !strings.Contains(fmt.Sprint(e["message"]), "'Microsoft.KeyVault/vaults/accessPolicies/write'") || len(v.Policies) != 0) {
			t.Errorf("%s: an access policy got %d %v", tt.name, status, got)
		}
		role := map[string]any{"properties": map[string]any{
			"roleDefinitionId": "/subscriptions/" + v.SubscriptionID + "/providers/Microsoft.Authorization/roleDefinitions/" + SecretsUser, "principalId": ObjectID, "principalType": "User",
		}}
		url := "https://management.azure.com" + v.ID() + "/providers/Microsoft.Authorization/roleAssignments/11111111-0000-0000-0000-000000000001?api-version=2022-04-01"
		if status, got := ask(t, a, http.MethodPut, url, role); status != tt.roles {
			t.Errorf("%s: a role got %d %v", tt.name, status, got)
		}
		// Looking at the vault takes less.
		if status, _ := ask(t, a, http.MethodGet, manage(v, ""), nil); status != http.StatusOK {
			t.Errorf("%s: reading the vault got %d", tt.name, status)
		}
	}
}

// In a vault without roles, the user's own entry says what they may do.
func TestAccessPoliciesDecide(t *testing.T) {
	const vault = "https://oldvault.vault.azure.net"
	version := strings.Repeat("a", 32)
	requests := []struct {
		method, path, needs string
		body                any
	}{
		{http.MethodGet, "/secrets", "list", nil},
		{http.MethodGet, "/secrets/a/versions", "list", nil},
		{http.MethodGet, "/deletedsecrets", "list", nil},
		{http.MethodGet, "/secrets/a/", "get", nil},
		{http.MethodGet, "/secrets/a/" + version, "get", nil},
		{http.MethodGet, "/deletedsecrets/gone", "get", nil},
		{http.MethodPatch, "/secrets/a/" + version, "set", map[string]any{"contentType": "text/plain"}},
		{http.MethodPut, "/secrets/new", "set", map[string]any{"value": "x"}},
		{http.MethodPost, "/deletedsecrets/gone/recover", "recover", nil},
		{http.MethodDelete, "/secrets/a", "delete", nil},
		{http.MethodDelete, "/deletedsecrets/gone", "purge", nil},
	}
	for _, has := range []string{"", "list", "get", "set", "recover", "delete", "purge", "Get", "all"} {
		for _, r := range requests {
			v := old(entry(group, "all"), &Policy{ObjectID: ObjectID, Application: app, Permissions: map[string][]string{"secrets": {"all", "purge"}}})
			if has != "" {
				v.Policies = append(v.Policies, &Policy{ObjectID: strings.ToUpper(ObjectID), Permissions: map[string][]string{"secrets": {has}, "keys": {"all", "purge"}}})
			}
			status, got := ask(t, New(v), r.method, vault+r.path+"?api-version=7.5", r.body)
			// Azure's word for everything is not for purging.
			allowed := strings.EqualFold(has, r.needs) || has == "all" && r.needs != "purge"
			e, _ := got["error"].(map[string]any)
			if allowed && status/100 != 2 || !allowed && (status != http.StatusForbidden || !strings.Contains(fmt.Sprint(e["message"]), "does not have secrets "+r.needs+" permission on key vault 'oldvault;")) {
				t.Errorf("%s %s with %q: got %d %v", r.method, r.path, has, status, got)
			}
		}
	}

	// Each kind has permissions of its own.
	v := old(&Policy{ObjectID: ObjectID, Permissions: map[string][]string{"secrets": {"list"}, "certificates": {"list"}}})
	a := New(v)
	for kind, want := range map[string]int{"secrets": http.StatusOK, "keys": http.StatusForbidden, "certificates": http.StatusOK} {
		if status, got := ask(t, a, http.MethodGet, vault+"/"+kind+"?api-version=7.5", nil); status != want {
			t.Errorf("%s: got %d %v", kind, status, got)
		}
	}
	// Once a vault uses roles, its access policies say nothing.
	v.RBAC = new(true)
	if status, _ := ask(t, a, http.MethodGet, vault+"/secrets?api-version=7.5", nil); status != http.StatusForbidden {
		t.Errorf("a vault with roles: got %d", status)
	}

	// Azure knows a person by another object ID in each tenant, and a vault goes
	// by the one of its own tenant. An entry with the ID that the user has
	// somewhere else lets nobody in.
	const fabrikam, there = "22222222-2222-2222-2222-222222222222", "ffffffff-0000-0000-0000-000000000006"
	for _, tt := range []struct {
		tenant, entry string
		want          int
	}{
		{Tenant, ObjectID, http.StatusOK},
		{Tenant, there, http.StatusForbidden},
		{fabrikam, ObjectID, http.StatusForbidden},
		{fabrikam, there, http.StatusOK},
	} {
		v := old(entry(tt.entry, "list"))
		v.Tenant = tt.tenant
		if status, got := askAs(t, New(v), Credential{Elsewhere: there}, tt.tenant, http.MethodGet, vault+"/secrets?api-version=7.5", nil); status != tt.want {
			t.Errorf("an entry for %s in a vault of %s: got %d %v", tt.entry, tt.tenant, status, got)
		}
	}
	// Without that, the user is the same one everywhere.
	v = old(entry(ObjectID, "list"))
	v.Tenant = fabrikam
	if status, got := askAs(t, New(v), Credential{}, fabrikam, http.MethodGet, vault+"/secrets?api-version=7.5", nil); status != http.StatusOK {
		t.Errorf("got %d %v", status, got)
	}
}
