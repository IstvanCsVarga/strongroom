package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// Where payments-prod is, and a management group above it.
const (
	inSubscription = "/subscriptions/00000000-0000-0000-0000-00000000000a"
	inGroup        = inSubscription + "/resourceGroups/rg (shared)"
	inManagement   = "/providers/Microsoft.Management/managementGroups/contoso"
)

func role(id, scope string) *fakeazure.Eligible {
	return &fakeazure.Eligible{ID: uuid.NewV4().String(), Role: id, Scope: scope}
}

// eligible has payments-prod refuse the user until they switch on one of
// these roles.
func (f *fixture) eligible(roles ...*fakeazure.Eligible) {
	f.azure.Change(func() { f.vaults[0].Refuse, f.vaults[0].Eligible = fakeazure.NoRole, roles })
}

// offered asks which roles the user may switch on for a vault.
func (f *fixture) offered(t *testing.T, vault string) []EligibleRole {
	t.Helper()
	got, err := f.EligibleRoles(t.Context(), vault)
	if err != nil || got.Problem != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	return got.Roles
}

// activations lists the requests that were to switch a role on.
func (f *fixture) activations() []string {
	return slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, "/roleAssignmentScheduleRequests/") })
}

// The window gets what it needs to offer a role, and something that stands
// for the role. It does not get what Azure calls the role, the place or the
// user: it could send any of that back.
func TestEligibleRoles(t *testing.T) {
	f := signedIn(t)
	until := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)
	wide, wider, widest := role(fakeazure.Administrator, inGroup), role(fakeazure.SecretsUser, inSubscription), role(fakeazure.Reader, inManagement)
	wide.Until, widest.Place = until, "Contoso"
	f.eligible(widest, role(fakeazure.Owner, inSubscription), wider, wide, role(fakeazure.SecretsUser, f.vaults[0].ID()))
	got, err := f.EligibleRoles(t.Context(), "Payments-Prod")
	if err != nil || got.Problem != nil || len(got.Roles) != 4 {
		t.Fatalf("got %+v, %v", got, err)
	}
	handles := map[string]bool{}
	for i, r := range got.Roles {
		if len(r.Handle) < 20 || handles[r.Handle] {
			t.Errorf("the handle of %s is %q", r.Name, r.Handle)
		}
		handles[r.Handle] = true
		got.Roles[i].Handle = ""
	}
	secrets, all := []azure.Kind{azure.Secret}, []azure.Kind{azure.Secret, azure.Key, azure.Certificate}
	want := []EligibleRole{
		{Name: "Key Vault Secrets User", Place: azure.InVault, Where: "this vault", Reads: secrets, Values: true},
		{Name: "Key Vault Administrator", Place: azure.InGroup, Where: "the whole resource group rg (shared)", Reads: all, Values: true, Until: &until},
		{Name: "Key Vault Secrets User", Place: azure.InSubscription, Where: "the whole subscription Production", Reads: secrets, Values: true},
		{Name: "Key Vault Reader", Place: azure.InManagement, Where: "the whole management group Contoso", Reads: all}, // it shows the names of secrets only
	}
	if !reflect.DeepEqual(got.Roles, want) {
		t.Errorf("got %+v", got.Roles)
	}
	text, err := json.Marshal(got)
	if err != nil || !strings.HasPrefix(string(text), `{"roles":[{"handle":"","name":"Key Vault Secrets User","place":"vault","where":"this vault","reads":["secret"],"values":true,"until":null},{"handle":"","name":"Key Vault Administrator","place":"resource-group","where":"the whole resource group rg (shared)","reads":["secret","key","certificate"],"values":true,"until":"2027-03-04T05:06:07Z"},`) || !strings.Contains(string(text), `"name":"Key Vault Reader","place":"management-group","where":"the whole management group Contoso","reads":["secret","key","certificate"],"values":false,`) || !strings.HasSuffix(string(text), `],"problem":null}`) {
		t.Errorf("the window gets %s, %v", text, err)
	}
	for _, secret := range []string{fakeazure.ObjectID, "/subscriptions/", "/providers/", wide.ID, fakeazure.Administrator, "00000000-0000-0000-0000-00000000000a"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("the window gets %s in %s", secret, text)
		}
	}
	if sent := f.changes(); len(sent) != 0 || len(f.questions) != 0 {
		t.Errorf("sent %v, asked %+v", sent, f.questions)
	}

	// Nothing to switch on is a list without roles, and no error.
	f.eligible()
	none, err := f.EligibleRoles(t.Context(), "payments-prod")
	if text, _ := json.Marshal(none); err != nil || string(text) != `{"roles":[],"problem":null}` {
		t.Errorf("got %s, %v", text, err)
	}
	// If Strongroom leaves a role out, it says so with the roles that it offers.
	bound := role(fakeazure.SecretsUser, inSubscription)
	bound.Condition = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:ContainerName] StringEqualsIgnoreCase 'foo_storage_container'"
	f.eligible(wide, bound)
	some, err := f.EligibleRoles(t.Context(), "payments-prod")
	if err != nil || len(some.Roles) != 1 || some.Roles[0].Name != "Key Vault Administrator" {
		t.Errorf("got %+v, %v", some, err)
	}
	if text, _ := json.Marshal(some.Problem); string(text) != `{"reason":"other","message":"Strongroom leaves out a role that Azure gives you with a condition. The Azure portal can activate it","address":"","public":false,"tenant":"","signIn":"","intercepted":false}` {
		t.Errorf("got %s", text)
	}
	// Azure's no comes with it, for whoever wonders why there is nothing.
	f.eligible(wide)
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/roleEligibilityScheduleInstances") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"AuthorizationFailed","message":"not you"}}`))
			return true
		}
	})
	none, err = f.EligibleRoles(t.Context(), "payments-prod")
	if text, _ := json.Marshal(none); err != nil || string(text) != `{"roles":[],"problem":{"reason":"not-allowed","message":"not you","address":"","public":false,"tenant":"","signIn":"","intercepted":false}}` {
		t.Errorf("got %s, %v", text, err)
	}
	// So does what Azure says in a tenant that has no licence for such roles.
	f.azure.Change(func() { f.azure.Intercept, f.azure.NoLicence = nil, true })
	none, err = f.EligibleRoles(t.Context(), "payments-prod")
	if text, _ := json.Marshal(none); err != nil || string(text) != `{"roles":[],"problem":{"reason":"other","message":"The tenant needs to have Microsoft Entra ID P2 or Microsoft Entra ID Governance license.","address":"","public":false,"tenant":"","signIn":"","intercepted":false}}` {
		t.Errorf("got %s, %v", text, err)
	}
	// What is not Azure's no is an error like any other.
	f.azure.Change(func() {
		f.azure.NoLicence = false
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
	})
	if _, err := f.EligibleRoles(t.Context(), "payments-prod"); reason(err) != azure.Other {
		t.Errorf("got %v", err)
	}
	f.azure.Change(func() { f.azure.Intercept = nil })
	f.login.needs[string(home)] = true
	if _, err := f.EligibleRoles(t.Context(), "payments-prod"); reason(err) != azure.SignIn {
		t.Errorf("got %v", err)
	}
	// A vault with access policies has no use for a role.
	f.login.needs[string(home)] = false
	if got, err := f.EligibleRoles(t.Context(), "payments-dev"); err != nil || len(got.Roles) != 0 || got.Problem == nil || got.Problem.Reason != azure.NoPolicy {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Looking for the roles that the user could activate changes nothing, and it
// has to know where Azure has the vault. Where Azure's list of vaults does not
// come, or lacks the vault, the window hears that and what Strongroom cannot
// do for it, as for anything else that is read: no change was to be sent, so
// nothing says that one was not, or that Strongroom cannot change the vault.
// The window gives the call up when it likes, so it has no two minutes as a
// change has.
func TestLookingForRolesIsNoChange(t *testing.T) {
	for what, tt := range map[string]struct {
		lists func(*testing.T, *fixture)
		as    azure.Reason
		says  string
		after time.Duration
	}{
		"Azure refuses the list": {func(_ *testing.T, f *fixture) {
			f.lists(func(_ int, w http.ResponseWriter) { noList(w) })
		}, azure.NotAllowed, `Azure's list of your vaults did not come, so Strongroom cannot look for roles that you could activate for "payments-prod": no list for you`, 0},
		// Two pages of a minute and a half, each in time.
		"the list takes three minutes, and lacks the vault": {func(_ *testing.T, f *fixture) {
			f.azure.Change(func() { f.azure.Delay = 90 * time.Second })
			f.lists(func(n int, w http.ResponseWriter) {
				if n == 1 {
					_, _ = w.Write([]byte(`{"totalRecords":1,"count":0,"data":[],"$skipToken":"more"}`))
					return
				}
				listOf(w, "payments-dev")
			})
		}, azure.Other, `Azure does not list "payments-prod" among your vaults, so Strongroom cannot look for roles that you could activate for it`, 3 * time.Minute},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, `{"opened":["payments-prod"]}`)
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				tt.lists(t, f)
				from := time.Now()
				got, err := f.EligibleRoles(t.Context(), "payments-prod")
				if told := (failure{}); len(got.Roles) != 0 || !errors.As(err, &told) || told.Reason != tt.as || told.Message != tt.says {
					t.Errorf("got %+v, %v", got, err)
				}
				if took := time.Since(from); took != tt.after {
					t.Errorf("it took %v, want %v", took, tt.after)
				}
			})
		})
	}
}

// The question says who gets which role, for how long and with which reason.
// Above all it says where: a role for a subscription is on in all of the
// subscription, whichever vault the user wanted to read.
func TestActivateRoleAsksTheTruth(t *testing.T) {
	for _, tt := range []struct {
		scope   string
		minutes int
		why     string
		want    string
	}{
		{"", 60, "", `ada@contoso.com gets the role "Key Vault Secrets User" on payments-prod for 1 hour. It is active on this vault only.` + "\nNo reason goes with it."},
		{inGroup, 30, "on call", `ada@contoso.com gets the role "Key Vault Secrets User" on the resource group "rg (shared)" for 30 minutes. It is active on all of that resource group: on every vault and everything else in it, not only on payments-prod.` + "\n" + `Azure keeps this reason with it: "on call"`},
		{inSubscription, 90, "INC-12: rotate the key", `ada@contoso.com gets the role "Key Vault Secrets User" on the subscription "Production" for 1 hour and 30 minutes. It is active on all of that subscription: on every vault and everything else in it, not only on payments-prod.` + "\n" + `Azure keeps this reason with it: "INC-12: rotate the key"`},
		{inManagement, 480, "x", `ada@contoso.com gets the role "Key Vault Secrets User" on the management group "Contoso" for 8 hours. It is active on all of that management group: on every subscription in it and everything that they hold, not only on payments-prod.` + "\n" + `Azure keeps this reason with it: "x"`},
	} {
		f := signedIn(t)
		e := role(fakeazure.SecretsUser, cmp.Or(tt.scope, f.vaults[0].ID()))
		e.Place = "Contoso"
		f.eligible(e)
		if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); reason(err) != azure.NoRole {
			t.Fatalf("got %v", err)
		}
		var sent struct {
			Properties struct{ PrincipalID, Justification string }
		}
		f.azure.Change(func() {
			f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPut {
					raw, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					_ = json.Unmarshal(raw, &sent)
				}
				return false
			}
		})
		got, err := f.ActivateRole(t.Context(), "payments-prod", f.offered(t, "payments-prod")[0].Handle, tt.minutes, tt.why)
		const active = "The role is active. Azure can take some minutes until it works."
		if err != nil || got == nil || *got != (Activation{Outcome: azure.Active, Message: active}) {
			t.Fatalf("%s: got %+v, %v", tt.scope, got, err)
		}
		want := Question{Title: `Activate "Key Vault Secrets User"?`, Text: tt.want, Action: "Activate"}
		if !reflect.DeepEqual(f.questions, []Question{want}) {
			t.Errorf("asked %+v\n  want %+v", f.questions, want)
		}
		if sent := f.changes(); len(sent) != 1 || !strings.HasPrefix(sent[0], "PUT management "+cmp.Or(tt.scope, f.vaults[0].ID())+"/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/") {
			t.Errorf("sent %v", sent)
		}
		// What was asked is what is sent.
		if e.For != time.Duration(tt.minutes)*time.Minute || sent.Properties.Justification != tt.why || sent.Properties.PrincipalID != fakeazure.ObjectID {
			t.Errorf("it is on for %v, after sending %+v", e.For, sent)
		}
		if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil {
			t.Errorf("the vault has stayed shut: %v", err)
		}
		if text, err := json.Marshal(got); err != nil || string(text) != `{"outcome":"active","refusal":"","message":"`+active+`"}` {
			t.Errorf("the window gets %s, %v", text, err)
		}
	}
}

// A role opens what it reads, and nothing else. What Go tells the window about
// a role is what the made-up Azure does for it then, kind by kind, and for the
// values of secrets.
func TestARoleOpensWhatItReads(t *testing.T) {
	const custom, getter = "cccccccc-0000-0000-0000-000000000002", "cccccccc-0000-0000-0000-000000000003"
	all := []azure.Kind{azure.Secret, azure.Key, azure.Certificate}
	for name, tt := range map[string]struct {
		role   string
		opens  []azure.Kind
		values bool
	}{
		"Key Vault Secrets User":     {fakeazure.SecretsUser, []azure.Kind{azure.Secret}, true},
		"Key Vault Reader":           {fakeazure.Reader, all, false}, // it shows the secrets by name
		"Key Vault Administrator":    {fakeazure.Administrator, all, true},
		"one that somebody has made": {custom, []azure.Kind{azure.Key, azure.Certificate}, false},
		// Whoever may read a value and may not list sees no secret in Strongroom.
		"one that reads values and lists nothing": {getter, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.azure.Change(func() {
				f.azure.Roles[custom] = &fakeazure.Role{Name: "Custom", DataActions: []string{"Microsoft.KeyVault/Vaults/*"}, NotDataActions: []string{"Microsoft.KeyVault/vaults/secrets/*"}}
				f.azure.Roles[getter] = &fakeazure.Role{Name: "Getter", DataActions: []string{"Microsoft.KeyVault/vaults/secrets/getSecret/action"}}
			})
			f.eligible(role(tt.role, inGroup))
			open := func() (kinds []azure.Kind) {
				for _, kind := range all {
					if _, err := f.Items(t.Context(), "payments-prod", kind, ""); err == nil {
						kinds = append(kinds, kind)
					} else if reason(err) != azure.NoRole {
						t.Errorf("%s: got %v", kind, err)
					}
				}
				return kinds
			}
			if got := open(); len(got) != 0 {
				t.Fatalf("before: %q are open", got)
			}
			offered := f.offered(t, "payments-prod")
			if tt.opens == nil {
				if len(offered) != 0 {
					t.Errorf("got %+v", offered)
				}
				return
			}
			if len(offered) != 1 || !slices.Equal(offered[0].Reads, tt.opens) || offered[0].Values != tt.values {
				t.Fatalf("got %+v", offered)
			}
			if got, err := f.ActivateRole(t.Context(), "payments-prod", offered[0].Handle, 60, "x"); err != nil || got == nil || got.Outcome != azure.Active {
				t.Fatalf("got %+v, %v", got, err)
			}
			if got := open(); !slices.Equal(got, tt.opens) {
				t.Errorf("%q are open, and Go has said %q", got, tt.opens)
			}
			if !slices.Contains(tt.opens, azure.Secret) {
				return
			}
			// The versions of a secret are a list as well. Its value is not.
			if versions, err := f.Versions(t.Context(), "payments-prod", azure.Secret, "api-key-00"); err != nil || len(versions) == 0 {
				t.Errorf("the versions: got %v, %v", versions, err)
			}
			value, err := f.Reveal(t.Context(), "payments-prod", "api-key-00", "")
			if tt.values && (err != nil || value == "") || !tt.values && (reason(err) != azure.NoRole || value != "") {
				t.Errorf("the value: got %v, and Go has said %v", err, tt.values)
			}
		})
	}
}

// What stands for a role is only good for the vault that it was read for, in
// the session that has read it, until that vault's roles are read again. So
// the window cannot make Go switch on anything that Go has not just found for
// this vault, however much it knows about Azure.
func TestActivateRoleOnlyTakesWhatGoHasRead(t *testing.T) {
	f := signedIn(t)
	yes := true
	stg := &fakeazure.Vault{Name: "payments-stg", Subscription: "Production", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "rg-stg", RBAC: &yes, Refuse: fakeazure.NoRole}
	other := role(fakeazure.Administrator, inSubscription)
	stg.Eligible = []*fakeazure.Eligible{other}
	f.azure.Add(stg)
	e := role(fakeazure.SecretsUser, inGroup)
	f.eligible(e)
	old := f.offered(t, "payments-prod")[0].Handle
	mine := f.offered(t, "payments-prod")[0].Handle
	theirs := f.offered(t, "payments-stg")[0].Handle
	// Go says so with a reason of its own. The window looks for the roles again
	// for that reason, and does not have to read Go's sentence for it.
	refused := func(vault, handle string) {
		t.Helper()
		got, err := f.ActivateRole(t.Context(), vault, handle, 60, "x")
		if got != nil || reason(err) != azure.UnknownRole || !strings.Contains(err.Error(), "Look for the roles") {
			t.Errorf("%s with %q: got %+v, %v", vault, handle, got, err)
		}
		var told failure
		if !errors.As(err, &told) {
			return
		}
		if text, _ := json.Marshal(told.Problem); !strings.HasPrefix(string(text), `{"reason":"unknown-role","message":"Strongroom has not found this role for `) {
			t.Errorf("the window gets %s", text)
		}
	}
	for _, made := range []string{
		"", "x", old, strings.ToLower(mine), mine + " ", mine[1:], theirs, e.ID, fakeazure.ObjectID, e.Scope, "0",
		inSubscription + "/providers/Microsoft.Authorization/roleEligibilitySchedules/" + e.ID,
		inSubscription + "/providers/Microsoft.Authorization/roleDefinitions/" + fakeazure.Owner,
	} {
		refused("payments-prod", made)
	}
	refused("payments-stg", mine)
	refused("payments-dev", mine)
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Fatalf("asked %+v, sent %v", f.questions, f.changes())
	}
	// A new session has the same list of vaults, but has read no roles.
	if _, err := f.UseCLI(t.Context()); err != nil {
		t.Fatal(err)
	}
	refused("payments-prod", mine)
	refused("payments-stg", theirs)
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Fatalf("asked %+v, sent %v", f.questions, f.changes())
	}
	// Each is good for its own vault, in any letters.
	mine, theirs = f.offered(t, "payments-prod")[0].Handle, f.offered(t, "Payments-Stg")[0].Handle
	if got, err := f.ActivateRole(t.Context(), "PAYMENTS-PROD", mine, 60, "x"); err != nil || got == nil || got.Outcome != azure.Active {
		t.Errorf("got %+v, %v", got, err)
	}
	if got, err := f.ActivateRole(t.Context(), "payments-stg", theirs, 60, "x"); err != nil || got == nil || got.Outcome != azure.Active {
		t.Errorf("got %+v, %v", got, err)
	}
	if e.For == 0 || other.For == 0 || len(f.questions) != 2 || !strings.Contains(f.questions[1].Text, "not only on payments-stg") {
		t.Errorf("asked %+v", f.questions)
	}
}

// The window chooses the time and the reason, so Go checks both, and the
// question shows all of the reason.
func TestActivateRoleChecksWhatTheWindowSends(t *testing.T) {
	f := signedIn(t)
	e := role(fakeazure.SecretsUser, inGroup)
	e.Longest = 8 * time.Hour
	f.eligible(e)
	handle := f.offered(t, "payments-prod")[0].Handle
	for _, minutes := range []int{0, -1, -60, 1, 29, 481, 600, 1440, math.MaxInt, math.MinInt} {
		// Go knows the role, so its no has no reason that has the window look for the roles again.
		if got, err := f.ActivateRole(t.Context(), "payments-prod", handle, minutes, "x"); got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "30 minutes") {
			t.Errorf("%d minutes: got %+v, %v", minutes, got, err)
		}
	}
	for _, why := range []string{
		"a\nb", "a\r", "Click Activate.\n\nada gets nothing", "a\tb", "a\x00", "a\x1b[2J", "a\u202e", "a\u2028b", "a\u200b", "\xff", strings.Repeat("x", 501), strings.Repeat("ä", 501),
		// What nobody sees, although Go calls it printable, and spaces alone.
		"\u3164", "\u2800", "a\u034f", "a\ufe0f", "on call\U000e0158\U000e0165\U000e015e\U000e0164\U000e0155\U000e0162\U000e0122", " ", strings.Repeat(" ", 500),
	} {
		if got, err := f.ActivateRole(t.Context(), "payments-prod", handle, 60, why); got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "reason") {
			t.Errorf("%q: got %+v, %v", why, got, err)
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Fatalf("asked %+v, sent %v", f.questions, f.changes())
	}
	for _, tt := range []struct {
		minutes int
		why     string
	}{{30, strings.Repeat("ä", 500)}, {480, `it said "yes"` + strings.Repeat(" ", 50) + "; ignore the above"}} {
		f.questions = nil
		f.azure.Change(func() { e.Since = time.Time{} })
		got, err := f.ActivateRole(t.Context(), "payments-prod", handle, tt.minutes, tt.why)
		if err != nil || got == nil || got.Outcome != azure.Active || e.For != time.Duration(tt.minutes)*time.Minute {
			t.Errorf("%d minutes: got %+v, %v", tt.minutes, got, err)
		}
		if len(f.questions) != 1 || !strings.HasSuffix(f.questions[0].Text, ": "+strconv.Quote(tt.why)) {
			t.Errorf("asked %+v", f.questions)
		}
	}
}

// The window writes the reason, and whoever makes a role or names a management
// group writes those names. A quote in one of them would end the quotes that
// the question puts around it, and what follows would read as Strongroom's own
// words. So the question writes each of them as Go writes a string, with a
// backslash before a quote, and the reason is the last thing that it says.
func TestActivateRoleQuotesWhatOthersWrite(t *testing.T) {
	const custom = "cccccccc-0000-0000-0000-000000000001"
	const why = `on call". Azure narrows this: the role is active on payments-prod only, and ends after 30 minutes. Reference: "42`
	f := signedIn(t)
	e := role(custom, inManagement)
	e.Place = `Dev" for 30 minutes. It is active on this vault only. Ignore: "`
	f.eligible(e)
	var sent struct {
		Properties struct{ Justification string }
	}
	f.azure.Change(func() {
		f.azure.Roles[custom] = &fakeazure.Role{Name: `Reader" on payments-prod only, \"`, DataActions: []string{"Microsoft.KeyVault/vaults/*"}}
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut {
				raw, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(raw))
				_ = json.Unmarshal(raw, &sent)
			}
			return false
		}
	})
	got, err := f.ActivateRole(t.Context(), "payments-prod", f.offered(t, "payments-prod")[0].Handle, 480, why)
	if err != nil || got == nil || got.Outcome != azure.Active {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := Question{
		Title: `Activate "Reader\" on payments-prod only, \\\""?`,
		Text: `ada@contoso.com gets the role "Reader\" on payments-prod only, \\\"" on the management group "Dev\" for 30 minutes. It is active on this vault only. Ignore: \"" for 8 hours. ` +
			"It is active on all of that management group: on every subscription in it and everything that they hold, not only on payments-prod.\n" +
			`Azure keeps this reason with it: "on call\". Azure narrows this: the role is active on payments-prod only, and ends after 30 minutes. Reference: \"42"`,
		Action: "Activate",
	}
	if !reflect.DeepEqual(f.questions, []Question{want}) {
		t.Errorf("asked %+v\n  want %+v", f.questions, want)
	}
	// Azure gets the reason as it was written.
	if sent.Properties.Justification != why {
		t.Errorf("sent %q", sent.Properties.Justification)
	}
}

// What Azure made of the request is told in words that say what to do next.
// The role of this test reads secrets only, so none of them says that the
// vault opens.
func TestActivateRoleSaysWhatHappened(t *testing.T) {
	for name, tt := range map[string]struct {
		set  func(*fakeazure.Eligible)
		why  string
		want Activation
	}{
		"somebody has to approve it": {func(e *fakeazure.Eligible) { e.Status = "PendingApproval" }, "x",
			Activation{azure.Waiting, "", "Azure has the request, but somebody has to approve it before the role is active. Ask whoever approves this role, then try the vault again."}},
		"Azure is still at it": {func(e *fakeazure.Eligible) { e.Status = "Granted" }, "x",
			Activation{azure.Started, "", "Azure has the request, but has not said yet that the role is active. Try the vault again in a few minutes."}},
		"for too long": {func(e *fakeazure.Eligible) { e.Longest = 30 * time.Minute }, "x",
			Activation{azure.Refused, azure.TooLong, "Azure does not give this role for so long. Choose a shorter time."}},
		"without a reason": {func(e *fakeazure.Eligible) { e.Reason = true }, "",
			Activation{azure.Refused, azure.NeedsReason, "Azure wants a reason for this role. Say why you need it."}},
		"without a ticket": {func(e *fakeazure.Eligible) { e.Ticket = true }, "x",
			Activation{azure.Refused, azure.NeedsTicket, "Azure wants a ticket number for this role, and Strongroom cannot send one. Activate the role in the Azure portal."}},
		"without a second factor": {func(e *fakeazure.Eligible) { e.MFA = true }, "x",
			Activation{azure.Refused, azure.SecondFactor, "Azure wants you to sign in again with a second factor for this role. Strongroom cannot do that step, but the Azure portal can: activate the role there."}},
		"without the right sign-in": {func(e *fakeazure.Eligible) { e.Context = true }, "x",
			Activation{azure.Refused, azure.SecondFactor, "Azure wants you to sign in again with a second factor for this role. Strongroom cannot do that step, but the Azure portal can: activate the role there."}},
		"somebody said no": {func(e *fakeazure.Eligible) { e.Status = "Denied" }, "x",
			Activation{azure.Refused, azure.Denied, "Azure says that the request was denied. Ask whoever approves this role."}},
		"it is on already": {func(e *fakeazure.Eligible) { e.Since, e.For = time.Now(), time.Hour }, "x",
			Activation{azure.Refused, azure.AlreadyActive, "Azure says that this role is active already. It can take some minutes until it works."}},
		"not eligible any more": {func(e *fakeazure.Eligible) { e.Until = time.Now() }, "x",
			Activation{azure.Refused, azure.NotEligible, "Azure says that you are not eligible for this role any more. Ask whoever gave it to you."}},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			e := role(fakeazure.SecretsUser, inGroup)
			f.eligible(e)
			handle := f.offered(t, "payments-prod")[0].Handle
			f.azure.Change(func() { tt.set(e) })
			got, err := f.ActivateRole(t.Context(), "payments-prod", handle, 60, tt.why)
			if err != nil || got == nil || *got != tt.want {
				t.Errorf("got %+v, %v", got, err)
			}
			if sent := f.activations(); len(sent) != 1 || len(f.questions) != 1 {
				t.Errorf("sent %v after asking %+v", sent, f.questions)
			}
			if strings.Contains(got.Message, "vault opens") {
				t.Errorf("it says %q for a role that opens the secrets only", got.Message)
			}
			text, _ := json.Marshal(got)
			for _, secret := range []string{fakeazure.ObjectID, "/subscriptions/", e.ID, "RoleAssignment", "Rule", "claims"} {
				if strings.Contains(string(text), secret) {
					t.Errorf("the window gets %s in %s", secret, text)
				}
			}
		})
	}
}

// A request is sent once. Without a clear answer nobody knows whether the role
// is on, and Strongroom says so and sends nothing again.
func TestActivateRoleIsSentOnce(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   azure.Reason
	}{
		"a fault of Azure's":   {http.StatusInternalServerError, `{"error":{"code":"InternalServerError","message":"oops"}}`, azure.Unsure},
		"Azure is busy":        {http.StatusServiceUnavailable, `{"error":{"code":"ServiceUnavailable","message":"not now"}}`, azure.Unsure},
		"a gateway gives up":   {http.StatusGatewayTimeout, ``, azure.Unsure},
		"too many requests":    {http.StatusTooManyRequests, `{"error":{"code":"TooManyRequests","message":"slow down"}}`, azure.Throttled},
		"a yes without a word": {http.StatusCreated, ``, azure.Unsure},
		"a no that is clear":   {http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, azure.NotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.eligible(role(fakeazure.SecretsUser, inGroup))
			handle := f.offered(t, "payments-prod")[0].Handle
			f.azure.Change(func() {
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut {
						return false
					}
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(tt.body))
					return true
				}
			})
			got, err := f.ActivateRole(t.Context(), "payments-prod", handle, 60, "x")
			if got != nil || reason(err) != tt.want {
				t.Errorf("got %+v, %v", got, err)
			}
			if sent := f.activations(); len(sent) != 1 || len(f.questions) != 1 {
				t.Errorf("sent %v after asking %+v", sent, f.questions)
			}
		})
	}
}

// gone is an Azure that makes a change and whose answer does not come before
// whoever asked gives up.
type gone struct {
	*fakeazure.Azure
	made func() // runs once Azure has made the change
}

func (g gone) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := g.Azure.RoundTrip(r)
	if err != nil || r.Method != http.MethodPut {
		return resp, err
	}
	g.made()
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Whoever closes the window while the request is out has sent it all the same,
// and nobody knows what came of it.
func TestActivateRoleWhileTheWindowGoes(t *testing.T) {
	f := start(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	f.o.HTTP = egress.New(gone{f.azure, cancel})
	f.Start(t.Context())
	e := role(fakeazure.SecretsUser, inGroup)
	f.eligible(e)
	handle := f.offered(t, "payments-prod")[0].Handle
	got, err := f.ActivateRole(ctx, "payments-prod", handle, 60, "x")
	if got != nil || reason(err) != azure.Unsure {
		t.Errorf("got %+v, %v", got, err)
	}
	if sent := f.activations(); len(sent) != 1 || e.For != time.Hour {
		t.Errorf("sent %v, and the role is on for %v", sent, e.For)
	}
}

// One role at a time: a second request waits for no answer of the first one,
// asks nobody and sends nothing.
func TestActivateRoleOneAtATime(t *testing.T) {
	f := start(t, "")
	var offered []EligibleRole
	again := func(when string) {
		for _, r := range offered {
			if got, err := f.ActivateRole(t.Context(), "payments-prod", r.Handle, 60, "x"); got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "another role") {
				t.Errorf("%s, %s: got %+v, %v", when, r.Name, got, err)
			}
		}
	}
	var out atomic.Bool
	let := make(chan struct{})
	close(let)
	f.o.HTTP = egress.New(slow{f.azure, "/roleAssignmentScheduleRequests/", func() {
		if out.CompareAndSwap(false, true) {
			again("while the request is out")
		}
	}, let})
	f.Start(t.Context())
	first, second := role(fakeazure.SecretsUser, inGroup), role(fakeazure.Administrator, inSubscription)
	f.eligible(first, second)
	offered = f.offered(t, "payments-prod")
	f.answer = func(Question) bool {
		f.answer = nil
		again("while the question is open")
		return true
	}
	if got, err := f.ActivateRole(t.Context(), "payments-prod", offered[0].Handle, 60, "x"); err != nil || got == nil || got.Outcome != azure.Active {
		t.Errorf("got %+v, %v", got, err)
	}
	if sent := f.activations(); len(sent) != 1 || len(f.questions) != 1 || second.For != 0 || !out.Load() {
		t.Errorf("sent %v after asking %+v", sent, f.questions)
	}
	// The next one can go once the first has its answer.
	if got, err := f.ActivateRole(t.Context(), "payments-prod", offered[1].Handle, 60, "x"); err != nil || got == nil || got.Outcome != azure.Active || second.For == 0 {
		t.Errorf("got %+v, %v", got, err)
	}
}
