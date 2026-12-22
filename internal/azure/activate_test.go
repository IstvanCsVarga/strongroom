package azure

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// Where the vaults of these tests are, and a management group above them.
const (
	inSubscription = "/subscriptions/00000000-0000-0000-0000-00000000000a"
	inGroup        = inSubscription + "/resourceGroups/RG-Shared"
	inManagement   = "/providers/Microsoft.Management/managementGroups/contoso"
)

// Roles that somebody at Contoso has made.
const (
	custom = "cccccccc-0000-0000-0000-000000000001"
	purger = "cccccccc-0000-0000-0000-000000000002"
	keeper = "cccccccc-0000-0000-0000-000000000003"
)

func eligible(role, scope string) *fakeazure.Eligible {
	return &fakeazure.Eligible{ID: uuid.NewV4().String(), Role: role, Scope: scope}
}

// refused is a vault that uses Azure roles, of which the user has none.
func refused(eligible ...*fakeazure.Eligible) *fakeazure.Vault {
	v := vault("myvault")
	v.RBAC, v.Refuse, v.Eligible = new(true), fakeazure.NoRole, eligible
	v.Secrets = []*fakeazure.Object{secret("a")}
	return v
}

// roles lists what was found as "role, place, where".
func roles(found []Eligible) []string {
	var all []string
	for _, r := range found {
		all = append(all, r.Role+", "+string(r.Place)+", "+r.Where)
	}
	return all
}

// asksAbout lists the requests about roles that are given for a time.
func asksAbout(az *fakeazure.Azure) []string {
	return slices.DeleteFunc(az.Requests(), func(r string) bool { return !strings.Contains(r, "/providers/Microsoft.Authorization/") })
}

// The user may switch on a role for the vault, or for anything that Azure has
// above it. Only a role that lets somebody read what is in a vault helps, and
// only one that is not on already.
func TestEligible(t *testing.T) {
	until := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)
	v := refused()
	v.Roles = []string{fakeazure.Reader}
	wide := eligible(fakeazure.Administrator, inGroup)
	wide.Until = until
	wider := eligible(fakeazure.SecretsUser, inSubscription)
	wider.Group = "bbbbbbbb-0000-0000-0000-000000000002"
	widest := eligible(fakeazure.SecretsUser, inManagement)
	widest.Place = "Contoso (all of it)"
	on := eligible(keeper, inSubscription)
	on.Since, on.For = time.Now(), time.Hour
	v.Eligible = []*fakeazure.Eligible{
		widest, wider, wide, eligible(fakeazure.SecretsUser, v.ID()),
		on,                                 // it is on already
		eligible(fakeazure.Reader, v.ID()), // the user has it for good
		eligible(fakeazure.Owner, v.ID()),  // it reads nothing in a vault
		eligible(custom, inSubscription),   // nor does this one
		eligible(purger, inSubscription),   // nor this one
		eligible(fakeazure.SecretsUser, wide.Scope+"/providers/Microsoft.KeyVault/vaults/other"), // not above this vault
		eligible(fakeazure.SecretsUser, v.ID()+"/secrets/a"),                                     // nor is this
		eligible(fakeazure.SecretsUser, inSubscription+"/resourceGroups/other"),                  // nor this
	}
	client, az, known := listed(t, v)
	az.Roles[custom] = &fakeazure.Role{Name: "Custom", DataActions: []string{"Microsoft.KeyVault/vaults/*", "Microsoft.Storage/*"}, NotDataActions: []string{"Microsoft.KeyVault/*"}}
	az.Roles[purger] = &fakeazure.Role{Name: "Purger", DataActions: []string{"Microsoft.KeyVault/vaults/secrets/purge/action", "Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read"}}
	az.Roles[keeper] = &fakeazure.Role{Name: "Keeper", DataActions: []string{"Microsoft.KeyVault/vaults/*"}}
	found, why, err := client.Eligible(t.Context(), known)
	if err != nil || why != nil {
		t.Fatalf("got %v, %v", why, err)
	}
	want := []string{
		"Key Vault Secrets User, vault, myvault",
		"Key Vault Administrator, resource-group, RG-Shared",
		"Key Vault Secrets User, subscription, Production",
		"Key Vault Secrets User, management-group, Contoso (all of it)",
	}
	if got := roles(found); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if found[0].Until != nil || found[1].Until == nil || !found[1].Until.Equal(until) {
		t.Errorf("until %v and %v", found[0].Until, found[1].Until)
	}
	// Each says what of the vault it opens.
	if secrets, all := []Kind{Secret}, []Kind{Secret, Key, Certificate}; !slices.Equal(found[0].Reads, secrets) || !slices.Equal(found[1].Reads, all) || !slices.Equal(found[2].Reads, secrets) {
		t.Errorf("they read %q, %q and %q", found[0].Reads, found[1].Reads, found[2].Reads)
	}
	// The vault's settings, the two lists, and each role once.
	if asked := asksAbout(az); len(asked) != 2+5 {
		t.Errorf("asked %q", asked)
	}
	for _, r := range az.Requests() {
		if !strings.HasPrefix(r, "GET ") && !strings.Contains(r, "ResourceGraph") {
			t.Errorf("sent %s", r)
		}
	}
}

// Two management groups above a vault can be called the same. A role for one
// of them would read like a role for the other, in the dialog and in the
// question. So every role for such a group says the ID of its group as well,
// which no other group has.
func TestEligibleInManagementGroupsOfOneName(t *testing.T) {
	const other, third = "/providers/Microsoft.Management/managementGroups/Contoso-EU", "/providers/Microsoft.Management/managementGroups/root"
	one, two, apart, alone, plain := eligible(fakeazure.Reader, inManagement), eligible(fakeazure.Reader, other), eligible(fakeazure.SecretsUser, other), eligible(fakeazure.Administrator, third), eligible(fakeazure.Administrator, inSubscription)
	one.Place, two.Place, apart.Place, alone.Place = "Platform", "Platform", "Platform", "Tenant Root Group"
	// The same group in other letters is the same group.
	again := eligible(fakeazure.Reader, strings.ToUpper(third))
	again.Place = "Tenant Root Group"
	client, _, known := listed(t, refused(one, two, apart, alone, again, plain))
	found, why, err := client.Eligible(t.Context(), known)
	if err != nil || why != nil {
		t.Fatalf("got %v, %v", why, err)
	}
	want := []string{
		"Key Vault Administrator, subscription, Production",
		"Key Vault Administrator, management-group, Tenant Root Group", // the only group of its name
		"Key Vault Secrets User, management-group, Platform (Contoso-EU)",
		"Key Vault Reader, management-group, Platform (contoso)",
		"Key Vault Reader, management-group, Platform (Contoso-EU)",
		"Key Vault Reader, management-group, Tenant Root Group",
	}
	if got := roles(found); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// A group without a name that can be shown has its ID for one. That is not said twice.
	one.Place, two.Place = "contoso-eu\n", "contoso"
	found, _, err = client.Eligible(t.Context(), known)
	if got := roles(found); err != nil || len(got) != 6 || !slices.Equal(got[3:5], []string{"Key Vault Reader, management-group, contoso", "Key Vault Reader, management-group, contoso (Contoso-EU)"}) || got[2] != "Key Vault Secrets User, management-group, Platform" {
		t.Errorf("got %q, %v", got, err)
	}
}

// A role that is on reads the vault wherever it is on for: at the vault or at
// anything above it. To switch it on once more for another place gets the user
// nothing here, so it is not offered, whatever place the user may have it for.
func TestEligibleForARoleThatIsOn(t *testing.T) {
	const here = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/rg-shared/providers/Microsoft.KeyVault/vaults/myvault"
	for name, tt := range map[string]struct {
		on, may string // where the role is on, and where the user may switch it on
		want    []string
	}{
		"for a place above":          {inSubscription, inGroup, nil},
		"for a place below":          {inGroup, inSubscription, nil},
		"for the vault":              {here, inManagement, nil},
		"far above":                  {inManagement, here, nil},
		"for the same place":         {inGroup, inGroup, nil},
		"for a secret in the vault":  {here + "/secrets/a", here, []string{"Key Vault Secrets User, vault, myvault"}},
		"for another vault":          {inGroup + "/providers/Microsoft.KeyVault/vaults/other", inGroup, []string{"Key Vault Secrets User, resource-group, RG-Shared"}},
		"for another resource group": {inSubscription + "/resourceGroups/other", inSubscription, []string{"Key Vault Secrets User, subscription, Production"}},
	} {
		t.Run(name, func(t *testing.T) {
			on := eligible(fakeazure.SecretsUser, tt.on)
			on.Since, on.For = time.Now(), time.Hour
			other := eligible(fakeazure.Administrator, inSubscription) // another role is on as well
			other.Since, other.For = time.Now(), time.Hour
			client, _, known := listed(t, refused(on, other, eligible(fakeazure.SecretsUser, tt.may)))
			found, why, err := client.Eligible(t.Context(), known)
			if got := roles(found); err != nil || why != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %q, %v, %v; want %q", got, why, err, tt.want)
			}
		})
	}

	// So is a role that the user has for good.
	v := refused(eligible(fakeazure.Reader, inSubscription), eligible(fakeazure.SecretsUser, inSubscription))
	v.Roles = []string{fakeazure.Reader}
	client, _, known := listed(t, v)
	found, why, err := client.Eligible(t.Context(), known)
	if got := roles(found); err != nil || why != nil || !slices.Equal(got, []string{"Key Vault Secrets User, subscription, Production"}) {
		t.Errorf("got %q, %v, %v", got, why, err)
	}
}

// Azure can give a role with a condition, which holds the role to a part of
// what it names. The question could not say what such a role opens, and the
// request would name no condition. So Strongroom leaves the role out, and
// says that there is one.
func TestEligibleWithACondition(t *testing.T) {
	const condition = "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:ContainerName] StringEqualsIgnoreCase 'foo_storage_container'"
	told := &Problem{Reason: Other, Message: "Strongroom leaves out a role that Azure gives you with a condition. The Azure portal can activate it"}
	for name, tt := range map[string]struct {
		role string
		more []*fakeazure.Eligible
		want []string
		why  *Problem
	}{
		"alone":                   {fakeazure.SecretsUser, nil, nil, told},
		"with another role":       {fakeazure.SecretsUser, []*fakeazure.Eligible{eligible(fakeazure.Administrator, inSubscription)}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"with the same role":      {fakeazure.SecretsUser, []*fakeazure.Eligible{eligible(fakeazure.SecretsUser, inSubscription)}, []string{"Key Vault Secrets User, subscription, Production"}, told},
		"on a role for no vault":  {fakeazure.Owner, nil, nil, nil},
		"on a role that is on":    {keeper, nil, nil, nil},
		"on a role for elsewhere": {purger, nil, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			bound := eligible(tt.role, inGroup)
			bound.Condition = condition
			on := eligible(keeper, inSubscription)
			on.Since, on.For = time.Now(), time.Hour
			client, az, known := listed(t, refused(append([]*fakeazure.Eligible{bound, on}, tt.more...)...))
			az.Roles[keeper] = &fakeazure.Role{Name: "Keeper", DataActions: []string{"Microsoft.KeyVault/vaults/*"}}
			az.Roles[purger] = &fakeazure.Role{Name: "Purger", DataActions: []string{"Microsoft.KeyVault/vaults/secrets/purge/action"}}
			found, why, err := client.Eligible(t.Context(), known)
			if got := roles(found); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
			if got := Explain(why); (got == nil) != (tt.why == nil) || got != nil && *got != *tt.why {
				t.Errorf("it says %+v, want %+v", got, tt.why)
			}
		})
	}
}

// Azure's lists come in pages.
func TestEligibleInPages(t *testing.T) {
	v := refused(eligible(fakeazure.SecretsUser, inManagement), eligible(fakeazure.Administrator, inGroup), eligible(keeper, inSubscription), eligible(fakeazure.Reader, inGroup))
	v.Eligible[2].Since, v.Eligible[2].For = time.Now(), time.Hour
	v.Roles = []string{fakeazure.Owner, fakeazure.Contributor}
	client, az, known := listed(t, v)
	az.Roles[keeper] = &fakeazure.Role{Name: "Keeper", DataActions: []string{"Microsoft.KeyVault/vaults/*"}}
	az.RolePage = 1
	found, why, err := client.Eligible(t.Context(), known)
	if err != nil || why != nil {
		t.Fatalf("got %v, %v", why, err)
	}
	want := []string{"Key Vault Administrator, resource-group, RG-Shared", "Key Vault Reader, resource-group, RG-Shared", "Key Vault Secrets User, management-group, contoso"}
	if got := roles(found); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if asked := asksAbout(az); len(asked) != 4+3+3 {
		t.Errorf("asked %q", asked)
	}

	// A list that never ends does not keep anybody for good.
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/roleEligibilityScheduleInstances") {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://management.azure.com` + r.URL.EscapedPath() + `?$filter=asTarget()&api-version=2020-10-01&$skiptoken=1"}`))
		return true
	}
	before := len(az.Requests())
	if _, _, err := client.Eligible(t.Context(), known); err == nil || !strings.Contains(err.Error(), "no end") {
		t.Errorf("got %v", err)
	}
	if asked := len(az.Requests()) - before; asked > 30 {
		t.Errorf("asked %d times", asked)
	}
}

// Somebody with very many roles does not make Strongroom ask Azure about each
// of them: it looks at the first twenty that Azure names. One of the others
// may be the role that opens the vault, so it says that it has stopped there.
func TestEligibleWithManyRoles(t *testing.T) {
	reader := []string{"Microsoft.KeyVault/vaults/secrets/readMetadata/action"}
	told := &Problem{Reason: Other, Message: "Azure has more roles for you here than Strongroom looks at. It looked at the first 20 only, so one that opens this vault may be missing. The Azure portal has them all"}
	for name, tt := range map[string]struct {
		roles int      // that open the vault, and
		after []string // what the role allows that Azure names after them
		found int
		why   *Problem
	}{
		"as many as it looks at":        {20, nil, 20, nil},
		"one more":                      {21, nil, 20, told},
		"many more":                     {25, nil, 20, told},
		"one that opens the vault last": {0, reader, 0, told},
		"few":                           {3, reader, 4, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var may []*fakeazure.Eligible
			for range cmp.Or(tt.roles, 20) {
				may = append(may, eligible(uuid.NewV4().String(), inSubscription))
			}
			last := eligible(uuid.NewV4().String(), "")
			v := refused(append(may, last)...)
			last.Scope = v.ID()
			if tt.after == nil {
				v.Eligible = may
			}
			client, az, known := listed(t, v)
			for i, e := range may {
				az.Roles[e.Role] = &fakeazure.Role{Name: "Reader " + string(rune('A'+i))}
				if tt.roles > 0 {
					az.Roles[e.Role].DataActions = reader
				}
			}
			az.Roles[last.Role] = &fakeazure.Role{Name: "The last one", DataActions: tt.after}
			found, why, err := client.Eligible(t.Context(), known)
			if err != nil || len(found) != tt.found {
				t.Fatalf("got %q, %v", roles(found), err)
			}
			if got := Explain(why); (got == nil) != (tt.why == nil) || got != nil && *got != *tt.why {
				t.Errorf("it says %+v, want %+v", got, tt.why)
			}
			if asked := asksAbout(az); len(asked) != 2+min(len(v.Eligible), 20) {
				t.Errorf("asked %q", asked)
			}
		})
	}
}

// What Azure calls a role is in the question. A role whose name cannot be
// there as it is, is left out: the name is longer than Azure allows, or some
// of it shows nothing or more than itself. If the role would open the vault,
// Strongroom says that it has left one out, and never what the role is called.
func TestEligibleWithANameThatCannotBeShown(t *testing.T) {
	told := &Problem{Reason: Other, Message: "Strongroom leaves out a role whose name it cannot show: the name is longer than 512 characters, or not all of it can be seen. The Azure portal can activate it"}
	for name, tt := range map[string]struct {
		name    string
		actions []string
		want    []string
		why     *Problem
	}{
		"as long as Azure allows":    {strings.Repeat("x", 512), []string{"Microsoft.KeyVault/vaults/*"}, []string{strings.Repeat("x", 512) + ", resource-group, RG-Shared", "Key Vault Administrator, subscription, Production"}, nil},
		"longer":                     {strings.Repeat("x", 513), []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"none":                       {"", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"spaces":                     {"  ", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"with a line break":          {"Reader\non this vault only", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"that turns around":          {"Reader\u202e", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"that nobody sees":           {"\u3164", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"with more than is seen":     {"Reader\U000e0121\U000e0122", []string{"Microsoft.KeyVault/vaults/*"}, []string{"Key Vault Administrator, subscription, Production"}, told},
		"of a role that opens none":  {"Reader\non this vault only", nil, []string{"Key Vault Administrator, subscription, Production"}, nil},
		"too long, and opening none": {strings.Repeat("x", 513), []string{"Microsoft.Storage/*"}, []string{"Key Vault Administrator, subscription, Production"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			client, az, known := listed(t, refused(eligible(custom, inGroup), eligible(fakeazure.Administrator, inSubscription)))
			az.Roles[custom] = &fakeazure.Role{Name: tt.name, DataActions: tt.actions}
			found, why, err := client.Eligible(t.Context(), known)
			if got := roles(found); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
			got := Explain(why)
			if (got == nil) != (tt.why == nil) || got != nil && *got != *tt.why {
				t.Errorf("it says %+v, want %+v", got, tt.why)
			}
			if got != nil && tt.name != "" && strings.Contains(got.Message, tt.name) {
				t.Errorf("it says %q", got.Message)
			}
		})
	}
}

// A link to the rest of a list is Azure's, but something on the way could have
// written it. Strongroom's token for Azure goes nowhere else, and neither does
// it ask for anything but the rest of what it asked for.
func TestEligibleStaysWhereItAsked(t *testing.T) {
	for _, link := range []string{
		"https://evil.example/subscriptions/x?api-version=2020-10-01",
		"https://evil.example/PATH?$filter=asTarget()&api-version=2020-10-01&$skiptoken=1",
		"https://management.azure.com:8443/PATH?$filter=asTarget()&api-version=2020-10-01&$skiptoken=1",
		"https://somebody@management.azure.com/PATH?$filter=asTarget()&api-version=2020-10-01&$skiptoken=1",
		"http://management.azure.com/PATH?$filter=asTarget()&api-version=2020-10-01&$skiptoken=1",
		"https://management.azure.com@evil.example/PATH?api-version=2020-10-01",
		"https://management.azure.com/subscriptions/00000000-0000-0000-0000-00000000000a/providers/Microsoft.Authorization/roleEligibilityScheduleInstances?api-version=2020-10-01",
		"https://management.azure.com/PATH/../../../../../tenants?api-version=2020-10-01",
		"/PATH?api-version=2020-10-01",
		"%",
	} {
		v := refused(eligible(fakeazure.SecretsUser, inGroup))
		client, az, known := listed(t, v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/roleEligibilityScheduleInstances") || r.URL.Query().Has("$skiptoken") {
				return false
			}
			next, _ := json.Marshal(strings.ReplaceAll(link, "/PATH", r.URL.EscapedPath()))
			_, _ = w.Write([]byte(`{"value":[],"nextLink":` + string(next) + `}`))
			return true
		}
		found, why, err := client.Eligible(t.Context(), known)
		if err == nil || !strings.Contains(err.Error(), "does not follow") || why != nil || len(found) != 0 {
			t.Errorf("%s: got %v, %v, %v", link, found, why, err)
		}
		if asked := asksAbout(az); len(asked) != 1 {
			t.Errorf("%s: asked %q", link, asked)
		}
	}
}

// Not every tenant has roles for a time, and not everybody may read what a role
// is. Azure's no to that says that there is nothing to switch on, and why. It
// is no reason to sign in again, and nothing that keeps the vault's tab from
// saying what it has to say.
func TestEligibleWhereAzureSaysNo(t *testing.T) {
	const eligibility, assignments, definition = "/roleEligibilityScheduleInstances", "/roleAssignmentScheduleInstances", "/roleDefinitions/" + fakeazure.SecretsUser
	for name, tt := range map[string]struct {
		at     string
		status int
		body   string
		want   Reason // of what is said about there being nothing
		fails  Reason // or of the error
		left   int    // how many roles are found all the same
	}{
		"no licence":                    {eligibility, http.StatusBadRequest, `{"error":{"code":"AadPremiumLicenseRequired","message":"The tenant needs to have Microsoft Entra ID P2 or Microsoft Entra ID Governance license."}}`, Other, "", 0},
		"may not ask":                   {eligibility, http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, NotAllowed, "", 0},
		"nothing of the kind":           {eligibility, http.StatusNotFound, `{"error":{"code":"ResourceNotFound","message":"not here"}}`, NotFound, "", 0},
		"may not ask what is on":        {assignments, http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, NotAllowed, "", 0},
		"may not read one of the roles": {definition, http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, NotAllowed, "", 1},
		"one of the roles is gone":      {definition, http.StatusNotFound, `{"error":{"code":"RoleDefinitionDoesNotExist","message":"gone"}}`, NotFound, "", 1},
		"the vault is gone":             {"/vaults/myvault", http.StatusNotFound, `{"error":{"code":"ResourceNotFound","message":"not here"}}`, NotFound, "", 0},
		// These are not Azure's, or not a no to the question whether there is anything.
		"a no that is not Azure's":            {eligibility, http.StatusForbidden, `not allowed here`, "", Other, 0},
		"a question that Azure does not take": {eligibility, http.StatusBadRequest, `{"error":{"code":"InvalidFilter","message":"not like that"}}`, "", Other, 0},
		"a token that Azure does not take":    {eligibility, http.StatusUnauthorized, `{"error":{"code":"InvalidAuthenticationToken","message":"not this one"}}`, "", Other, 0},
		"something in the way":                {assignments, http.StatusConflict, `{"error":{"code":"Conflict","message":"not now"}}`, "", Other, 0},
		"too many requests":                   {eligibility, http.StatusTooManyRequests, `{"error":{"code":"TooManyRequests","message":"slow down"}}`, "", Throttled, 0},
		"a fault":                             {assignments, http.StatusInternalServerError, `{"error":{"code":"InternalServerError","message":"oops"}}`, "", Other, 0},
		"a fault about a role":                {definition, http.StatusBadGateway, `oops`, "", Other, 0},
		"a web page":                          {eligibility, http.StatusOK, `<html>sign in to the hotel's network</html>`, "", Intercepted, 0},
	} {
		t.Run(name, func(t *testing.T) {
			client, az, known := listed(t, refused(eligible(fakeazure.SecretsUser, inGroup), eligible(fakeazure.Administrator, inGroup)))
			client.options.Retry.RetryDelay = time.Millisecond
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, tt.at) {
					return false
				}
				if strings.HasPrefix(tt.body, "<") {
					w.Header().Set("Content-Type", "text/html")
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
				return true
			}
			found, why, err := client.Eligible(t.Context(), known)
			if tt.fails != "" {
				if p := Explain(err); p == nil || p.Reason != tt.fails || why != nil || len(found) != 0 {
					t.Errorf("got %v, %v, %+v", found, why, p)
				}
				return
			}
			if p := Explain(why); err != nil || p == nil || p.Reason != tt.want || p.Message == "" || len(found) != tt.left {
				t.Errorf("got %v, %+v, %v", found, p, err)
			}
		})
	}
}

// Whoever has to sign in again hears that, and so does whoever is offline.
func TestEligibleWithoutAzure(t *testing.T) {
	need := &auth.SignInRequiredError{Err: errors.New("sign in again")}
	az := &losing{Azure: fakeazure.New(refused(eligible(fakeazure.SecretsUser, inGroup))), lost: func(*http.Request) bool { return false }}
	cred := &fakeCredential{short: true}
	client := New(cred, egress.New(az))
	client.options.Retry.RetryDelay = time.Millisecond
	vaults, err := client.Vaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cred.err = need
	if found, why, err := client.Eligible(t.Context(), vaults[0]); !errors.Is(err, need) || why != nil || len(found) != 0 {
		t.Errorf("got %v, %v, %v", found, why, err)
	}
	cred.err = nil
	az.lost = func(*http.Request) bool { return true }
	found, why, err := client.Eligible(t.Context(), vaults[0])
	if p := Explain(err); p == nil || p.Reason != Unreachable || why != nil || len(found) != 0 {
		t.Errorf("got %v, %v, %+v", found, why, p)
	}
}

// A role means nothing to a vault that uses access policies, so nobody should
// switch one on for it.
func TestEligibleNeedsRoles(t *testing.T) {
	v := refused(eligible(fakeazure.SecretsUser, inGroup))
	client, az, known := listed(t, v)
	for _, rbac := range []*bool{nil, new(false)} { // nil is what old vaults say
		v.RBAC = rbac
		found, why, err := client.Eligible(t.Context(), known)
		if p := Explain(why); err != nil || p == nil || p.Reason != NoPolicy || len(found) != 0 {
			t.Errorf("got %v, %+v, %v", found, p, err)
		}
	}
	if asked := asksAbout(az); len(asked) != 0 {
		t.Errorf("asked %q", asked)
	}
}

// What Azure says about a role ends up in a question to the user and in the
// address of a request. So a role is left out if it is not where Azure keeps
// such things, and a place whose name could pass for something else is called
// by its ID.
func TestEligibleReadsWithCare(t *testing.T) {
	const at = "/providers/Microsoft.Authorization/roleDefinitions/"
	const role = at + fakeazure.SecretsUser
	schedule := inGroup + "/providers/Microsoft.Authorization/roleEligibilitySchedules/" + uuid.NewV4().String()
	for name, tt := range map[string]struct {
		scope, role, schedule, name, place string
		want                               []string
	}{
		"as it should be":                  {inGroup, inSubscription + role, schedule, "Key Vault Secrets User", "", []string{"Key Vault Secrets User, resource-group, RG-Shared"}},
		"in other letters":                 {strings.ToUpper(inGroup), strings.ToUpper(inSubscription + role), strings.ToUpper(schedule), "Reader of secrets", "", []string{"Reader of secrets, resource-group, RG-SHARED"}},
		"a role of the tenant":             {inManagement, role, schedule, "Key Vault Secrets User", "Contoso", []string{"Key Vault Secrets User, management-group, Contoso"}},
		"a role of a management group":     {inManagement, inManagement + role, schedule, "Key Vault Secrets User", "", []string{"Key Vault Secrets User, management-group, contoso"}},
		"a place with an odd name":         {inManagement, role, schedule, "Key Vault Secrets User", "Contoso\nand nothing else", []string{"Key Vault Secrets User, management-group, contoso"}},
		"a place with a long name":         {inManagement, role, schedule, "Key Vault Secrets User", strings.Repeat("x", 129), []string{"Key Vault Secrets User, management-group, contoso"}},
		"a place whose name nobody sees":   {inManagement, role, schedule, "Key Vault Secrets User", "\u2800", []string{"Key Vault Secrets User, management-group, contoso"}},
		"a role from elsewhere":            {inGroup, "/subscriptions/00000000-0000-0000-0000-00000000000b" + role, schedule, "Key Vault Secrets User", "", nil},
		"a role that is an address":        {inGroup, "https://evil.example" + role, schedule, "Key Vault Secrets User", "", nil},
		"a role that is no role":           {inGroup, inSubscription + "/providers/Microsoft.Authorization/roleAssignments/" + fakeazure.SecretsUser, schedule, "Key Vault Secrets User", "", nil},
		"a role that leaves its place":     {inGroup, inSubscription + "/providers/Microsoft.Authorization/roleDefinitions/..", schedule, "Key Vault Secrets User", "", nil},
		"a role with more to it":           {inGroup, inSubscription + role + "/x", schedule, "Key Vault Secrets User", "", nil},
		"a role with more before its name": {inGroup, inSubscription + at + "x" + fakeazure.SecretsUser, schedule, "Key Vault Secrets User", "", nil},
		"a role with more after its name":  {inGroup, inSubscription + role + "x", schedule, "Key Vault Secrets User", "", nil},
		"a role with a question":           {inGroup, inSubscription + at + "x?y=" + fakeazure.SecretsUser, schedule, "Key Vault Secrets User", "", nil},
		"a role with an escape":            {inGroup, inSubscription + at + "..%2F" + fakeazure.SecretsUser, schedule, "Key Vault Secrets User", "", nil},
		"no role":                          {inGroup, "", schedule, "Key Vault Secrets User", "", nil},
		"an eligibility without a name":    {inGroup, inSubscription + role, "", "Key Vault Secrets User", "", nil},
		"an eligibility with an odd name":  {inGroup, inSubscription + role, inGroup + "/providers/Microsoft.Authorization/roleEligibilitySchedules/../x", "Key Vault Secrets User", "", nil},
		"a place that leaves its place":    {"/providers/Microsoft.Management/managementGroups/..", role, schedule, "Key Vault Secrets User", "", nil},
		"a place with a host":              {"/providers/Microsoft.Management/managementGroups/x@evil.example", role, schedule, "Key Vault Secrets User", "", nil},
		"a place with a question":          {"/providers/Microsoft.Management/managementGroups/x?y", role, schedule, "Key Vault Secrets User", "", nil},
		"a place below a management group": {inManagement + "/subscriptions/x", role, schedule, "Key Vault Secrets User", "", nil},
		"the whole tenant":                 {"/", role, schedule, "Key Vault Secrets User", "", nil},
		"no place":                         {"", role, schedule, "Key Vault Secrets User", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			client, az, known := listed(t, refused())
			var asked []string
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				switch {
				case strings.HasSuffix(r.URL.Path, "/roleEligibilityScheduleInstances"):
					one := map[string]any{"properties": map[string]any{
						"scope": tt.scope, "roleDefinitionId": tt.role, "roleEligibilityScheduleId": tt.schedule, "endDateTime": "tomorrow",
						"expandedProperties": map[string]any{"scope": map[string]any{"displayName": tt.place}, "roleDefinition": map[string]any{"displayName": "Not this name"}},
					}}
					_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{one}})
				case strings.Contains(r.URL.Path, "/roleDefinitions/"):
					asked = append(asked, r.URL.Path)
					_ = json.NewEncoder(w).Encode(map[string]any{"properties": map[string]any{
						"roleName": tt.name, "permissions": []any{map[string]any{"dataActions": []string{"microsoft.keyvault/VAULTS/secrets/*"}}},
					}})
				default:
					return false
				}
				return true
			}
			found, why, err := client.Eligible(t.Context(), known)
			if got := roles(found); err != nil || why != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %q, %v, %v; want %q", got, why, err, tt.want)
			}
			if len(found) == 1 && found[0].Until != nil {
				t.Errorf("until %v", found[0].Until)
			}
			// What the role allows is read at the vault, wherever Azure's list has the role.
			for _, path := range asked {
				if path != known.Path()+"/providers/Microsoft.Authorization/roleDefinitions/"+fakeazure.SecretsUser {
					t.Errorf("asked for %s", path)
				}
			}
		})
	}
}

// Somebody can be eligible for a role on a subscription or a management group
// and may read only lower, such as in the vault's resource group. Azure shows
// them what a role is where they may read. So Strongroom asks at the vault
// itself, which is below every place that a role can be for, and not where
// Azure's list has the role.
func TestEligibleReadsWhatARoleIsAtTheVault(t *testing.T) {
	v := refused(eligible(fakeazure.SecretsUser, inSubscription), eligible(fakeazure.Administrator, inManagement), eligible(custom, inGroup))
	for name, from := range map[string]string{"the resource group": inGroup, "the vault": v.ID(), "everywhere": ""} {
		client, az, known := listed(t, v)
		az.Roles[custom] = &fakeazure.Role{Name: "Reader of Contoso", DataActions: []string{"Microsoft.KeyVault/vaults/*/read"}}
		az.ReadsFrom = from
		found, why, err := client.Eligible(t.Context(), known)
		want := []string{"Reader of Contoso, resource-group, RG-Shared", "Key Vault Secrets User, subscription, Production", "Key Vault Administrator, management-group, contoso"}
		if got := roles(found); err != nil || why != nil || !slices.Equal(got, want) {
			t.Errorf("may read from %s: got %q, %v, %v", name, got, why, err)
		}
	}
	// A user who may not read there either finds no role, and hears why.
	client, az, known := listed(t, v)
	az.ReadsFrom = v.ID() + "/secrets/a"
	found, why, err := client.Eligible(t.Context(), known)
	if p := Explain(why); err != nil || p == nil || p.Reason != NotAllowed || len(found) != 0 {
		t.Errorf("got %q, %+v, %v", roles(found), p, err)
	}
}

// A name from Azure and a reason from the window are shown in a question. Go
// calls some characters printable that show nothing: fillers and blanks that
// count as letters or symbols, and marks that only say how the character
// before them is drawn. A text with one of them could look like another one,
// or like nothing at all. Accents are marks too, and a language writes a few
// of them on a letter. More of them in a row are drawn over the lines above
// and below, and over what stands there.
func TestShown(t *testing.T) {
	for _, text := range []string{
		"Key Vault Secrets User", "Leser für Schlüssel (täglich)", "读者", "a b", `it said "yes" \ no`, strings.Repeat("x", 128),
		"Vie\u0323\u0302t Nam", "ที่นี่", "שָׁלוֹם", "a\u0300\u0301\u0302\u0303", strings.Repeat("e\u0301\u0302\u0303\u0304", 25),
	} {
		if !Shown(text, 128) {
			t.Errorf("%+q cannot be shown", text)
		}
	}
	for name, text := range map[string]string{
		"nothing":                   "",
		"a space":                   " ",
		"spaces":                    "   ",
		"too long":                  strings.Repeat("x", 129),
		"too long in other letters": strings.Repeat("ä", 129),
		"a line break":              "a\nb",
		"a tab":                     "a\tb",
		"a space of another kind":   "a\u00a0b",
		"a mark that turns around":  "Reader\u202e",
		"a space without width":     "a\u200bb",
		"not a text":                "a\xffb",
		"a Hangul filler":           "\u3164",
		"a Hangul filler in a name": "Reader\u3164",
		"another one":               "\u115f",
		"and another":               "\u1160",
		"a filler of half width":    "\uffa0",
		"the blank of Braille":      "\u2800",
		"a blank hieroglyph":        "\U00013441",
		"half a blank one":          "Reader\U00013442",
		"a joiner of graphemes":     "a\u034f",
		"a variation selector":      "a\ufe0f",
		"a later one":               "\U000e0100",
		"a word in such selectors":  "Reader\U000e0121\U000e0122",
		"a Mongolian one":           "a\u180b",
		"a tag":                     "a\U000e0041",
		"five accents on a letter":  "a\u0300\u0301\u0302\u0303\u0304",
		"marks piled on a letter":   "a" + strings.Repeat("\u0337\u0336\u0489", 40),
		"marks piled on nothing":    "\u0300\u0301\u0302\u0303\u0304",
		"marks at the end":          "shop.contoso.com" + strings.Repeat("\u0489", 5),
	} {
		if Shown(text, 128) {
			t.Errorf("%s: %+q counts as a text that can be shown", name, text)
		}
	}
}

// A role that lists the secrets shows their names. Their values are another
// thing, which Key Vault Reader does not have. The window says which role
// reads them, and of the roles for one place those come first.
func TestEligibleSaysWhichRolesReadValues(t *testing.T) {
	const lister, getter = custom, purger
	v := refused()
	v.Eligible = []*fakeazure.Eligible{
		eligible(fakeazure.Reader, inGroup), eligible(fakeazure.SecretsUser, inGroup), eligible(fakeazure.Administrator, inGroup),
		eligible(fakeazure.Reader, v.ID()), eligible(lister, inSubscription), eligible(getter, inSubscription),
	}
	client, az, known := listed(t, v)
	az.Roles[lister] = &fakeazure.Role{Name: "Lister", DataActions: []string{"Microsoft.KeyVault/vaults/*"}, NotDataActions: []string{"Microsoft.KeyVault/vaults/secrets/getSecret/action"}}
	// One that reads values and lists no secrets shows none, so it reads no value in Strongroom.
	az.Roles[getter] = &fakeazure.Role{Name: "Getter", DataActions: []string{"Microsoft.KeyVault/vaults/secrets/getSecret/action", "Microsoft.KeyVault/vaults/keys/read"}}
	found, why, err := client.Eligible(t.Context(), known)
	if err != nil || why != nil {
		t.Fatalf("got %v, %v", why, err)
	}
	var got []string
	for _, r := range found {
		got = append(got, fmt.Sprintf("%s, %s, %q, %v", r.Role, r.Place, r.Reads, r.Values))
	}
	want := []string{
		`Key Vault Reader, vault, ["secret" "key" "certificate"], false`,
		`Key Vault Administrator, resource-group, ["secret" "key" "certificate"], true`,
		`Key Vault Secrets User, resource-group, ["secret"], true`,
		`Key Vault Reader, resource-group, ["secret" "key" "certificate"], false`,
		`Getter, subscription, ["key"], false`,
		`Lister, subscription, ["secret" "key" "certificate"], false`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// Whether a role reads the value of a secret is written in the same patterns
// as what it lists, and what a part of the role takes away counts the same.
func TestRolesThatReadValues(t *testing.T) {
	const list, get = "Microsoft.KeyVault/vaults/secrets/readMetadata/action", "Microsoft.KeyVault/vaults/secrets/getSecret/action"
	for _, tt := range []struct {
		parts []permission
		want  bool
	}{
		{[]permission{{Data: []string{"*"}}}, true},
		{[]permission{{Data: []string{"Microsoft.KeyVault/vaults/secrets/*"}}}, true},
		{[]permission{{Data: []string{list, "microsoft.keyvault/vaults/secrets/getsecret/action"}}}, true}, // Key Vault Secrets User
		{[]permission{{Data: []string{"Microsoft.KeyVault/vaults/*/read", list}}}, false},                  // Key Vault Reader
		{[]permission{{Data: []string{list}}}, false},
		{[]permission{{Data: []string{get}}}, false}, // it lists none
		{[]permission{{Data: []string{"Microsoft.KeyVault/vaults/*"}, Not: []string{get}}}, false},
		{[]permission{{Data: []string{"Microsoft.KeyVault/vaults/*"}, Not: []string{"Microsoft.KeyVault/vaults/secrets/get*"}}}, false},
		{[]permission{{Data: []string{list}}, {Data: []string{get}}}, true},
		{[]permission{{Data: []string{list, get}, Not: []string{get}}, {Data: []string{"Microsoft.Storage/*"}}}, false},
		{[]permission{{Data: []string{list, get}, Not: []string{get}}, {Data: []string{get}}}, true},
		{nil, false},
	} {
		var d definition
		d.Properties.Permissions = tt.parts
		if got := d.values(); got != tt.want {
			t.Errorf("%+v: got %v", tt.parts, got)
		}
	}
}

// What a role lets people do is written in patterns, and it is for each kind
// by itself: a role can read secrets and no keys.
func TestRolesThatRead(t *testing.T) {
	const all = "secret key certificate"
	read := func(parts ...permission) string {
		var d definition
		d.Properties.Permissions = parts
		var kinds []string
		for _, k := range d.reads() {
			kinds = append(kinds, string(k))
		}
		return strings.Join(kinds, " ")
	}
	for _, tt := range []struct {
		data, not []string
		want      string
	}{
		{[]string{"*"}, nil, all},
		{[]string{"Microsoft.KeyVault/*"}, nil, all},
		{[]string{"Microsoft.KeyVault/vaults/*"}, nil, all},
		{[]string{"Microsoft.KeyVault/vaults/*/read", "Microsoft.KeyVault/vaults/secrets/readMetadata/action"}, nil, all}, // Key Vault Reader
		{[]string{"Microsoft.KeyVault/vaults/*/read"}, nil, "key certificate"},
		{[]string{"microsoft.keyvault/vaults/secrets/readmetadata/action"}, nil, "secret"},
		{[]string{"Microsoft.KeyVault/vaults/secrets/readMetadata/action"}, nil, "secret"},
		// To read a value is not to list: Strongroom shows what it can list.
		{[]string{"Microsoft.KeyVault/vaults/secrets/getSecret/action"}, nil, ""},
		{[]string{"Microsoft.KeyVault/vaults/secrets/getSecret/action", "Microsoft.KeyVault/vaults/keys/read"}, nil, "key"},
		{[]string{"Microsoft.KeyVault/vaults/secrets/getSecret/action", "Microsoft.KeyVault/vaults/secrets/readMetadata/action"}, nil, "secret"}, // Key Vault Secrets User
		{[]string{"Microsoft.KeyVault/vaults/keys/read"}, nil, "key"},
		{[]string{"Microsoft.KeyVault/vaults/certificates/read"}, nil, "certificate"},
		{[]string{"Microsoft.KeyVault/vaults/certificates/read", "Microsoft.KeyVault/vaults/secrets/*"}, nil, "secret certificate"},
		{[]string{"Microsoft.KeyVault/vaults/*"}, []string{"Microsoft.KeyVault/vaults/secrets/*"}, "key certificate"},
		{[]string{"Microsoft.KeyVault/vaults/*"}, []string{"Microsoft.KeyVault/vaults/keys/*", "Microsoft.KeyVault/vaults/certificates/read"}, "secret"},
		{[]string{"*/read"}, nil, "key certificate"},
		// With two stars, what is between them counts where it comes first.
		{[]string{"Microsoft.KeyVault/*/*/read"}, nil, "key certificate"},
		{[]string{"*/*/*/read*"}, nil, all},
		{[]string{"Microsoft.KeyVault/*/secrets/*/read"}, nil, ""},
		{nil, nil, ""},
		{[]string{""}, nil, ""},
		{[]string{"Microsoft.Storage/*"}, nil, ""},
		{[]string{"Microsoft.KeyVault/vaults/secrets/setSecret/action", "Microsoft.KeyVault/vaults/secrets/delete"}, nil, ""},
		{[]string{"Microsoft.KeyVault/vaults/keys/readX"}, nil, ""},
		{[]string{"Microsoft.KeyVault/vaults/keys"}, nil, ""},
		{[]string{"X*Microsoft.KeyVault/vaults/keys/read"}, nil, ""},
		{[]string{"Microsoft.KeyVault/vaults/*"}, []string{"Microsoft.KeyVault/*"}, ""},
		{[]string{"*"}, []string{"*"}, ""},
	} {
		if got := read(permission{Data: tt.data, Not: tt.not}); got != tt.want {
			t.Errorf("%q without %q: got %q, want %q", tt.data, tt.not, got, tt.want)
		}
	}
	// A role can have several parts. What one of them takes away, it takes from
	// what it gives itself, and not from what another part gives.
	const list, keys = "Microsoft.KeyVault/vaults/secrets/readMetadata/action", "Microsoft.KeyVault/vaults/keys/read"
	for _, tt := range []struct {
		parts []permission
		want  string
	}{
		{[]permission{{Data: []string{list}}, {Not: []string{"*"}}}, "secret"},
		{[]permission{{Data: []string{list}, Not: []string{list}}, {Data: []string{list}}}, "secret"},
		{[]permission{{Data: []string{list}, Not: []string{list}}, {Data: []string{"Microsoft.Storage/*"}}}, ""},
		{[]permission{{}, {Data: []string{"*"}}}, all},
		{[]permission{{Data: []string{keys}}, {Data: []string{list}}}, "secret key"},
		{[]permission{{Data: []string{"*"}, Not: []string{keys}}, {Data: []string{keys}}}, all},
	} {
		if got := read(tt.parts...); got != tt.want {
			t.Errorf("%+v: got %q, want %q", tt.parts, got, tt.want)
		}
	}
}

// Azure's answers to these questions can stall like any other, and nobody
// should wait for them for good.
func TestEligibleWhoseAnswerNeverEnds(t *testing.T) {
	for _, at := range []string{"/vaults/myvault", "/roleEligibilityScheduleInstances", "/roleAssignmentScheduleInstances", "/roleDefinitions/" + fakeazure.SecretsUser} {
		t.Run(at, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := &losing{Azure: fakeazure.New(refused(eligible(fakeazure.SecretsUser, inGroup))), lost: func(*http.Request) bool { return false }}
				az.stuck = func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, at) }
				client := New(&fakeCredential{}, egress.New(az))
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				_, why, err := client.Eligible(t.Context(), vaults[0])
				if p := Explain(err); p == nil || p.Reason != Unreachable || !strings.Contains(p.Message, "did not answer in time") || why != nil {
					t.Errorf("got %v, %+v, want that Azure did not answer", why, p)
				}
				if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
					t.Errorf("it ended after %v, want 2 minutes", took)
				}
			})
		})
	}
}

// sent is what an activation has asked of Azure.
type sent struct {
	path, query string
	Properties  struct {
		PrincipalID                     string
		RoleDefinitionID                string
		RequestType                     string
		LinkedRoleEligibilityScheduleID string
		Justification                   *string
		ScheduleInfo                    struct {
			StartDateTime json.RawMessage
			Expiration    struct{ Type, Duration string }
		}
		TicketInfo any
	}
}

// watch notes what is sent to switch a role on, and lets it through.
func watch(az *fakeazure.Azure) *[]sent {
	var all []sent
	az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut {
			return false
		}
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		one := sent{path: r.URL.Path, query: r.URL.RawQuery}
		_ = json.Unmarshal(raw, &one)
		all = append(all, one)
		return false
	}
	return &all
}

// find returns the role that was found for a place.
func find(t *testing.T, c *Client, v Vault, place Place) Eligible {
	t.Helper()
	found, why, err := c.Eligible(t.Context(), v)
	i := slices.IndexFunc(found, func(r Eligible) bool { return r.Place == place })
	if err != nil || why != nil || i < 0 {
		t.Fatalf("got %q, %v, %v", roles(found), why, err)
	}
	return found[i]
}

// A role is switched on where the user is eligible for it, which is where
// Azure's list has said, in the user's name and for the time they chose.
func TestActivate(t *testing.T) {
	for _, place := range []Place{InVault, InGroup, InSubscription, InManagement} {
		t.Run(string(place), func(t *testing.T) {
			v := refused()
			v.ResourceGroup = "RG (shared) ä.1"
			scope := map[Place]string{InVault: v.ID(), InGroup: inSubscription + "/resourceGroups/" + v.ResourceGroup, InSubscription: inSubscription, InManagement: inManagement}[place]
			e := eligible(fakeazure.SecretsUser, scope)
			e.Group = "bbbbbbbb-0000-0000-0000-000000000002"
			v.Eligible = []*fakeazure.Eligible{e}
			client, az, known := listed(t, v)
			shut := func() bool {
				for _, err := range pages(t.Context(), client, "myvault", Secret) {
					return Explain(err) != nil && Explain(err).Reason == NoRole
				}
				return false
			}
			role := find(t, client, known, place)
			if !shut() {
				t.Fatal("the vault is open")
			}
			asked := watch(az)
			got, err := client.Activate(t.Context(), role, user, 90*time.Minute, "on call, ticket 12")
			if err != nil || got != (Activation{Outcome: Active}) {
				t.Fatalf("got %+v, %v", got, err)
			}
			if len(*asked) != 1 {
				t.Fatalf("sent %+v", *asked)
			}
			one := (*asked)[0]
			at, name, _ := strings.Cut(one.path, "/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/")
			if _, err := uuid.Parse(name); err != nil || len(name) != 36 || at != scope || one.query != "api-version=2020-10-01" {
				t.Errorf("sent to %s?%s", one.path, one.query)
			}
			p := one.Properties
			if p.PrincipalID != fakeazure.ObjectID || p.RequestType != "SelfActivate" || p.LinkedRoleEligibilityScheduleID != e.ID || !strings.HasSuffix(p.RoleDefinitionID, "/providers/Microsoft.Authorization/roleDefinitions/"+fakeazure.SecretsUser) {
				t.Errorf("sent %+v", p)
			}
			if p.Justification == nil || *p.Justification != "on call, ticket 12" || p.TicketInfo != nil {
				t.Errorf("sent %+v", p)
			}
			// No start goes with it, as in Microsoft's example: Azure starts the role
			// when it takes the request, and the clock of this computer has no say.
			if p.ScheduleInfo.Expiration != (struct{ Type, Duration string }{"AfterDuration", "PT1H30M"}) || string(p.ScheduleInfo.StartDateTime) != "null" {
				t.Errorf("sent %+v, which starts at %s", p.ScheduleInfo.Expiration, p.ScheduleInfo.StartDateTime)
			}
			if e.For != 90*time.Minute {
				t.Errorf("it is on for %v", e.For)
			}
			if shut() {
				t.Error("the vault has stayed shut")
			}
			// It is on now, so there is nothing left to switch on.
			if found, why, err := client.Eligible(t.Context(), known); err != nil || why != nil || len(found) != 0 {
				t.Errorf("got %q, %v, %v", roles(found), why, err)
			}
			// No reason is no reason, and not an empty one.
			e.Since = time.Time{}
			if _, err := client.Activate(t.Context(), role, user, time.Hour, ""); err != nil || len(*asked) != 2 || (*asked)[1].Properties.Justification != nil {
				t.Errorf("got %v after sending %+v", err, *asked)
			}
		})
	}
}

// How long a role is on goes to Azure in a form of its own.
func TestPeriod(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Minute: "PT30M", time.Hour: "PT1H", 90 * time.Minute: "PT1H30M", 8 * time.Hour: "PT8H", 61 * time.Minute: "PT1H1M", 0: "PT0M",
	} {
		if got := period(d); got != want {
			t.Errorf("%v: got %s, want %s", d, got, want)
		}
	}
}

// Azure says what has become of a request. Only one answer says that the role
// is on.
func TestActivateSaysWhatBecameOfIt(t *testing.T) {
	for status, want := range map[string]Activation{
		"":                            {Outcome: Active},
		"Provisioned":                 {Outcome: Active},
		"PendingApproval":             {Outcome: Waiting},
		"PendingApprovalProvisioning": {Outcome: Waiting},
		"PendingAdminDecision":        {Outcome: Waiting},
		"Granted":                     {Outcome: Started},
		"Accepted":                    {Outcome: Started},
		"PendingEvaluation":           {Outcome: Started},
		"PendingProvisioning":         {Outcome: Started},
		"PendingScheduleCreation":     {Outcome: Started},
		"ScheduleCreated":             {Outcome: Started},
		"ProvisioningStarted":         {Outcome: Started},
		"AdminApproved":               {Outcome: Started},
		"PendingExternalProvisioning": {Outcome: Started},
		"Something new":               {Outcome: Started},
		"Denied":                      {Outcome: Refused, Refusal: Denied},
		"AdminDenied":                 {Outcome: Refused, Refusal: Denied},
	} {
		e := eligible(fakeazure.SecretsUser, inGroup)
		e.Status = status
		client, az, known := listed(t, refused(e))
		role := find(t, client, known, InGroup)
		got, err := client.Activate(t.Context(), role, user, time.Hour, "")
		if err != nil || got != want {
			t.Errorf("%s: got %+v, %v", status, got, err)
		}
		if sent := changes(az); len(sent) != 1 {
			t.Errorf("%s: sent %v", status, sent)
		}
	}
	for _, status := range []string{"Failed", "FailedAsResourceIsLocked", "Canceled", "Revoked", "PendingRevocation", "TimedOut", "Invalid"} {
		e := eligible(fakeazure.SecretsUser, inGroup)
		e.Status = status
		client, _, known := listed(t, refused(e))
		got, err := client.Activate(t.Context(), find(t, client, known, InGroup), user, time.Hour, "")
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, status) || got != (Activation{}) {
			t.Errorf("%s: got %+v, %+v", status, got, p)
		}
	}
	// A status that is not one of Azure's words is not passed on.
	client, az, known := listed(t, refused(eligible(fakeazure.SecretsUser, inGroup)))
	role := find(t, client, known, InGroup)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut {
			return false
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id":%q,"properties":{"status":"Failed\nhunter2"}}`, r.URL.Path)
		return true
	}
	if got, err := client.Activate(t.Context(), role, user, time.Hour, ""); err != nil || got != (Activation{Outcome: Started}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Azure's yes to an activation names the request that was sent, and says whose
// it is, of which role and where. A yes that names another request, or
// nothing, is not Azure's or not to this request. Whatever it says of the
// role, the role may be on, and nothing is sent again.
func TestActivateNeedsAYesAboutTheRequest(t *testing.T) {
	const other = "the answer was a yes that is not about the request that was sent"
	type yes struct{ id, who, role, scope string }
	for name, tt := range map[string]struct {
		odd  func(*yes)
		says string // nothing if the yes is clear
	}{
		"the request": {func(*yes) {}, ""},
		"the same in other letters": {func(y *yes) {
			*y = yes{strings.ToUpper(y.id), strings.ToUpper(y.who), strings.ToUpper(y.role), strings.ToUpper(y.scope)}
		}, ""},
		"as Microsoft writes it": {func(y *yes) {
			y.id = strings.Replace(y.id, "/roleAssignmentScheduleRequests/", "/RoleAssignmentScheduleRequests/", 1)
		}, ""},
		// Microsoft's own example of this call writes a subscription so, in the ID and in the place.
		"a subscription written the long way": {func(y *yes) {
			if strings.HasPrefix(y.id, "/subscriptions/") {
				y.id, y.scope = "/providers/Microsoft.Subscription"+y.id, "/PROVIDERS/microsoft.subscription"+y.scope
			}
		}, ""},
		"another subscription written the long way": {func(y *yes) {
			y.id = "/providers/Microsoft.Subscription/subscriptions/00000000-0000-0000-0000-00000000000b" + y.id[strings.Index(y.id, "/providers/Microsoft.Authorization/"):]
		}, other},
		"the long way before something else": {func(y *yes) {
			y.id = "/providers/Microsoft.Subscription" + y.id[strings.Index(y.id, "/providers/Microsoft.Authorization/"):]
		}, other},
		"neither whose, nor of which role, nor where": {func(y *yes) { y.who, y.role, y.scope = "", "", "" }, ""},
		"another request":             {func(y *yes) { y.id = y.id[:strings.LastIndex(y.id, "/")+1] + uuid.NewV4().String() }, other},
		"a name that begins the same": {func(y *yes) { y.id += "2" }, other},
		"something of the request":    {func(y *yes) { y.id += "/x" }, other},
		"a request for another place": {func(y *yes) {
			y.id = "/subscriptions/00000000-0000-0000-0000-00000000000b" + y.id[strings.Index(y.id, "/providers/Microsoft.Authorization/"):]
		}, other},
		"the place":     {func(y *yes) { y.id = y.scope }, other},
		"nothing":       {func(y *yes) { y.id = "" }, "the answer was a yes that does not say to what"},
		"somebody else": {func(y *yes) { y.who = "99999999-0000-0000-0000-000000000009" }, other},
		"another role":  {func(y *yes) { y.role = y.role[:strings.LastIndex(y.role, "/")+1] + fakeazure.Administrator }, other},
		"another place": {func(y *yes) { y.scope += "/providers/Microsoft.KeyVault/vaults/other" }, other},
	} {
		for _, place := range []Place{InVault, InGroup, InSubscription, InManagement} {
			v := refused()
			v.ResourceGroup = "RG (shared) ä.1"
			scope := map[Place]string{InVault: v.ID(), InGroup: inSubscription + "/resourceGroups/" + v.ResourceGroup, InSubscription: inSubscription, InManagement: inManagement}[place]
			v.Eligible = []*fakeazure.Eligible{eligible(fakeazure.SecretsUser, scope)}
			client, az, known := listed(t, v)
			role := find(t, client, known, place)
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPut {
					return false
				}
				var body struct {
					Properties struct{ PrincipalID, RoleDefinitionID string }
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				y := yes{r.URL.Path, body.Properties.PrincipalID, body.Properties.RoleDefinitionID, scope}
				tt.odd(&y)
				properties := map[string]string{"status": "Provisioned"}
				for key, value := range map[string]string{"principalId": y.who, "roleDefinitionId": y.role, "scope": y.scope} {
					if value != "" {
						properties[key] = value
					}
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": y.id, "properties": properties})
				return true
			}
			got, err := client.Activate(t.Context(), role, user, time.Hour, "x")
			switch p := Explain(err); {
			case tt.says == "" && (err != nil || got != (Activation{Outcome: Active})):
				t.Errorf("%s, %s: got %+v, %v", name, place, got, err)
			case tt.says != "" && (p == nil || p.Reason != Unsure || p.Intercepted || p.Message != tt.says || got != (Activation{})):
				t.Errorf("%s, %s: got %+v, %+v", name, place, got, p)
			}
			if sent := changes(az); len(sent) != 1 {
				t.Errorf("%s, %s: sent %v", name, place, sent)
			}
		}
	}
}

// Azure's no to an activation is sorted by what the user can do about it. No
// such no leaves anybody wondering whether the role is on.
func TestActivateRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		set  func(*fakeazure.Eligible)
		d    time.Duration
		why  string
		want Refusal
	}{
		"for too long":                     {func(e *fakeazure.Eligible) { e.Longest = time.Hour }, 61 * time.Minute, "x", TooLong},
		"for longer than Azure ever gives": {func(*fakeazure.Eligible) {}, 9 * time.Hour, "x", TooLong},
		"without a reason":                 {func(e *fakeazure.Eligible) { e.Reason = true }, time.Hour, "", NeedsReason},
		"without a ticket":                 {func(e *fakeazure.Eligible) { e.Ticket = true }, time.Hour, "x", NeedsTicket},
		"without a second factor":          {func(e *fakeazure.Eligible) { e.MFA = true }, time.Hour, "x", SecondFactor},
		"without the right sign-in":        {func(e *fakeazure.Eligible) { e.Context = true }, time.Hour, "x", SecondFactor},
		"it is on already":                 {func(e *fakeazure.Eligible) { e.Since, e.For = time.Now(), time.Hour }, time.Hour, "x", AlreadyActive},
		"not eligible any more":            {func(e *fakeazure.Eligible) { e.Until = time.Now() }, time.Hour, "x", NotEligible},
		// What only the portal can do comes first: the rest would not be enough.
		"all at once":         {func(e *fakeazure.Eligible) { e.Reason, e.Ticket, e.MFA, e.Longest = true, true, true, time.Minute }, time.Hour, "", SecondFactor},
		"all but a factor":    {func(e *fakeazure.Eligible) { e.Reason, e.Ticket, e.Longest = true, true, time.Minute }, time.Hour, "", NeedsTicket},
		"too long and no why": {func(e *fakeazure.Eligible) { e.Reason, e.Longest = true, time.Minute }, time.Hour, "", TooLong},
	} {
		t.Run(name, func(t *testing.T) {
			e := eligible(fakeazure.SecretsUser, inGroup)
			client, az, known := listed(t, refused(e))
			role := find(t, client, known, InGroup)
			tt.set(e)
			got, err := client.Activate(t.Context(), role, user, tt.d, tt.why)
			if err != nil || got != (Activation{Outcome: Refused, Refusal: tt.want}) {
				t.Errorf("got %+v, %v", got, err)
			}
			if sent := changes(az); len(sent) != 1 {
				t.Errorf("sent %v", sent)
			}
		})
	}
	// Any other no is told in Azure's words.
	client, az, known := listed(t, refused(eligible(fakeazure.SecretsUser, inGroup)))
	role := find(t, client, known, InGroup)
	for body, want := range map[string]Reason{
		`{"error":{"code":"AuthorizationFailed","message":"not you"}}`:                                                                  NotAllowed,
		`{"error":{"code":"RoleAssignmentRequestPolicyValidationFailed","message":"The following policy rules failed: [\"NewRule\"]"}}`: Other,
		`{"error":{"code":"SomethingElse","message":"The following policy rules failed: [\"MfaRule\"]"}}`:                               Other,
	} {
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(body))
			return true
		}
		got, err := client.Activate(t.Context(), role, user, time.Hour, "x")
		if p := Explain(err); p == nil || p.Reason != want || p.Message == "" || got != (Activation{}) {
			t.Errorf("%s: got %+v, %+v", body, got, p)
		}
	}
	// A fault of Azure's is no such no, whatever it calls itself: the role may
	// be on.
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut {
			return false
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"RoleAssignmentExists","message":"The Role assignment already exists."}}`))
		return true
	}
	got, err := client.Activate(t.Context(), role, user, time.Hour, "x")
	if p := Explain(err); p == nil || p.Reason != Unsure || got != (Activation{}) {
		t.Errorf("got %+v, %+v", got, p)
	}
}

// Azure knows a request by the name that Strongroom makes up for it. Every
// activation has a new one, so none is taken for a request that Azure has had
// before.
func TestEveryActivationHasItsOwnName(t *testing.T) {
	client, az, known := listed(t, refused(eligible(fakeazure.SecretsUser, inGroup), eligible(fakeazure.Administrator, inGroup)))
	found, why, err := client.Eligible(t.Context(), known)
	if err != nil || why != nil || len(found) != 2 {
		t.Fatalf("got %q, %v, %v", roles(found), why, err)
	}
	for _, role := range found {
		if got, err := client.Activate(t.Context(), role, user, time.Hour, "x"); err != nil || got != (Activation{Outcome: Active}) {
			t.Fatalf("got %+v, %v", got, err)
		}
	}
	if sent := changes(az); len(sent) != 2 || sent[0] == sent[1] {
		t.Errorf("sent %q", sent)
	}
}

// Only a role that Eligible has found can be switched on, and only for
// somebody whom Azure knows.
func TestActivateNeedsARoleThatWasFound(t *testing.T) {
	client, az, known := listed(t, refused(eligible(fakeazure.SecretsUser, inGroup)))
	role := find(t, client, known, InGroup)
	_, err1 := client.Activate(t.Context(), Eligible{Role: "Owner", Place: InSubscription, Where: "Production"}, user, time.Hour, "x")
	_, err2 := client.Activate(t.Context(), role, auth.Account{Name: "somebody"}, time.Hour, "x")
	_, err3 := client.Activate(t.Context(), role, user, 0, "x")
	_, err4 := client.Activate(t.Context(), role, user, -time.Hour, "x")
	_, err5 := client.Activate(t.Context(), role, user, 90*time.Second, "x")
	for i, err := range []error{err1, err2, err3, err4, err5} {
		if err == nil {
			t.Errorf("%d: no error", i+1)
		}
	}
	if sent := changes(az); len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

// activate finds the role of these tests and switches it on.
func activate(ctx context.Context, c *Client, v Vault) error {
	found, why, err := c.Eligible(ctx, v)
	if err := cmp.Or(err, why); err != nil {
		return err
	}
	if len(found) != 1 {
		return errors.New("the test has found no role")
	}
	_, err = c.Activate(ctx, found[0], user, time.Hour, "x")
	return err
}

// An activation whose token Azure never got has changed nothing, so whoever has
// to sign in hears that and nothing else.
func TestAnActivationThatWasNotSent(t *testing.T) {
	need := &auth.SignInRequiredError{Err: errors.New("sign in again")}
	e := eligible(fakeazure.SecretsUser, inGroup)
	az := &losing{Azure: fakeazure.New(refused(e)), lost: func(*http.Request) bool { return false }}
	cred := &fakeCredential{short: true}
	client := New(cred, egress.New(az))
	vaults, err := client.Vaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	role := find(t, client, vaults[0], InGroup)
	cred.err = need
	if _, err := client.Activate(t.Context(), role, user, time.Hour, "x"); !errors.Is(err, need) || Explain(err).Reason == Unsure {
		t.Errorf("got %v", err)
	}
	cred.err = nil
	az.kept = true
	if _, err := client.Activate(t.Context(), role, user, time.Hour, "x"); Explain(err) == nil || Explain(err).Reason != Intercepted {
		t.Errorf("got %v", err)
	}
	if len(az.wrote) != 1 || e.For != 0 { // the one that somebody else took
		t.Errorf("sent %v, and the role is on for %v", az.wrote, e.For)
	}
}

// Azure can refuse a request with a 401 that names what its token has to say,
// and the SDK asks the session for such a token then. If the session has one,
// what goes out again is the request that Azure has refused, by the same name,
// so it cannot become a second one. If the session needs the user for it,
// nothing more is sent, and the user hears that Azure wants a new sign-in:
// Azure has refused the request, so the role is not on.
func TestAnActivationThatAzureWantsAnotherTokenFor(t *testing.T) {
	for name, has := range map[string]bool{"which the session has": true, "which needs the user": false} {
		t.Run(name, func(t *testing.T) {
			e := eligible(fakeazure.SecretsUser, inGroup)
			az := fakeazure.New(refused(e))
			client, cred := connect(az)
			vaults, err := client.Vaults(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			role := find(t, client, vaults[0], InGroup)
			need := &auth.SignInRequiredError{Err: errors.New("Azure asks for more proof that it is you")}
			var names []string
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPut {
					return false
				}
				if names = append(names, r.URL.Path); len(names) > 1 {
					return false
				}
				if !has {
					cred.mu.Lock()
					cred.err = need
					cred.mu.Unlock()
				}
				w.Header().Set("WWW-Authenticate", moreProof)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"InvalidAuthenticationToken","message":"The token does not say enough."}}`))
				return true
			}
			got, err := client.Activate(t.Context(), role, user, time.Hour, "x")
			if cred.asked[len(cred.asked)-1].Claims == "" {
				t.Fatal("the session was not asked for another token")
			}
			if has {
				if err != nil || got.Outcome != Active || len(names) != 2 || names[0] != names[1] || e.For != time.Hour {
					t.Errorf("got %+v, %v after sending %v, and the role is on for %v", got, err, names, e.For)
				}
				return
			}
			if !errors.Is(err, need) || Explain(err).Reason == Unsure || got != (Activation{}) || len(names) != 1 || e.For != 0 {
				t.Errorf("got %+v, %v after sending %v, and the role is on for %v", got, err, names, e.For)
			}
		})
	}
}

// An answer to an activation that begins and never ends is given two minutes,
// like the answer to any other change. Nobody knows then whether the role is on,
// and nothing is sent again.
func TestAnActivationWhoseAnswerNeverEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := eligible(fakeazure.SecretsUser, inGroup)
		az := &losing{Azure: fakeazure.New(refused(e)), lost: func(*http.Request) bool { return false }, stalls: true}
		client := New(&fakeCredential{}, egress.New(az))
		vaults, err := client.Vaults(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		role := find(t, client, vaults[0], InGroup)
		start := time.Now()
		_, err = client.Activate(t.Context(), role, user, time.Hour, "hunter2")
		if p := Explain(err); p == nil || p.Reason != Unsure || p.Intercepted || !strings.Contains(p.Message, "in time") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("got %+v, want that nobody knows", p)
		}
		if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
			t.Errorf("it ended after %v, want 2 minutes", took)
		}
		// Azure has switched it on all the same.
		if len(az.wrote) != 1 || e.For != time.Hour {
			t.Errorf("sent %v, and the role is on for %v", az.wrote, e.For)
		}
	})
}

// Whoever gives up while the request is out does not know either.
func TestAnActivationThatSomebodyGivesUp(t *testing.T) {
	e := eligible(fakeazure.SecretsUser, inGroup)
	az := &losing{Azure: fakeazure.New(refused(e)), lost: func(*http.Request) bool { return false }, stalls: true}
	client := New(&fakeCredential{}, egress.New(az))
	vaults, err := client.Vaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	role := find(t, client, vaults[0], InGroup)
	ctx, giveUp := context.WithCancel(t.Context())
	az.Intercept = func(http.ResponseWriter, *http.Request) bool {
		time.AfterFunc(10*time.Millisecond, giveUp) // once Azure has it
		return false
	}
	_, err = client.Activate(ctx, role, user, time.Hour, "x")
	if p := Explain(err); p == nil || p.Reason != Unsure || p.Intercepted {
		t.Errorf("got %+v, want that nobody knows", p)
	}
	if len(az.wrote) != 1 || e.For != time.Hour {
		t.Errorf("sent %v, and the role is on for %v", az.wrote, e.For)
	}
}

func TestReach(t *testing.T) {
	v := Vault{Name: "myvault", Subscription: "Production", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "rg (shared)"}
	type reach struct {
		Place Place
		Name  string
		Path  string
	}
	for scope, want := range map[string]reach{
		"/subscriptions/00000000-0000-0000-0000-00000000000A/resourcegroups/RG (Shared)/providers/microsoft.keyvault/vaults/MyVault":           {InVault, "myvault", "/subscriptions/00000000-0000-0000-0000-00000000000A/resourcegroups/RG%20%28Shared%29/providers/microsoft.keyvault/vaults/MyVault"},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/RG (Shared)":                                                       {InGroup, "RG (Shared)", "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/RG%20%28Shared%29"},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/RG (Shared)/":                                                      {},
		"/subscriptions/00000000-0000-0000-0000-00000000000a":                                                                                  {InSubscription, "Production", "/subscriptions/00000000-0000-0000-0000-00000000000a"},
		"/providers/Microsoft.Management/managementGroups/Contoso_(all).1":                                                                     {InManagement, "Contoso_(all).1", "/providers/Microsoft.Management/managementGroups/Contoso_%28all%29.1"},
		"subscriptions/00000000-0000-0000-0000-00000000000a":                                                                                   {},
		"//subscriptions/00000000-0000-0000-0000-00000000000a":                                                                                 {},
		"/subscriptions/00000000-0000-0000-0000-00000000000b":                                                                                  {},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/other":                                                             {},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/rg (shared)/providers/Microsoft.KeyVault/vaults/other":             {},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/rg (shared)/providers/Microsoft.Storage/vaults/myvault":            {},
		"/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/rg (shared)/providers/Microsoft.KeyVault/vaults/myvault/secrets/a": {},
		"/providers/Microsoft.Management/managementGroups/":                                                                                    {},
		"/providers/Microsoft.Management/managementGroups/.":                                                                                   {},
		"/providers/Microsoft.Management/managementGroups/..":                                                                                  {},
		"/providers/Microsoft.Management/managementGroups/a b":                                                                                 {},
		"/providers/Microsoft.Management/managementGroups/a%2Fb":                                                                               {},
		"/providers/Microsoft.Management/managementGroups/" + strings.Repeat("a", 91):                                                          {},
		"/providers/Microsoft.Management/managementGroups/a/b":                                                                                 {},
		"/providers/Microsoft.Other/managementGroups/a":                                                                                        {},
		"https://evil.example/subscriptions/00000000-0000-0000-0000-00000000000a":                                                              {},
		"/": {},
		"":  {},
	} {
		place, name, path, ok := v.reach(scope)
		if got := (reach{place, name, path}); got != want || ok != (want != reach{}) {
			t.Errorf("%s: got %+v, %v", scope, got, ok)
		}
	}
	// A vault whose subscription has no name that can be shown is called by its ID.
	v.Subscription = "Production\nand nothing else"
	if _, name, _, _ := v.reach("/subscriptions/" + v.SubscriptionID); name != v.SubscriptionID {
		t.Errorf("got %q", name)
	}
}
