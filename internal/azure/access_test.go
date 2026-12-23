package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

var user = auth.Account{Name: fakeazure.User, ObjectID: fakeazure.ObjectID}

// listed connects to an Azure with this one vault and returns what the list of
// vaults says about it.
func listed(t *testing.T, v *fakeazure.Vault) (*Client, *fakeazure.Azure, Vault) {
	t.Helper()
	az := fakeazure.New(v)
	client, _ := connect(az)
	vaults, err := client.Vaults(t.Context())
	if err != nil || len(vaults) != 1 {
		t.Fatalf("got %v, %v", vaults, err)
	}
	return client, az, vaults[0]
}

func TestGrantReading(t *testing.T) {
	for name, has := range map[string][]string{
		"neither role":  nil,
		"one of them":   {fakeazure.Reader},
		"the other one": {fakeazure.SecretsUser},
		"both of them":  {fakeazure.Reader, fakeazure.SecretsUser},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.RBAC, v.Refuse, v.Roles = new(true), fakeazure.NoRole, has
			v.ResourceGroup = "RG (shared) ä.1"
			v.Secrets = []*fakeazure.Object{secret("a")}
			client, az, known := listed(t, v)
			if err := client.GrantReading(t.Context(), known, user); err != nil {
				t.Fatal(err)
			}
			if got := all(t, client, "myvault", Secret); len(got) != 1 {
				t.Errorf("got %v", got)
			}
			// Reading is all that Strongroom ever gives.
			if slices.Sort(v.Roles); !slices.Equal(v.Roles, []string{"21090545-7ca7-4776-b22c-e363652d74d2", "4633458b-17de-408a-b874-0445c86b69e6"}) {
				t.Errorf("the user has the roles %v", v.Roles)
			}
			names := map[string]bool{}
			for _, r := range changes(az) {
				id := r[strings.LastIndex(r, "/")+1:]
				if _, err := uuid.Parse(id); err != nil || !strings.HasPrefix(r, "PUT management "+v.ID()[:len("/subscriptions/")]) {
					t.Errorf("sent %s", r)
				}
				names[id] = true
			}
			if len(names) != 2 {
				t.Errorf("sent %v", changes(az))
			}
		})
	}
}

// noToken is a credential that has no token for one of the changes that ask
// it for one: the nth of them gets what none returns.
type noToken struct {
	*fakeCredential
	nth  int
	none func(context.Context) error
}

func (c *noToken) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if ctx.Value(leftKey{}) != nil {
		if c.nth--; c.nth == 0 {
			return azcore.AccessToken{}, c.none(ctx)
		}
	}
	return c.fakeCredential.GetToken(ctx, o)
}

// waits is for a token that does not come: whoever asks for it waits until
// they give up.
func waits(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// The two roles go to Azure one after the other. Azure can let people give
// away some roles and not others, it can be busy when the second one comes,
// and the session can be without a token for it. However the second role
// ends, the first one is there, and that is said: whoever hears only what
// went wrong would take it that nothing has changed.
func TestGrantReadingInPart(t *testing.T) {
	const inPart = "You have the role Key Vault Secrets User now, but not Key Vault Reader: "
	for name, tt := range map[string]struct {
		status int // what Azure answers to the second role, if it gets there
		code   string
		none   func(context.Context) error // or what the session has in place of a token for it
		says   string
		as     Reason
	}{
		"Azure does not allow it": {http.StatusForbidden, "AuthorizationFailed", nil, inPart + "not that one", Unsure},
		"Azure is busy":           {http.StatusTooManyRequests, "TooManyRequests", nil, inPart + "not that one", Unsure},
		"Azure does not take it":  {http.StatusBadRequest, "BadRequest", nil, inPart + "not that one", Unsure},
		"its token does not come": {0, "", waits, inPart + "Azure did not answer in time, so the change was not sent", Unsure},
		"the session wants the user": {0, "", func(context.Context) error {
			return &auth.SignInRequiredError{Request: policy.TokenRequestOptions{Claims: "more proof"}, Err: errors.New("Azure wants to check that it is still you")}
		}, inPart + "Azure wants to check that it is still you", SignIn},
		// The window offers to go on with the other account, or to sign in with
		// the browser, and it only does so if it hears which of the two it is.
		"the Azure CLI has another user": {0, "", func(context.Context) error {
			return &auth.OtherUserError{Name: "bob@contoso.com"}
		}, inPart + "the Azure CLI is now signed in as bob@contoso.com", OtherUser},
		"the Azure CLI is gone": {0, "", func(context.Context) error { return auth.ErrNoCLI }, inPart + "the Azure CLI is not installed", NoCLI},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.RBAC = new(true)
				az := fakeazure.New(v)
				var cred azcore.TokenCredential = &fakeCredential{}
				if tt.none != nil {
					cred = &noToken{&fakeCredential{short: true}, 2, tt.none} // every request asks for a token
				}
				client := New(cred, egress.New(az))
				client.Tenant = fakeazure.Tenant
				vaults, err := client.Vaults(t.Context())
				if err != nil || len(vaults) != 1 {
					t.Fatalf("got %v, %v", vaults, err)
				}
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if tt.status == 0 || r.Method != http.MethodPut || len(v.Roles) == 0 {
						return false
					}
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(`{"error":{"code":"` + tt.code + `","message":"not that one"}}`))
					return true
				}
				err = client.GrantReading(t.Context(), vaults[0], user)
				if !slices.Equal(v.Roles, []string{fakeazure.SecretsUser}) {
					t.Fatalf("the user has the roles %v", v.Roles)
				}
				// The window can only help somebody to sign in if it hears what for,
				// so that stays what it is, with the same words.
				if need := (*auth.SignInRequiredError)(nil); errors.As(err, &need) {
					if name != "the session wants the user" || need.Request.Claims != "more proof" || need.Err.Error() != tt.says {
						t.Errorf("got %+v", need)
					}
					return
				}
				if p := Explain(err); p == nil || p.Reason != tt.as || p.Intercepted || p.Message != tt.says || name == "the session wants the user" {
					t.Errorf("got %+v", p)
				}
			})
		})
	}
}

// trying is an Azure where the tries of the roles end one after the other as
// these words say. After "lost" Azure has made the role, and its answer does
// not come. A number is what Azure answers in place of making it, with that
// status. After "bare" and a number Azure has made the role, and something on
// the way answers in its place with that status, and not in the form of
// Azure's errors. A "yes", and what is tried after the last word, is as Azure
// answers.
type trying struct {
	*fakeazure.Azure
	ends []string
}

func (a *trying) RoundTrip(r *http.Request) (*http.Response, error) {
	if !writes(r) || len(a.ends) == 0 {
		return a.Azure.RoundTrip(r)
	}
	end := a.ends[0]
	a.ends = a.ends[1:]
	switch end {
	case "yes":
		return a.Azure.RoundTrip(r)
	case "lost":
		if _, err := a.Azure.RoundTrip(r); err != nil {
			return nil, err
		}
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	}
	if bare, ok := strings.CutPrefix(end, "bare "); ok {
		if _, err := a.Azure.RoundTrip(r); err != nil {
			return nil, err
		}
		status, _ := strconv.Atoi(bare)
		return answer(status, "application/json", `{"message":"not now"}`)(), nil
	}
	status, _ := strconv.Atoi(end)
	return answer(status, "application/json", `{"error":{"code":"NotNow","message":"not this time"}}`)(), nil
}

// The SDK sends a role again after a try that got no answer, and after one
// that Azure was too busy for. Azure's no is about the try that it answers. If
// a try before it has left and got no such no, that one may have made the
// role, so nobody knows then. Only if Azure says that the role is there, it is.
// A no that is not in the form of Azure's errors is not Azure's, whatever its
// status: something on the way can have answered after Azure has made the
// role, and the SDK tries again after a 408 and a 429 from anybody.
func TestAzuresNoToALaterTryOfARole(t *testing.T) {
	const again = "the change was sent more than once, and Azure's no is only about the last time: not this time"
	for name, tt := range map[string]struct {
		ends   []string
		made   bool   // whether Azure has made the role
		reason Reason // or none, if the role is given
		says   string
	}{
		"lost, then Azure is busy":                                {[]string{"lost", "429", "429"}, true, Unsure, again},
		"lost, then Azure refuses the token":                      {[]string{"lost", "401"}, true, Unsure, again},
		"lost, then Azure does not allow it":                      {[]string{"lost", "403"}, true, Unsure, again},
		"a fault, then Azure is busy":                             {[]string{"503", "429", "429"}, false, Unsure, again},
		"busy, lost, then busy":                                   {[]string{"429", "lost", "429"}, true, Unsure, again},
		"a 408 that is not Azure's, then Azure does not allow it": {[]string{"bare 408", "403"}, true, Unsure, again},
		"a 429 that is not Azure's, then Azure does not allow it": {[]string{"bare 429", "403"}, true, Unsure, again},
		"a 408 that is not Azure's, then Azure is busy":           {[]string{"bare 408", "429", "429"}, true, Unsure, again},
		"busy, then a 429 that is not Azure's, then busy":         {[]string{"429", "bare 429", "429"}, true, Unsure, again},
		"Azure is busy each time":                                 {[]string{"429", "429", "429"}, false, Throttled, "not this time"},
		"Azure does not allow it":                                 {[]string{"403"}, false, Other, "not this time"},
		"lost, then Azure says that it is so":                     {[]string{"lost"}, true, "", ""},
	} {
		for n, role := range []string{"Key Vault Secrets User", "Key Vault Reader"} {
			t.Run(name+", to "+role, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					v := vault("myvault")
					v.RBAC = new(true)
					az := &trying{Azure: fakeazure.New(v)}
					client := New(&fakeCredential{}, egress.New(az))
					client.Tenant = fakeazure.Tenant
					vaults, err := client.Vaults(t.Context())
					if err != nil || len(vaults) != 1 {
						t.Fatalf("got %v, %v", vaults, err)
					}
					az.ends = append(slices.Repeat([]string{"yes"}, n), tt.ends...)
					p := Explain(client.GrantReading(t.Context(), vaults[0], user))
					if len(az.ends) != 0 {
						t.Fatalf("%v was not tried", az.ends)
					}
					if tt.reason == "" {
						if p != nil || len(v.Roles) != 2 {
							t.Errorf("got %+v, and the user has the roles %v", p, v.Roles)
						}
						return
					}
					want := Problem{Reason: tt.reason, Message: tt.says}
					if n > 0 && tt.reason == Unsure {
						want.Message = "You have the role Key Vault Secrets User now. Whether you have Key Vault Reader as well is not clear: " + tt.says
					} else if n > 0 {
						want = Problem{Reason: Unsure, Message: "You have the role Key Vault Secrets User now, but not Key Vault Reader: " + tt.says}
					}
					if p == nil || *p != want {
						t.Errorf("got %+v", p)
					}
					has := n
					if tt.made {
						has++
					}
					if len(v.Roles) != has {
						t.Errorf("the user has the roles %v", v.Roles)
					}
				})
			})
		}
	}
}

// If a try of a role has left without Azure's no, nobody knows whether the
// role is there, whatever the session says when the SDK asks it for the token
// of the next try. So that is what is told, and not what the session wants.
// After Azure's own no to the try before, the role is not there. That is told
// the same way all the same, which is never wrong: the session is not over,
// so nothing says that the user has left it.
func TestATokenThatDoesNotComeForALaterTryOfARole(t *testing.T) {
	const unread = "the change was sent, but no answer to it could be read"
	for name, none := range map[string]func(context.Context) error{
		"the session wants the user": func(context.Context) error {
			return &auth.SignInRequiredError{Err: errors.New("Azure wants to check that it is still you")}
		},
		"the Azure CLI has another user": func(context.Context) error { return &auth.OtherUserError{Name: "bob@contoso.com"} },
		"the Azure CLI is gone":          func(context.Context) error { return auth.ErrNoCLI },
	} {
		for first, made := range map[string]int{"lost": 1, "429": 0} {
			for n, says := range []string{unread, "You have the role Key Vault Secrets User now. Whether you have Key Vault Reader as well is not clear: " + unread} {
				synctest.Test(t, func(t *testing.T) {
					v := vault("myvault")
					v.RBAC = new(true)
					az := &trying{Azure: fakeazure.New(v)}
					client := New(&noToken{&fakeCredential{short: true}, n + 2, none}, egress.New(az)) // every request asks for a token
					client.Tenant = fakeazure.Tenant
					vaults, err := client.Vaults(t.Context())
					if err != nil || len(vaults) != 1 {
						t.Fatalf("got %v, %v", vaults, err)
					}
					az.ends = append(slices.Repeat([]string{"yes"}, n), first)
					err = client.GrantReading(t.Context(), vaults[0], user)
					if p := Explain(err); p == nil || p.Reason != Unsure || p.Message != says || errors.As(err, new(*auth.SignInRequiredError)) {
						t.Errorf("%s, role %d after %s: got %+v", name, n+1, first, p)
					}
					if len(az.ends) != 0 || len(v.Roles) != n+made {
						t.Errorf("%s, role %d after %s: %v was not tried, and the user has the roles %v", name, n+1, first, az.ends, v.Roles)
					}
				})
			}
		}
	}
}

// Azure's yes to a role names the assignment that was sent, and says whose it
// is and of which role. A yes that names another one, or nothing, is not
// Azure's or not to this change. The role may be there then, and no other role
// is sent after it. If it is the second role that got no clear answer, the
// first one is there, and that is said.
func TestGrantReadingNeedsAYesAboutTheRole(t *testing.T) {
	const owner = "8e3af657-a8ff-443c-a75c-2fe8c4bcb635"
	const inPart = "You have the role Key Vault Secrets User now. Whether you have Key Vault Reader as well is not clear: "
	type yes struct{ id, who, role string }
	// answer has Azure say something else than it would, from the n-th time on
	// that a role is sent.
	answer := func(az *fakeazure.Azure, n int, say func(http.ResponseWriter, yes)) {
		puts := 0
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut {
				return false
			}
			if puts++; puts < n {
				return false
			}
			var body struct {
				Properties struct{ PrincipalID, RoleDefinitionID string }
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			say(w, yes{r.URL.Path, body.Properties.PrincipalID, body.Properties.RoleDefinitionID})
			return true
		}
	}
	for name, tt := range map[string]struct {
		odd   func(*yes)
		clear bool
	}{
		"the assignment": {func(*yes) {}, true},
		"the same in other letters": {func(y *yes) {
			*y = yes{strings.ToUpper(y.id), strings.ToUpper(y.who), strings.ToUpper(y.role)}
		}, true},
		"the role as every subscription has it": {func(y *yes) { y.role = y.role[strings.Index(y.role, "/providers/"):] }, true},
		"neither whose nor of which role":       {func(y *yes) { y.who, y.role = "", "" }, true},
		"another assignment":                    {func(y *yes) { y.id = y.id[:strings.LastIndex(y.id, "/")+1] + uuid.NewV4().String() }, false},
		"a name that begins the same":           {func(y *yes) { y.id += "2" }, false},
		"something of the assignment":           {func(y *yes) { y.id += "/x" }, false},
		"an assignment on another vault": {func(y *yes) {
			y.id = strings.Replace(y.id, "/vaults/myvault/", "/vaults/other/", 1)
		}, false},
		"an assignment on the resource group": {func(y *yes) {
			y.id = strings.Replace(y.id, "/providers/Microsoft.KeyVault/vaults/myvault", "", 1)
		}, false},
		"the vault":     {func(y *yes) { y.id, _, _ = strings.Cut(y.id, "/providers/Microsoft.Authorization/") }, false},
		"nothing":       {func(y *yes) { y.id = "" }, false},
		"somebody else": {func(y *yes) { y.who = "99999999-0000-0000-0000-000000000009" }, false},
		"another role":  {func(y *yes) { y.role = y.role[:strings.LastIndex(y.role, "/")+1] + owner }, false},
	} {
		for n, role := range []string{"Key Vault Secrets User", "Key Vault Reader"} {
			v := vault("myvault")
			v.RBAC = new(true)
			v.ResourceGroup = "RG (shared) ä.1"
			client, az, known := listed(t, v)
			answer(az, n+1, func(w http.ResponseWriter, y yes) {
				tt.odd(&y)
				properties := map[string]string{"principalType": "User"}
				if y.who != "" {
					properties["principalId"] = y.who
				}
				if y.role != "" {
					properties["roleDefinitionId"] = y.role
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": y.id, "properties": properties})
			})
			err := client.GrantReading(t.Context(), known, user)
			if tt.clear {
				if err != nil || len(changes(az)) != 2 {
					t.Errorf("%s, to %s: got %v after %v", name, role, err, changes(az))
				}
				continue
			}
			says := "the answer was a yes that is not about " + role + " on myvault"
			if name == "nothing" {
				says = "the answer was a yes that does not say to what"
			}
			if n > 0 {
				says = inPart + says
			}
			if p := Explain(err); p == nil || p.Reason != Unsure || p.Intercepted || p.Message != says {
				t.Errorf("%s, to %s: got %+v", name, role, p)
			}
			// The role that got no clear answer is the last one that was sent.
			if c := changes(az); len(c) != n+1 || len(v.Roles) != n {
				t.Errorf("%s, to %s: sent %v, and the user has the roles %v", name, role, c, v.Roles)
			}
		}
	}
	// So it is with every answer to the second role that is not clear, also if
	// it was not Azure that gave it.
	for name, tt := range map[string]struct {
		status  int
		kind    string
		network bool
	}{
		"a fault":              {http.StatusBadGateway, "application/json", false},
		"a no in plain text":   {http.StatusForbidden, "text/plain", true},
		"a web page for a yes": {http.StatusOK, "text/html", true},
	} {
		v := vault("myvault")
		v.RBAC = new(true)
		client, az, known := listed(t, v)
		client.options.Retry.RetryDelay = time.Millisecond
		answer(az, 2, func(w http.ResponseWriter, _ yes) {
			w.Header().Set("Content-Type", tt.kind)
			w.WriteHeader(tt.status)
			_, _ = w.Write([]byte("<html>hunter2 is not allowed</html>"))
		})
		err := client.GrantReading(t.Context(), known, user)
		if p := Explain(err); p == nil || p.Reason != Unsure || p.Intercepted != tt.network || !strings.HasPrefix(p.Message, inPart) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %+v", name, p)
		}
		if !slices.Equal(v.Roles, []string{fakeazure.SecretsUser}) {
			t.Errorf("%s: the user has the roles %v", name, v.Roles)
		}
	}
}

func TestGrantReadingToAnApp(t *testing.T) {
	v := vault("myvault")
	v.RBAC = new(true)
	client, az, known := listed(t, v)
	types := map[string]int{}
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut {
			return false
		}
		var body struct {
			Properties struct{ PrincipalID, PrincipalType string }
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		types[body.Properties.PrincipalType+" "+body.Properties.PrincipalID]++
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id":%q}`, r.URL.Path)
		return true
	}
	if err := client.GrantReading(t.Context(), known, auth.Account{ObjectID: "app", IsApp: true}); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"ServicePrincipal app": 2}; !reflect.DeepEqual(types, want) {
		t.Errorf("got %v", types)
	}
}

// Roles mean nothing to a vault with access policies, so giving one would leave
// the user with a useless role and no access. The list of vaults may be old, so
// only Azure can tell.
func TestGrantReadingNeedsRoles(t *testing.T) {
	v := vault("myvault")
	client, az, known := listed(t, v)
	for _, rbac := range []*bool{nil, new(false)} { // nil is what old vaults say
		v.RBAC = rbac
		if p := Explain(client.GrantReading(t.Context(), known, user)); p == nil || p.Reason != NoPolicy {
			t.Errorf("got %+v", p)
		}
	}
	v.RBAC = new(true)
	if err := client.GrantReading(t.Context(), known, auth.Account{Name: "nobody"}); err == nil {
		t.Error("gave a role to nobody")
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	if err := client.GrantReading(t.Context(), known, user); err != nil || len(v.Roles) != 2 {
		t.Errorf("got %v, now %v", err, v.Roles)
	}
}

func network(rules ...any) map[string]any {
	return map[string]any{
		"bypass": "AzureServices", "defaultAction": "Deny", "ipRules": rules,
		"virtualNetworkRules": []any{map[string]any{"id": "/subscriptions/x/subnets/y", "ignoreMissingVnetServiceEndpoint": true}},
		"somethingNew":        map[string]any{"that": "Strongroom does not know", "number": 12345678901234567},
	}
}

func rule(value string) map[string]any { return map[string]any{"value": value} }

// Azure replaces the firewall as a whole, so a rule that is missing from the
// request would be gone, and with it the people who need it.
func TestAllowAddressKeepsWhatIsThere(t *testing.T) {
	noRules := network()
	delete(noRules, "ipRules")
	nullRules := network()
	nullRules["ipRules"] = nil
	extra := map[string]any{"value": "198.51.100.0/24", "comment": "the office"}
	for name, tt := range map[string]struct {
		before map[string]any
		after  []any
	}{
		"rules":         {network(extra, rule("192.0.2.1/32")), []any{extra, rule("192.0.2.1/32"), rule("203.0.113.7/32")}},
		"an empty list": {network(), []any{rule("203.0.113.7/32")}},
		"no list":       {noRules, []any{rule("203.0.113.7/32")}},
		"null":          {nullRules, []any{rule("203.0.113.7/32")}},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.Refuse, v.Network = fakeazure.Firewall, tt.before
			v.Secrets = []*fakeazure.Object{secret("a")}
			client, az, known := listed(t, v)
			if err := client.AllowAddress(t.Context(), known, fakeazure.Address); err != nil {
				t.Fatal(err)
			}
			want := network(tt.after...)
			if a, b := must(json.Marshal(v.Network)), must(json.Marshal(want)); !bytes.Equal(a, b) {
				t.Errorf("the firewall is now\n%s, want\n%s", a, b)
			}
			if c := changes(az); len(c) != 1 {
				t.Errorf("sent %v", c)
			}
			if got := all(t, client, "myvault", Secret); len(got) != 1 {
				t.Errorf("got %v", got)
			}
		})
	}
}

// Azure's yes to a new firewall is the vault as it is now. A yes that names
// something else, or nothing, is not Azure's or not to this change. Nor is one
// whose firewall lacks the new rule or one that was there before: the firewall
// goes as a whole, so that rule may be gone, and with it the people who need
// it. Nobody knows then what the firewall has, so nothing is sent again, and
// the error says where to look at it.
func TestAllowAddressNeedsAYesAboutTheFirewall(t *testing.T) {
	const own = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/RG-Shared/providers/Microsoft.KeyVault/vaults/myvault"
	const look = ". Look at the firewall of myvault in the Azure portal"
	const other = "the answer was a yes about something else than myvault" + look
	const lacks = "Azure said yes, but the firewall that came back with it lacks a rule that was sent" + look
	office := map[string]any{"value": "198.51.100.0/24", "comment": "the office"}
	sent := []any{office, rule("192.0.2.1/32"), rule("203.0.113.7/32")}
	without := func(key string) map[string]any {
		n := network(sent...)
		delete(n, key)
		return n
	}
	subnets := func(ids ...string) map[string]any {
		n := network(sent...)
		rules := []any{}
		for _, id := range ids {
			rules = append(rules, map[string]any{"id": id})
		}
		n["virtualNetworkRules"] = rules
		return n
	}
	for name, tt := range map[string]struct {
		id       string
		firewall map[string]any
		says     string // nothing if the yes is clear
	}{
		"the vault and its firewall":            {own, network(sent...), ""},
		"the same in other letters":             {strings.ToUpper(own), subnets("/SUBSCRIPTIONS/X/SUBNETS/Y"), ""},
		"addresses without their length":        {own, network(office, rule("192.0.2.1"), rule("203.0.113.7")), ""},
		"more rules than were sent":             {own, network(append(sent, rule("192.0.2.2/32"))...), ""},
		"the vault without its firewall":        {own, nil, ""},
		"another vault":                         {strings.Replace(own, "myvault", "other", 1), network(sent...), other},
		"a vault whose name begins the same":    {own + "2", network(sent...), other},
		"a vault of that name elsewhere":        {strings.Replace(own, "RG-Shared", "rg-other", 1), network(sent...), other},
		"something of the vault":                {own + "/accessPolicies/", network(sent...), other},
		"nothing":                               {"", network(sent...), "the answer was a yes that does not say to what" + look},
		"a firewall without the new rule":       {own, network(sent[:2]...), lacks},
		"a firewall with a wider rule for it":   {own, network(office, rule("192.0.2.1/32"), rule("203.0.113.0/24")), lacks},
		"a firewall without an old rule":        {own, network(office, rule("203.0.113.7/32")), lacks},
		"a firewall without the first old rule": {own, network(sent[1:]...), lacks},
		"a firewall with no rules":              {own, network(), lacks},
		"a firewall without a list of rules":    {own, without("ipRules"), lacks},
		"a firewall without its subnet":         {own, subnets(), lacks},
		"a firewall with another subnet":        {own, subnets("/subscriptions/x/subnets/z"), lacks},
		"a firewall without a list of subnets":  {own, without("virtualNetworkRules"), lacks},
		"a firewall with nothing in it":         {own, map[string]any{}, lacks},
	} {
		v := vault("myvault")
		v.Network = network(office, rule("192.0.2.1/32"))
		client, az, known := listed(t, v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPatch {
				return false
			}
			properties := map[string]any{}
			if tt.firewall != nil {
				properties["networkAcls"] = tt.firewall
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": tt.id, "name": "myvault", "properties": properties})
			return true
		}
		err := client.AllowAddress(t.Context(), known, fakeazure.Address)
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
	// A firewall whose subnets nobody can read stays as it is: there would be
	// nothing to hold Azure's yes against.
	v := vault("myvault")
	v.Network = network()
	v.Network["virtualNetworkRules"] = "all of them"
	client, az, known := listed(t, v)
	if err := client.AllowAddress(t.Context(), known, fakeazure.Address); err == nil || !strings.Contains(err.Error(), "could not read the firewall of myvault") || len(changes(az)) != 0 {
		t.Errorf("got %v, and sent %v", err, changes(az))
	}
}

// A role and a rule of the firewall go by what Azure says of the vault first:
// whether it uses roles, and which rules its firewall has, all of which go
// back with the new one. That answer names the vault, as Azure's yes to the
// change does. One that names another vault, or none, is not Azure's or not
// about this vault, and its firewall can be another vault's. Nothing is sent
// after it.
func TestChangesOfAccessNeedTheSettingsOfTheirVault(t *testing.T) {
	const own = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/RG-Shared/providers/Microsoft.KeyVault/vaults/myvault"
	const says = "what came back for the settings of myvault is not about that vault, so nothing was changed"
	theirs := network(rule("198.51.100.0/24"))
	for name, tt := range map[string]struct {
		id    string
		clear bool
	}{
		"the vault":                          {own, true},
		"the same in other letters":          {strings.ToUpper(own), true},
		"another vault":                      {strings.Replace(own, "myvault", "other", 1), false},
		"a vault whose name begins the same": {own + "2", false},
		"a vault of that name elsewhere":     {strings.Replace(own, "RG-Shared", "rg-other", 1), false},
		"something of the vault":             {own + "/accessPolicies/", false},
		"nothing":                            {"", false},
	} {
		for what, change := range map[string]struct {
			send func(*Client, Vault) error
			sent int // requests that change something, after a clear answer
		}{
			"a role":     {func(c *Client, v Vault) error { return c.GrantReading(t.Context(), v, user) }, 2},
			"an address": {func(c *Client, v Vault) error { return c.AllowAddress(t.Context(), v, fakeazure.Address) }, 1},
		} {
			v := vault("myvault")
			v.RBAC, v.Network = new(true), network(rule("192.0.2.1/32"))
			client, az, known := listed(t, v)
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/vaults/myvault") {
					return false
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": tt.id, "name": "myvault", "properties": map[string]any{"enableRbacAuthorization": true, "networkAcls": theirs}})
				return true
			}
			err := change.send(client, known)
			if tt.clear {
				if c := changes(az); err != nil || len(c) != change.sent {
					t.Errorf("%s, %s: got %v after %v", name, what, err, c)
				}
				continue
			}
			if p := Explain(err); p == nil || p.Reason != Other || p.Message != says {
				t.Errorf("%s, %s: got %+v", name, what, p)
			}
			if c := changes(az); len(c) != 0 || len(v.Roles) != 0 || !reflect.DeepEqual(v.Network, network(rule("192.0.2.1/32"))) {
				t.Errorf("%s, %s: sent %v, and the vault has the roles %v and the firewall %v", name, what, c, v.Roles, v.Network)
			}
		}
	}
}

// Azure takes a few minutes, and an impatient user should not fill the list.
func TestAllowAddressOnlyOnce(t *testing.T) {
	for _, existing := range []string{"203.0.113.7/32", "203.0.113.7", "203.0.113.0/24"} {
		v := vault("myvault")
		v.PublicAccess = "Enabled"
		v.Network = network(rule("192.0.2.1"), rule(existing))
		client, az, known := listed(t, v)
		if err := client.AllowAddress(t.Context(), known, fakeazure.Address); err != nil {
			t.Errorf("%s: %v", existing, err)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", existing, c)
		}
	}
}

// In these cases a rule would change nothing, or not what the user thinks.
func TestAllowAddressThatWouldNotHelp(t *testing.T) {
	open, off := network(), vault("myvault")
	open["defaultAction"] = "Allow"
	closed, perimeter, allowed := vault("myvault"), vault("myvault"), vault("myvault")
	closed.PublicAccess, closed.Network = "Disabled", network()
	perimeter.PublicAccess, perimeter.Network = "SecuredByPerimeter", network()
	allowed.Network = open
	for name, v := range map[string]*fakeazure.Vault{"no firewall": off, "lets everyone in": allowed, "private": closed, "in a perimeter": perimeter} {
		client, az, known := listed(t, v)
		if err := client.AllowAddress(t.Context(), known, fakeazure.Address); err == nil {
			t.Errorf("%s: no error", name)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", name, c)
		}
	}
	v := vault("myvault")
	v.Network = network()
	client, az, known := listed(t, v)
	before := len(az.Requests())
	for _, address := range []string{"", "x", "203.0.113.7/32", "203.0.113.0/8", "2001:db8::1", "::ffff:203.0.113.7", "fde4:8dba::1", "10.0.0.4", "192.168.1.5", "172.16.0.1", "127.0.0.1", "169.254.1.1", "0.0.0.0", "224.0.0.1", "255.255.255.255"} {
		if err := client.AllowAddress(t.Context(), known, address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	if got := az.Requests()[before:]; len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

func TestChangesOfAccessAreRefused(t *testing.T) {
	v := vault("myvault")
	v.RBAC, v.Network, v.Fixed = new(true), network(), true
	client, _, known := listed(t, v)
	for name, err := range map[string]error{
		"role": client.GrantReading(t.Context(), known, user), "firewall": client.AllowAddress(t.Context(), known, fakeazure.Address),
	} {
		if p := Explain(err); p == nil || p.Reason != NotAllowed || !strings.Contains(p.Message, "does not have authorization") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(v.Roles) != 0 || !reflect.DeepEqual(v.Network, network()) {
		t.Errorf("now %v, %v", v.Roles, v.Network)
	}
}

// Left alone, the SDK reacts to some refusals by switching a service on in the
// user's subscription.
func TestNothingIsSwitchedOnInTheSubscription(t *testing.T) {
	v := vault("myvault")
	v.RBAC, v.Network = new(true), network()
	client, az, known := listed(t, v)
	before := len(az.Requests())
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/vaults/myvault") {
			return false
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = fmt.Fprint(w, `{"error":{"code":"MissingSubscriptionRegistration","message":"The subscription is not registered to use namespace 'Microsoft.KeyVault'."}}`)
		return true
	}
	if err := client.GrantReading(t.Context(), known, user); err == nil {
		t.Error("no error")
	}
	if err := client.AllowAddress(t.Context(), known, fakeazure.Address); err == nil {
		t.Error("no error")
	}
	_, _ = client.Vaults(t.Context())
	_, _ = client.Tenants(t.Context())
	for _, r := range az.Requests()[before:] {
		if strings.Contains(r, "/register") || strings.HasSuffix(r, "/providers/Microsoft.KeyVault") {
			t.Errorf("sent %s", r)
		}
	}
	if got := az.Requests()[before:]; len(got) != 6 {
		t.Errorf("sent %v", got)
	}
}
