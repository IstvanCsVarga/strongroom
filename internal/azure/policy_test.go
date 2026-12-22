package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

const (
	group = "bbbbbbbb-0000-0000-0000-000000000002"
	robot = "cccccccc-0000-0000-0000-000000000003"
	app   = "eeeeeeee-0000-0000-0000-000000000005"
)

// withPolicies is a vault from before Azure had roles for what is in a vault.
// It refuses the user until its access policies allow them.
func withPolicies(policies ...*fakeazure.Policy) *fakeazure.Vault {
	v := vault("oldvault")
	v.Refuse, v.Policies = fakeazure.NoPolicy, policies
	v.Secrets = []*fakeazure.Object{secret("a")}
	return v
}

// oldVault is what the list of vaults says about such a vault.
var oldVault = Vault{Name: "oldvault", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "RG-Shared"}

func entry(object string, secrets ...string) *fakeazure.Policy {
	return &fakeazure.Policy{ObjectID: object, Permissions: map[string][]string{"secrets": secrets}}
}

// allowMore looks at the user's access policy and adds to it, as the service
// does once the user has said yes.
func allowMore(ctx context.Context, c *Client, v Vault, wants ...Want) error {
	seen, err := c.OwnPolicy(ctx, v, user, wants)
	if err != nil {
		return err
	}
	return c.AllowMore(ctx, v, user, seen)
}

// opens tells what keeps the user from reading the secrets of a vault, if
// anything.
func opens(t *testing.T, c *Client, vault string) *Problem {
	t.Helper()
	for _, err := range pages(t.Context(), c, vault, Secret) {
		return Explain(err)
	}
	return nil
}

// allowed is what an entry allows, by kind, in small letters and sorted.
func allowed(p *fakeazure.Policy) map[string]string {
	all := map[string]string{}
	for kind, names := range p.Permissions {
		names = slices.Clone(names)
		for i, name := range names {
			names[i] = strings.ToLower(name)
		}
		slices.Sort(names)
		if len(names) > 0 {
			all[kind] = strings.Join(names, " ")
		}
	}
	return all
}

// Strongroom writes Azure's permissions itself, and this is every one that it
// has. Nothing that cannot be undone is among them, and nothing that reaches
// further than what is in the vault: no purging, no backup or restore, nothing
// that a key does, no issuers or contacts, no storage accounts. Nor is there
// one that Strongroom has no use for itself: it changes no key and no
// certificate that is there, and imports no key.
func TestWhatATickAllows(t *testing.T) {
	table := map[Want]string{
		{Secret, Read}: "secrets: get list", {Secret, Write}: "secrets: set", {Secret, Delete}: "secrets: delete recover",
		{Key, Read}: "keys: get list", {Key, Write}: "keys: create", {Key, Delete}: "keys: delete recover",
		{Certificate, Read}: "certificates: get list", {Certificate, Write}: "certificates: create import", {Certificate, Delete}: "certificates: delete recover",
	}
	n := 0
	for kind, levels := range ticks {
		for level, names := range levels {
			n++
			if got := string(kind) + "s: " + strings.Join(names, " "); got != table[Want{kind, level}] {
				t.Errorf("%s %s is %q, want %q", kind, level, got, table[Want{kind, level}])
			}
		}
	}
	if n != len(table) {
		t.Errorf("there are %d ticks, want %d", n, len(table))
	}
	// That is what goes to Azure, for the user and for nobody else.
	everything := map[string]string{}
	var every []Want
	for want, says := range table {
		kind, names, _ := strings.Cut(says, ": ")
		everything[kind] = strings.TrimSpace(everything[kind] + " " + names)
		every = append(every, want)
		// A tick for writing or deleting is for an entry that reads that kind.
		v, had := withPolicies(), []string{}
		if want.Level != Read {
			had = []string{"get", "list"}
			v = withPolicies(&fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{kind: had}})
		}
		client, az, known := listed(t, v)
		if err := allowMore(t.Context(), client, known, want); err != nil {
			t.Fatalf("%v: %v", want, err)
		}
		if len(v.Policies) != 1 || !slices.Equal(v.Policies[0].Permissions[kind], append(had, strings.Fields(names)...)) || len(allowed(v.Policies[0])) != 1 {
			t.Errorf("%v: now %s", want, must(json.Marshal(v.Policies)))
		}
		if c := changes(az); !slices.Equal(c, []string{"PUT management " + known.Path() + "/accessPolicies/add"}) {
			t.Errorf("%v: sent %v", want, c)
		}
	}
	for kind, names := range everything {
		all := strings.Fields(names)
		slices.Sort(all)
		everything[kind] = strings.Join(all, " ")
	}
	v := withPolicies()
	client, _, known := listed(t, v)
	if err := allowMore(t.Context(), client, known, every...); err != nil {
		t.Fatal(err)
	}
	if got := allowed(v.Policies[0]); !reflect.DeepEqual(got, everything) || len(got) != 3 {
		t.Errorf("every tick gives %v, want %v", got, everything)
	}
}

// Strongroom lists what a vault has before it creates, deletes or brings back
// anything, so writing and deleting are of no use here without reading. A tick
// for one of them needs the tick for reading that kind, or an entry that has
// get and list for it. Strongroom adds no reading by itself: nothing is added
// that was not ticked.
func TestWritingAndDeletingNeedReading(t *testing.T) {
	for name, tt := range map[string]struct {
		has   map[string][]string // what the user's entry has, if there is one
		wants []Want
		now   map[string]string // what it has then. Nothing was sent if nil
	}{
		"writing alone":                      {nil, []Want{{Secret, Write}}, nil},
		"deleting alone":                     {nil, []Want{{Key, Delete}}, nil},
		"reading of another kind":            {nil, []Want{{Secret, Read}, {Certificate, Write}}, nil},
		"one of two kinds without it":        {nil, []Want{{Secret, Read}, {Secret, Delete}, {Key, Delete}}, nil},
		"an entry with get alone":            {map[string][]string{"secrets": {"get"}}, []Want{{Secret, Write}}, nil},
		"an entry with list alone":           {map[string][]string{"secrets": {"list"}}, []Want{{Secret, Delete}}, nil},
		"an entry that reads another kind":   {map[string][]string{"keys": {"get", "list"}}, []Want{{Secret, Write}}, nil},
		"reading as well":                    {nil, []Want{{Secret, Write}, {Secret, Read}}, map[string]string{"secrets": "get list set"}},
		"an entry with get and list":         {map[string][]string{"secrets": {"List", "GET"}}, []Want{{Secret, Write}, {Secret, Delete}}, map[string]string{"secrets": "delete get list recover set"}},
		"an entry with one, and reading":     {map[string][]string{"certificates": {"list"}}, []Want{{Certificate, Read}, {Certificate, Write}}, map[string]string{"certificates": "create get import list"}},
		"an entry with Azure's word for all": {map[string][]string{"keys": {"all"}}, []Want{{Key, Delete}}, map[string]string{"keys": "all"}},
	} {
		var policies []*fakeazure.Policy
		if tt.has != nil {
			policies = append(policies, &fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: tt.has})
		}
		v := withPolicies(policies...)
		client, az, known := listed(t, v)
		before := must(json.Marshal(v.Policies))
		err := allowMore(t.Context(), client, known, tt.wants...)
		switch {
		case tt.now == nil && (err == nil || !strings.Contains(err.Error(), "Tick reading for") || len(changes(az)) != 0 || !bytes.Equal(must(json.Marshal(v.Policies)), before)):
			t.Errorf("%s: got %v, sent %v", name, err, changes(az))
		case tt.now != nil && (err != nil || len(v.Policies) != 1 || !reflect.DeepEqual(allowed(v.Policies[0]), tt.now)):
			t.Errorf("%s: got %v, now %s", name, err, must(json.Marshal(v.Policies)))
		}
	}
}

// The window sends ticks. It cannot send Azure's words, so it cannot ask for
// anything that the table does not have.
func TestOnlyTicksAreTaken(t *testing.T) {
	v := withPolicies()
	client, az, known := listed(t, v)
	before := len(az.Requests())
	for name, wants := range map[string][]Want{
		"nothing":                   nil,
		"an empty list":             {},
		"a level that is not one":   {{Secret, "purge"}},
		"Azure's word for a level":  {{Secret, "get"}},
		"Azure's word for all":      {{Secret, "all"}},
		"Azure's word for a kind":   {{"secrets", Read}},
		"a kind that is not one":    {{"storage", Read}},
		"capitals":                  {{Secret, "Read"}},
		"an empty tick":             {{}},
		"one of them is not a tick": {{Secret, Read}, {Key, "sign"}, {Key, Read}},
	} {
		if _, err := client.OwnPolicy(t.Context(), known, user, wants); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if got := az.Requests()[before:]; len(got) != 0 || len(v.Policies) != 0 {
		t.Errorf("sent %v, now %v", got, v.Policies)
	}
	// The same tick twice is one tick.
	if err := allowMore(t.Context(), client, known, Want{Secret, Read}, Want{Secret, Read}, Want{Secret, Read}); err != nil {
		t.Fatal(err)
	}
	if got := v.Policies[0].Permissions["secrets"]; !slices.Equal(got, []string{"get", "list"}) {
		t.Errorf("got %v", got)
	}
}

// The policy is for whoever is signed in, in the vault's own tenant, and not
// through an application. Everybody else's entry stays as it is, and so does
// everything else about the vault: Strongroom only ever adds, and never sends
// the vault itself or the whole list.
func TestAnAccessPolicyForTheUserAndNobodyElse(t *testing.T) {
	others := func() []*fakeazure.Policy {
		return []*fakeazure.Policy{
			entry(group, "all"),
			{ObjectID: fakeazure.ObjectID, Application: app, Permissions: map[string][]string{"secrets": {"purge"}}},
			{ObjectID: robot, Permissions: map[string][]string{"keys": {"sign"}, "storage": {"get"}}},
		}
	}
	for _, replaces := range []bool{false, true} {
		v := withPolicies(others()...)
		v.Network, v.PublicAccess, v.Keeps, v.Protected = network(rule("192.0.2.1/32")), "Enabled", 30, true
		client, az, known := listed(t, v)
		az.ReplacesPolicies = replaces
		var sent []byte
		az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet {
				sent = must(io.ReadAll(r.Body))
				r.Body = io.NopCloser(bytes.NewReader(sent))
			}
			return false
		}
		if p := opens(t, client, "oldvault"); p == nil || p.Reason != NoPolicy {
			t.Fatalf("got %+v", p)
		}
		if err := allowMore(t.Context(), client, known, Want{Secret, Read}); err != nil {
			t.Fatal(err)
		}
		var got, want any
		wanted := `{"properties":{"accessPolicies":[{"tenantId":"` + fakeazure.Tenant + `","objectId":"` + fakeazure.ObjectID + `","permissions":{"secrets":["get","list"],"keys":[],"certificates":[]}}]}}`
		if err := errors.Join(json.Unmarshal(sent, &got), json.Unmarshal([]byte(wanted), &want)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("sent %s, want %s (%v)", sent, wanted, err)
		}
		if c := changes(az); !slices.Equal(c, []string{"PUT management " + known.Path() + "/accessPolicies/add"}) {
			t.Errorf("sent %v", c)
		}
		if len(v.Policies) != 4 || !bytes.Equal(must(json.Marshal(v.Policies[:3])), must(json.Marshal(others()))) {
			t.Errorf("now %s", must(json.Marshal(v.Policies)))
		}
		if !reflect.DeepEqual(v.Network, network(rule("192.0.2.1/32"))) || v.RBAC != nil || v.PublicAccess != "Enabled" || v.Keeps != 30 || !v.Protected {
			t.Errorf("the vault is now %+v", v)
		}
		if p := opens(t, client, "oldvault"); p != nil {
			t.Errorf("the vault still says %+v", p)
		}
	}

	// Without knowing who the user is, there is nobody to write a policy for.
	v := withPolicies()
	client, az, known := listed(t, v)
	before := len(az.Requests())
	if _, err := client.OwnPolicy(t.Context(), known, auth.Account{Name: "nobody"}, []Want{{Secret, Read}}); err == nil || !strings.Contains(err.Error(), "did not say who you are") {
		t.Errorf("got %v", err)
	}
	if got := az.Requests()[before:]; len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// Azure knows a person by another object ID in each tenant, and the session
// has the one of its own tenant. A vault can belong to another tenant: its
// subscription was moved, or somebody manages it through Azure Lighthouse. It
// would take an entry with the ID from here and let nobody in for it. So it
// gets none, and nothing is sent.
func TestAnAccessPolicyNeedsAVaultOfTheSessionsTenant(t *testing.T) {
	const fabrikam, there = "2222aaaa-2222-2222-2222-222222222222", "ffffffff-0000-0000-0000-000000000006"
	v := withPolicies()
	v.Tenant = strings.ToUpper(fabrikam) // as Azure may write it
	az := fakeazure.New(v)
	client, cred := connect(az)
	cred.elsewhere = there
	err := allowMore(t.Context(), client, oldVault, Want{Secret, Read})
	if p := Explain(err); p == nil || p.Reason != WrongTenant || !strings.Contains(p.Message, "oldvault") {
		t.Errorf("got %+v", p)
	}
	if c := changes(az); len(c) != 0 || len(v.Policies) != 0 {
		t.Errorf("sent %v, now %s", c, must(json.Marshal(v.Policies)))
	}

	// Signed in to the vault's tenant, the user is who that tenant knows. The
	// entry is for them, and the vault opens.
	client.Tenant = fabrikam
	who := auth.Account{Name: fakeazure.User, ObjectID: there}
	seen, err := client.OwnPolicy(t.Context(), oldVault, who, []Want{{Secret, Read}})
	if err == nil {
		err = client.AllowMore(t.Context(), oldVault, who, seen)
	}
	if err != nil || len(v.Policies) != 1 || v.Policies[0].ObjectID != there || !strings.EqualFold(v.Policies[0].Tenant, fabrikam) {
		t.Fatalf("got %v, now %s", err, must(json.Marshal(v.Policies)))
	}
	if p := opens(t, client, "oldvault"); p != nil {
		t.Errorf("the vault still says %+v", p)
	}
	// The entry is theirs also if it names the tenant in other letters than the
	// vault does.
	az.Change(func() { v.Policies[0].Tenant = fabrikam })
	if seen, err := client.OwnPolicy(t.Context(), oldVault, who, []Want{{Key, Read}}); err != nil || !seen.Had {
		t.Errorf("got %+v, %v", seen, err)
	}
}

// Microsoft does not say whether more for somebody who has an entry is added
// to it or takes its place. So Strongroom sends what the entry has together
// with what is new, and the entry is the same either way. The look says what
// the entry allows then, and what of that is new. The entry has get for secrets
// already, so of reading them only list is new.
func TestAnAccessPolicyKeepsWhatItHas(t *testing.T) {
	for _, replaces := range []bool{false, true} {
		mine := &fakeazure.Policy{ObjectID: strings.ToUpper(fakeazure.ObjectID), Permissions: map[string][]string{"secrets": {"Get", "purge", "backup"}, "keys": {"sign"}, "storage": {"get"}}}
		v := withPolicies(entry(group, "get"), mine)
		client, az, known := listed(t, v)
		az.ReplacesPolicies = replaces
		seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Key, Read}, {Secret, Write}, {Secret, Read}})
		if err != nil {
			t.Fatal(err)
		}
		after := []Allowed{{"secrets", []Level{Read, Write}, []string{"purge", "backup"}}, {"keys", []Level{Read}, []string{"sign"}}, {"storage", nil, []string{"get"}}}
		fresh := []Allowed{{"secrets", []Level{Write}, []string{"list"}}, {"keys", []Level{Read}, nil}}
		if !seen.Had || !reflect.DeepEqual(seen.After, after) || !reflect.DeepEqual(seen.New, fresh) {
			t.Errorf("got %+v", seen)
		}
		if err := client.AllowMore(t.Context(), known, user, seen); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"secrets": "backup get list purge set", "keys": "get list sign", "storage": "get"}
		if got := allowed(v.Policies[1]); len(v.Policies) != 2 || !reflect.DeepEqual(got, want) {
			t.Errorf("replaces %v: now %s", replaces, must(json.Marshal(v.Policies)))
		}
	}
}

// A level is told as one only where the entry has all of it. What an entry
// has of a level that it does not have all of is told in Azure's words. A tick
// for such a level adds the rest, and only that rest is new: the look does not
// call new what the entry had.
func TestAnAccessPolicyWithAPartOfALevel(t *testing.T) {
	mine := &fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{
		"secrets": {"get", "list", "delete"}, "keys": {"list", "recover"}, "certificates": {"create"},
	}}
	v := withPolicies(mine)
	client, _, known := listed(t, v)
	seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Secret, Delete}})
	if err != nil {
		t.Fatal(err)
	}
	after := []Allowed{{"secrets", []Level{Read, Delete}, nil}, {"keys", nil, []string{"list", "recover"}}, {"certificates", nil, []string{"create"}}}
	fresh := []Allowed{{"secrets", nil, []string{"recover"}}}
	if !seen.Had || !reflect.DeepEqual(seen.After, after) || !reflect.DeepEqual(seen.New, fresh) {
		t.Errorf("got %+v", seen)
	}
	if err := client.AllowMore(t.Context(), known, user, seen); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"secrets": "delete get list recover", "keys": "list recover", "certificates": "create"}
	if got := allowed(v.Policies[0]); len(v.Policies) != 1 || !reflect.DeepEqual(got, want) {
		t.Errorf("now %s", must(json.Marshal(v.Policies)))
	}
}

// Somebody who has it all gets no question, and Azure no request.
func TestAnAccessPolicyThatHasItAll(t *testing.T) {
	for name, has := range map[string][]string{
		"by name":                {"GET", "List", "set", "delete", "recover"},
		"in Azure's word for it": {"All"},
	} {
		v := withPolicies(entry(fakeazure.ObjectID, has...))
		client, az, known := listed(t, v)
		seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Secret, Read}, {Secret, Write}, {Secret, Delete}})
		if err != nil || !seen.Had || len(seen.New) != 0 || len(seen.After) != 1 {
			t.Fatalf("%s: got %+v, %v", name, seen, err)
		}
		if err := client.AllowMore(t.Context(), known, user, seen); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if c := changes(az); len(c) != 0 || !slices.Equal(v.Policies[0].Permissions["secrets"], has) {
			t.Errorf("%s: sent %v, now %v", name, c, v.Policies[0].Permissions)
		}
	}
}

// Roles decide in a vault that uses them, and a policy would do nothing there.
// The list of vaults does not say which it is, and the window is not asked.
func TestAnAccessPolicyNeedsAVaultWithoutRoles(t *testing.T) {
	v := withPolicies()
	v.RBAC = new(true)
	client, az, known := listed(t, v)
	err := allowMore(t.Context(), client, known, Want{Secret, Read})
	if p := Explain(err); p == nil || p.Reason != NoRole || !strings.Contains(p.Message, `"Give yourself access"`) {
		t.Errorf("got %+v", p)
	}
	if c := changes(az); len(c) != 0 || len(v.Policies) != 0 {
		t.Errorf("sent %v", c)
	}
	for _, rbac := range []*bool{nil, new(false)} { // nil is what old vaults say
		v.RBAC, v.Policies = rbac, nil
		if err := allowMore(t.Context(), client, known, Want{Secret, Read}); err != nil || len(v.Policies) != 1 {
			t.Errorf("got %v, now %v", err, v.Policies)
		}
	}
}

// The user has said yes to what their entry would allow. If the entry is
// another one by then, that is not what they were asked about.
func TestAnAccessPolicyThatChangedMeanwhile(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*fakeazure.Vault)
		sent   bool
		want   Reason
	}{
		"it got more": {func(v *fakeazure.Vault) { v.Policies[1] = entry(fakeazure.ObjectID, "get", "set") }, false, Other},
		"it got less": {func(v *fakeazure.Vault) { v.Policies[1] = entry(fakeazure.ObjectID) }, false, Other},
		"it is gone":  {func(v *fakeazure.Vault) { v.Policies = v.Policies[:1] }, false, Other},
		"it is for another kind": {func(v *fakeazure.Vault) {
			v.Policies[1] = &fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"keys": {"get"}}}
		}, false, Other},
		"the vault has roles":   {func(v *fakeazure.Vault) { v.RBAC = new(true) }, false, NoRole},
		"another tenant has it": {func(v *fakeazure.Vault) { v.Tenant = "22222222-2222-2222-2222-222222222222" }, false, WrongTenant},
		"somebody else got one": {func(v *fakeazure.Vault) { v.Policies = append(v.Policies, entry(robot, "all")) }, true, ""},
		"only its letters":      {func(v *fakeazure.Vault) { v.Policies[1] = entry(strings.ToUpper(fakeazure.ObjectID), "GET") }, true, ""},
		"it is two entries now": {func(v *fakeazure.Vault) {
			v.Policies[1] = entry(fakeazure.ObjectID)
			v.Policies = append(v.Policies, entry(strings.ToUpper(fakeazure.ObjectID), "get"))
		}, true, ""},
	} {
		v := withPolicies(entry(group, "get"), entry(fakeazure.ObjectID, "get"))
		client, az, known := listed(t, v)
		seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Secret, Read}})
		if err != nil {
			t.Fatal(err)
		}
		az.Change(func() { tt.change(v) })
		before := must(json.Marshal(v.Policies))
		err = client.AllowMore(t.Context(), known, user, seen)
		switch p := Explain(err); {
		case tt.sent && (err != nil || len(changes(az)) != 1 || opens(t, client, "oldvault") != nil):
			t.Errorf("%s: got %v, sent %v", name, err, changes(az))
		case !tt.sent && (p == nil || p.Reason != tt.want || tt.want == Other && !strings.Contains(p.Message, "changed meanwhile") || len(changes(az)) != 0 || !bytes.Equal(must(json.Marshal(v.Policies)), before)):
			t.Errorf("%s: got %+v, sent %v", name, p, changes(az))
		}
	}
	// Whoever had no entry was asked whether they want one. An entry that is
	// there by then is another matter, even with nothing in it.
	v := withPolicies(entry(group, "get"))
	client, az, known := listed(t, v)
	seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Secret, Read}})
	if err != nil || seen.Had {
		t.Fatalf("got %+v, %v", seen, err)
	}
	az.Change(func() { v.Policies = append(v.Policies, entry(fakeazure.ObjectID)) })
	err = client.AllowMore(t.Context(), known, user, seen)
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "changed meanwhile") || len(changes(az)) != 0 {
		t.Errorf("an entry with nothing in it: got %+v, sent %v", p, changes(az))
	}
	// A look is what makes a change. There is none without it.
	v = withPolicies()
	client, az, known = listed(t, v)
	if err := client.AllowMore(t.Context(), known, user, OwnPolicy{}); err == nil || len(changes(az)) != 0 {
		t.Errorf("got %v, sent %v", err, changes(az))
	}
}

// Azure may have two entries for the same one. What they allow together is
// what the user has. The question shows all of it, a tick for what only the
// second one has adds nothing, and what both have is sent once.
func TestAnAccessPolicyInTwoEntries(t *testing.T) {
	v := withPolicies(entry(fakeazure.ObjectID, "get", "list"), entry(strings.ToUpper(fakeazure.ObjectID), "GET", "set", "purge"))
	client, az, known := listed(t, v)
	var sent []byte
	az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet {
			sent = must(io.ReadAll(r.Body))
			r.Body = io.NopCloser(bytes.NewReader(sent))
		}
		return false
	}
	seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Secret, Read}, {Secret, Write}})
	if after := []Allowed{{"secrets", []Level{Read, Write}, []string{"purge"}}}; err != nil || !seen.Had || len(seen.New) != 0 || !reflect.DeepEqual(seen.After, after) {
		t.Fatalf("got %+v, %v", seen, err)
	}
	if err := client.AllowMore(t.Context(), known, user, seen); err != nil || len(changes(az)) != 0 {
		t.Errorf("got %v, sent %v", err, changes(az))
	}
	if err := allowMore(t.Context(), client, known, Want{Secret, Delete}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Properties struct {
			Policies []struct {
				Permissions map[string][]string `json:"permissions"`
			} `json:"accessPolicies"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(sent, &got); err != nil || len(got.Properties.Policies) != 1 ||
		!slices.Equal(got.Properties.Policies[0].Permissions["secrets"], []string{"get", "list", "set", "purge", "delete", "recover"}) {
		t.Errorf("sent %s (%v)", sent, err)
	}
}

// Azure says no in its own words, and they say what the user can do: ask
// somebody who may change the vault, or make room.
func TestAccessPoliciesThatAzureDoesNotTake(t *testing.T) {
	reader, full := withPolicies(), withPolicies()
	reader.Manages = []string{fakeazure.PlainReader}
	for i := range 1024 {
		full.Policies = append(full.Policies, entry(fmt.Sprintf("dddddddd-0000-0000-0000-%012d", i), "get"))
	}
	for name, tt := range map[string]struct {
		v    *fakeazure.Vault
		want Reason
		says string
	}{
		"no right to change the vault": {reader, NotAllowed, "does not have authorization to perform action 'Microsoft.KeyVault/vaults/accessPolicies/write'"},
		"no room for another entry":    {full, Other, "A vault can have up to 1024 access policies."},
	} {
		client, az, known := listed(t, tt.v)
		before := len(tt.v.Policies)
		err := allowMore(t.Context(), client, known, Want{Secret, Read})
		if p := Explain(err); p == nil || p.Reason != tt.want || !strings.Contains(p.Message, tt.says) || p.Intercepted {
			t.Errorf("%s: got %+v", name, p)
		}
		if c := changes(az); len(c) != 1 || len(tt.v.Policies) != before {
			t.Errorf("%s: sent %v, now %d entries", name, c, len(tt.v.Policies))
		}
	}
}

// Azure's yes to the change names the access policies of the vault. A yes that
// names another vault, or nothing, is not Azure's or not to this change. Then
// the policy may have changed, and the change is not sent again.
func TestAnAccessPolicyNeedsAYesAboutItsVault(t *testing.T) {
	const in = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/"
	const own = in + "RG-Shared/providers/Microsoft.KeyVault/vaults/oldvault"
	const other = "the answer was a yes about something else than oldvault"
	for name, tt := range map[string]struct {
		id   string
		says string // nothing if the yes is clear
	}{
		"its access policies":                {own + "/accessPolicies/", ""},
		"the same in other letters":          {strings.ToUpper(own + "/accessPolicies/"), ""},
		"the vault itself":                   {own, ""},
		"another vault":                      {in + "RG-Shared/providers/Microsoft.KeyVault/vaults/other/accessPolicies/", other},
		"a vault whose name begins the same": {own + "2/accessPolicies/", other},
		"a vault of that name elsewhere":     {in + "rg-other/providers/Microsoft.KeyVault/vaults/oldvault/accessPolicies/", other},
		"something that is no vault":         {in + "RG-Shared", other},
		"nothing":                            {"", "the answer was a yes that does not say to what"},
	} {
		v := withPolicies()
		client, az, known := listed(t, v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(must(json.Marshal(map[string]string{"id": tt.id})))
			return true
		}
		err := allowMore(t.Context(), client, known, Want{Secret, Read})
		switch p := Explain(err); {
		case tt.says == "" && err != nil:
			t.Errorf("%s: got %v", name, err)
		case tt.says != "" && (p == nil || p.Reason != Unsure || p.Intercepted || p.Message != tt.says):
			t.Errorf("%s: got %+v", name, p)
		}
		if c := changes(az); len(c) != 1 {
			t.Errorf("%s: sent %v", name, c)
		}
	}
}

// What the vault says about itself decides what is sent, and the question shows
// what the user's entry has. So an answer that is not all there, or that has
// something in the entry that nobody could read in a question, changes nothing.
// An answer about another vault, or without a tenant, has a list of policies,
// so that only the check for its name or its tenant can stop it.
func TestAnAccessPolicyNeedsAClearLook(t *testing.T) {
	const named = `"id":"x","name":"oldvault"`
	tenant := `"tenantId":"` + fakeazure.Tenant + `"`
	mine := func(permissions string) string {
		return `{` + named + `,"properties":{` + tenant + `,"accessPolicies":[{"tenantId":"` + fakeazure.Tenant + `","objectId":"` + fakeazure.ObjectID + `","permissions":` + permissions + `}]}}`
	}
	for name, body := range map[string]string{
		"nothing":                           `{}`,
		"another vault":                     `{"id":"x","name":"other","properties":{` + tenant + `,"accessPolicies":[]}}`,
		"no tenant":                         `{` + named + `,"properties":{"accessPolicies":[]}}`,
		"a tenant that is no GUID":          `{` + named + `,"properties":{"tenantId":"contoso.com","accessPolicies":[]}}`,
		"no list of policies":               `{` + named + `,"properties":{` + tenant + `}}`,
		"null for the list of policies":     `{` + named + `,"properties":{` + tenant + `,"accessPolicies":null}}`,
		"policies in another form":          `{` + named + `,"properties":{` + tenant + `,"accessPolicies":{"objectId":"x"}}}`,
		"permissions in another form":       mine(`{"secrets":"get"}`),
		"a kind that nobody knows":          mine(`{"vaults":["get"]}`),
		"a permission that turns around":    mine(`{"secrets":["get\u202e"]}`),
		"a permission that is a sentence":   mine(`{"secrets":["get. Keys: all"]}`),
		"a permission that is empty":        mine(`{"secrets":[""]}`),
		"a permission with a digit in it":   mine(`{"secrets":["get2"]}`),
		"a permission too long for a line":  mine(`{"secrets":["` + strings.Repeat("a", 33) + `"]}`),
		"a permission that nobody can see":  mine(`{"keys":["\u200b"]}`),
		"a permission in letters of others": mine(`{"secrets":["gеt"]}`), // its e is Cyrillic
	} {
		v := withPolicies()
		client, az, known := listed(t, v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/vaults/oldvault") {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return true
		}
		err := allowMore(t.Context(), client, known, Want{Secret, Read})
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "oldvault") {
			t.Errorf("%s: got %+v", name, p)
		}
		if c := changes(az); len(c) != 0 || len(v.Policies) != 0 {
			t.Errorf("%s: sent %v", name, c)
		}
	}
	// What Microsoft lists is fine, in its letters or in capitals.
	v := withPolicies(&fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"keys": {"wrapKey", "GETROTATIONPOLICY"}, "certificates": nil}})
	client, _, known := listed(t, v)
	if err := allowMore(t.Context(), client, known, Want{Secret, Read}); err != nil {
		t.Error(err)
	}
	// And a name in other letters is the same vault.
	v = withPolicies()
	client, az, known := listed(t, v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/vaults/oldvault") {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","name":"OLDVAULT","properties":{` + tenant + `,"accessPolicies":[]}}`))
		return true
	}
	if err := allowMore(t.Context(), client, known, Want{Secret, Read}); err != nil || len(changes(az)) != 1 {
		t.Errorf("got %v, sent %v", err, changes(az))
	}
}

// The question shows the user's entry as it is, and what is sent is that entry
// with more in it. So an entry that is not as Microsoft describes one stays as
// it is, and the window says that the Azure portal can change it. That is also
// so for an entry with far more permissions of a kind than Azure has, which
// are 21 for keys and fewer for the others: nobody would read that question.
func TestAnAccessPolicyThatCannotBeShown(t *testing.T) {
	const says = "your access policy on oldvault has something in it that Strongroom cannot show you, so it leaves the policy as it is. The Azure portal can change it"
	// made is so many permissions that Azure does not have, from the i-th on.
	made := func(i, n int) (names []string) {
		for ; n > 0; i, n = i+1, n-1 {
			names = append(names, "p"+string(rune('a'+i/26))+string(rune('a'+i%26)))
		}
		return names
	}
	for name, mine := range map[string][]*fakeazure.Policy{
		"41 permissions of a kind":   {{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"secrets": {"get"}, "storage": made(0, 41)}}},
		"41 in two entries together": {entry(fakeazure.ObjectID, made(0, 21)...), entry(strings.ToUpper(fakeazure.ObjectID), made(21, 20)...)},
		"an entry of another tenant": {{Tenant: "22222222-2222-2222-2222-222222222222", ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"secrets": {"get"}}}},
		"one of two is of another tenant": {
			entry(fakeazure.ObjectID, "get"),
			{Tenant: "22222222-2222-2222-2222-222222222222", ObjectID: strings.ToUpper(fakeazure.ObjectID), Permissions: map[string][]string{}},
		},
	} {
		v := withPolicies(append([]*fakeazure.Policy{entry(group, "get")}, mine...)...)
		client, az, known := listed(t, v)
		before := must(json.Marshal(v.Policies))
		err := allowMore(t.Context(), client, known, Want{Secret, Read})
		if p := Explain(err); p == nil || p.Reason != Other || p.Message != says {
			t.Errorf("%s: got %+v", name, p)
		}
		if c := changes(az); len(c) != 0 || !bytes.Equal(must(json.Marshal(v.Policies)), before) {
			t.Errorf("%s: sent %v", name, c)
		}
	}
	// Somebody else's entry is not looked at, whatever it says.
	v := withPolicies(&fakeazure.Policy{Tenant: "22222222-2222-2222-2222-222222222222", ObjectID: group, Permissions: map[string][]string{"secrets": append(made(0, 41), "get\u202e")}})
	client, _, known := listed(t, v)
	if err := allowMore(t.Context(), client, known, Want{Secret, Read}); err != nil || len(v.Policies) != 2 {
		t.Errorf("got %v, now %s", err, must(json.Marshal(v.Policies)))
	}
	// 40 of a kind can be shown, and a permission counts once, however often
	// and in whichever letters the entry has it.
	twice := append(made(0, 40), strings.Split(strings.ToUpper(strings.Join(made(0, 40), " ")), " ")...)
	v = withPolicies(entry(fakeazure.ObjectID, twice...), &fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"keys": made(0, 40)}})
	client, _, known = listed(t, v)
	seen, err := client.OwnPolicy(t.Context(), known, user, []Want{{Certificate, Read}})
	if err != nil || len(seen.After) != 3 || !slices.Equal(seen.After[0].Others, made(0, 40)) || !slices.Equal(seen.After[1].Others, made(0, 40)) {
		t.Errorf("got %+v, %v", seen, err)
	}
}

// The vault's settings are read twice: for the question, and once more after
// the yes. A call that is given up after that, or that gets no token for the
// change, has sent nothing, and is told as what it is.
func TestAnAccessPolicyThatWasNotSent(t *testing.T) {
	signIn := errors.New("sign in first")
	for name, token := range map[string]error{"somebody has to sign in": signIn, "the call was given up": nil} {
		v := withPolicies()
		az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
		cred := &lapsing{fakeCredential: &fakeCredential{short: true}}
		client := New(cred, egress.New(az))
		client.Tenant = fakeazure.Tenant
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		looks := 0
		az.Intercept = func(http.ResponseWriter, *http.Request) bool {
			if looks++; looks == 2 { // the change is next
				cred.err = token
				if token == nil {
					cred.end = cancel
				}
			}
			return false
		}
		err := allowMore(ctx, client, oldVault, Want{Secret, Read})
		p := Explain(err)
		switch {
		case p == nil || p.Reason == Unsure || p.Intercepted:
			t.Errorf("%s: got %+v", name, p)
		case token != nil && !errors.Is(err, token), token == nil && !errors.Is(err, context.Canceled):
			t.Errorf("%s: got %v", name, err)
		}
		if looks != 2 || len(az.wrote) != 0 || len(v.Policies) != 0 {
			t.Errorf("%s: %d looks, sent %v, now %v", name, looks, az.wrote, v.Policies)
		}
	}
}

// stalling is a credential that has so many tokens. Whoever asks for one more
// waits until they give up.
type stalling struct {
	*fakeCredential
	tokens int
}

func (s *stalling) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if s.tokens--; s.tokens < 0 {
		<-ctx.Done()
		return azcore.AccessToken{}, ctx.Err()
	}
	return s.fakeCredential.GetToken(ctx, o)
}

// Each look has two minutes, and so has the change. After a look that did not
// end, nothing was sent. Nothing was sent either if the two minutes of the
// change are over before it has left, as when its token does not come. After a
// change that did not end, nobody knows, and it is not sent again.
func TestAnAccessPolicyWhoseAnswerNeverEnds(t *testing.T) {
	settings := func(r *http.Request) bool { return r.Method == http.MethodGet }
	for name, tt := range map[string]struct {
		stuck  func(*http.Request) bool
		stalls bool
		tokens int // how many there are, with a new one for every request. Any number if 0
		want   Reason
		says   string
		made   int
	}{
		"the look":                 {settings, false, 0, Unreachable, "Azure did not answer in time, so the change was not sent", 0},
		"the token for the change": {nil, false, 2, Unreachable, "Azure did not answer in time, so the change was not sent", 0},
		"the change":               {nil, true, 0, Unsure, "did not end in time", 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := withPolicies()
				az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }, stuck: tt.stuck, stalls: tt.stalls}
				var cred azcore.TokenCredential = &fakeCredential{}
				if tt.tokens > 0 {
					cred = &stalling{&fakeCredential{short: true}, tt.tokens}
				}
				client := New(cred, egress.New(az))
				client.Tenant = fakeazure.Tenant
				start := time.Now()
				err := allowMore(t.Context(), client, oldVault, Want{Secret, Read})
				if p := Explain(err); p == nil || p.Reason != tt.want || p.Intercepted || !strings.Contains(p.Message, tt.says) {
					t.Errorf("got %+v", p)
				}
				if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
					t.Errorf("it ended after %v, want 2 minutes", took)
				}
				if len(az.wrote) != tt.made || len(v.Policies) != tt.made {
					t.Errorf("sent %v, now %v", az.wrote, v.Policies)
				}
			})
		})
	}
}
