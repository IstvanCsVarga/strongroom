package azure

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"uuid"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
)

// Azure's built-in roles that let somebody read a vault, and nothing more.
var readRoles = []struct{ name, id string }{
	{"Key Vault Secrets User", "4633458b-17de-408a-b874-0445c86b69e6"},
	{"Key Vault Reader", "21090545-7ca7-4776-b22c-e363652d74d2"},
}

// Path is where Azure's management API and its portal have the vault.
func (v Vault) Path() string {
	return "/subscriptions/" + url.PathEscape(v.SubscriptionID) + "/resourceGroups/" + url.PathEscape(v.ResourceGroup) + "/providers/Microsoft.KeyVault/vaults/" + url.PathEscape(v.Name)
}

// settings are what Azure says about a vault itself.
type settings struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Properties struct {
		RBAC       bool                       `json:"enableRbacAuthorization"` // old vaults leave it out, and use access policies
		Tenant     string                     `json:"tenantId"`
		Policies   json.RawMessage            `json:"accessPolicies"` // as they come: only OwnPolicy reads them
		Access     string                     `json:"publicNetworkAccess"`
		Network    map[string]json.RawMessage `json:"networkAcls"`
		SoftDelete *bool                      `json:"enableSoftDelete"` // very old vaults leave it out
		Days       int                        `json:"softDeleteRetentionInDays"`
		NoPurge    bool                       `json:"enablePurgeProtection"` // left out unless it is on
	} `json:"properties"`
}

// Microsoft retires older versions in February 2027.
const settingsVersion = "2026-02-01"

func (c *Client) settings(ctx context.Context, v Vault) (is settings, err error) {
	return is, c.manage(ctx, http.MethodGet, v.Path(), settingsVersion, nil, &is)
}

// settingsFor is settings for a change of who can use the vault, which goes
// by them: a role is only given where roles count, and a firewall goes back as
// a whole with the rules that it had. Azure's answer names the vault, as its
// yes to the change does. One that names another vault, or none, is not
// Azure's or not about this vault, and nothing is sent after it. The window
// does not give up on these changes, so the look has two minutes, as the one
// before an access policy has: after them nothing is sent either.
func (c *Client) settingsFor(ctx context.Context, v Vault) (settings, error) {
	looking, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	is, err := c.settings(looking, v)
	if err != nil {
		return is, late(looking, err)
	}
	if !answers(is.ID, v.Path()) {
		err = fmt.Errorf("what came back for the settings of %s is not about that vault, so nothing was changed", v.Name)
	}
	return is, err
}

// GrantReading gives who the roles for reading everything in the vault. Azure
// can take ten minutes until they work. The roles go one after the other. If
// the second one is not given, the error says that the first one is there.
func (c *Client) GrantReading(ctx context.Context, v Vault, who auth.Account) error {
	if who.ObjectID == "" {
		return errors.New("Azure did not say who you are")
	}
	is, err := c.settingsFor(ctx, v)
	if err != nil {
		return err
	}
	if !is.Properties.RBAC {
		return &finding{NoPolicy, v.Name + " uses access policies, so Azure roles have no effect on it"}
	}
	kind := "User"
	if who.IsApp {
		kind = "ServicePrincipal"
	}
	for i, role := range readRoles {
		body := map[string]any{"properties": map[string]string{
			"roleDefinitionId": "/subscriptions/" + v.SubscriptionID + "/providers/Microsoft.Authorization/roleDefinitions/" + role.id,
			"principalId":      who.ObjectID,
			"principalType":    kind,
		}}
		path := v.Path() + "/providers/Microsoft.Authorization/roleAssignments/" + uuid.NewV4().String()
		var yes struct {
			ID         string `json:"id"`
			Properties struct {
				Who  string `json:"principalId"`
				Role string `json:"roleDefinitionId"`
			} `json:"properties"`
		}
		err := c.change(watched(ctx), http.MethodPut, path, "2022-04-01", body, &yes)
		if err == nil {
			err = named(yes.ID)
		}
		// Azure's yes names the assignment that it has made, and says whose it is
		// and of which role. One that names another is not Azure's, or not to this
		// change.
		if err == nil && !(answers(yes.ID, path) && said(yes.Properties.Who, who.ObjectID) && saidRole(yes.Properties.Role, role.id)) {
			err = &finding{Unsure, "the answer was a yes that is not about " + role.name + " on " + v.Name}
		}
		if err == nil || errorCode(err) == "RoleAssignmentExists" {
			continue
		}
		if i == 0 {
			return err
		}
		// The first role is there, whatever has become of this one: Azure can
		// let people give away some roles only, it can be busy, and the token
		// for the second one may not come. Whoever heard only that would take
		// it that nothing has changed.
		p := Explain(err)
		said := fmt.Sprintf("You have the role %s now, but not %s: ", readRoles[0].name, role.name)
		if p.Reason == Unsure {
			said = fmt.Sprintf("You have the role %s now. Whether you have %s as well is not clear: ", readRoles[0].name, role.name)
		}
		// Only this error tells the window what to sign in for, so it stays one.
		if need := (*auth.SignInRequiredError)(nil); errors.As(err, &need) {
			return &auth.SignInRequiredError{Request: need.Request, Err: errors.New(said + need.Err.Error())}
		}
		// The window offers to go on with the account that the Azure CLI has by
		// now, or the browser in place of an Azure CLI that is gone. It does so
		// by the reason that it hears, so these two keep theirs.
		if other := (*auth.OtherUserError)(nil); errors.As(err, &other) {
			return &finding{OtherUser, said + other.Error()}
		}
		if errors.Is(err, auth.ErrNoCLI) {
			return &finding{NoCLI, said + auth.ErrNoCLI.Error()}
		}
		err = &finding{Unsure, said + p.Message}
		if p.Intercepted {
			err = errors.Join(err, errNotAzure)
		}
		return err
	}
	return nil
}

// answers tells whether the ID in a yes of Azure's is the path that the change
// went to. Azure writes the same ID in other letters at times.
func answers(id, path string) bool {
	sent, err := url.PathUnescape(path)
	return err == nil && strings.EqualFold(short(id), short(sent))
}

// short is a path of the management API with its subscription written the
// short way. Microsoft's examples of some calls write the same subscription
// as /providers/Microsoft.Subscription/subscriptions/ID.
func short(path string) string {
	const long, next = "/providers/microsoft.subscription", "/subscriptions/"
	if lower := strings.ToLower(path); strings.HasPrefix(lower, long+next) {
		return path[len(long):]
	}
	return path
}

// said tells whether what a yes says about the change is what was sent, in
// whatever letters. A yes that leaves it out says nothing else.
func said(got, sent string) bool {
	return got == "" || strings.EqualFold(got, sent)
}

// saidRole is said for a role. A role is the same one wherever Azure has
// written it down, so only the GUID at its end counts.
func saidRole(got, sent string) bool {
	guid := func(id string) string { return id[strings.LastIndex(id, "/")+1:] }
	return got == "" || strings.EqualFold(guid(got), guid(sent))
}

// CheckAddress reports why a vault's firewall cannot have a rule for address.
func CheckAddress(address string) error {
	a, err := netip.ParseAddr(address)
	if err != nil || !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return fmt.Errorf("the vault sees you coming from %q, and its firewall only takes public IPv4 addresses", address)
	}
	return nil
}

// AllowAddress adds a rule for address to the vault's firewall. Azure can take
// some minutes until it works.
func (c *Client) AllowAddress(ctx context.Context, v Vault, address string) error {
	if err := CheckAddress(address); err != nil {
		return err
	}
	is, err := c.settingsFor(ctx, v)
	if err != nil {
		return err
	}
	network := is.Properties.Network
	var action string
	var rules []json.RawMessage
	if err := errors.Join(decode(network["defaultAction"], &action), decode(network["ipRules"], &rules)); err != nil {
		return fmt.Errorf("could not read the firewall of %s: %w", v.Name, err)
	}
	// Old vaults do not say whether they can be reached from the internet. They can.
	if !strings.EqualFold(cmp.Or(is.Properties.Access, "Enabled"), "Enabled") || !strings.EqualFold(action, "Deny") {
		return fmt.Errorf("the firewall of %s does not decide who can connect, so a rule would not help", v.Name)
	}
	for _, raw := range rules {
		var rule struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &rule); err != nil {
			return fmt.Errorf("could not read the firewall of %s: %w", v.Name, err)
		}
		if covers(rule.Value, address) {
			return nil // it only needs time
		}
	}
	// Azure replaces the firewall as a whole, so everything that was there goes
	// back as it came.
	rules = append(rules, json.RawMessage(`{"value":"`+address+`/32"}`))
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	network["ipRules"] = raw
	// What goes to Azure, to hold its yes against.
	var sent firewall
	whole, err := json.Marshal(network)
	if err == nil {
		err = json.Unmarshal(whole, &sent)
	}
	if err != nil {
		return fmt.Errorf("could not read the firewall of %s: %w", v.Name, err)
	}
	var yes struct {
		ID         string `json:"id"`
		Properties struct {
			Network *firewall `json:"networkAcls"`
		} `json:"properties"`
	}
	if err := c.change(once(ctx), http.MethodPatch, v.Path(), settingsVersion, map[string]any{"properties": map[string]any{"networkAcls": network}}, &yes); err != nil {
		return err
	}
	// Azure's yes is the vault as it is now. One that names something else is
	// not Azure's, or not to this change. The firewall went as a whole, so if
	// the one that came back lacks a rule, that rule may be gone.
	err = named(yes.ID)
	switch now := yes.Properties.Network; {
	case err != nil:
	case !answers(yes.ID, v.Path()):
		err = &finding{Unsure, "the answer was a yes about something else than " + v.Name}
	case now != nil && !now.has(sent):
		err = &finding{Unsure, "Azure said yes, but the firewall that came back with it lacks a rule that was sent"}
	}
	if err != nil {
		// Nobody knows then what the firewall has, and only a look at it tells.
		return &finding{Unsure, err.Error() + ". Look at the firewall of " + v.Name + " in the Azure portal"}
	}
	return nil
}

// firewall is what a vault's firewall lets in: ranges of addresses, and
// subnets of Azure's virtual networks.
type firewall struct {
	Ranges  []ipRange `json:"ipRules"`
	Subnets []subnet  `json:"virtualNetworkRules"`
}

type (
	ipRange struct {
		Value string `json:"value"`
	}
	subnet struct {
		ID string `json:"id"`
	}
)

// has tells whether the firewall has every rule of another one. An address is
// the same range with its length and without, and Azure writes the same
// subnet in other letters at times.
func (f firewall) has(all firewall) bool {
	for _, want := range all.Ranges {
		if !slices.ContainsFunc(f.Ranges, func(r ipRange) bool {
			return strings.TrimSuffix(r.Value, "/32") == strings.TrimSuffix(want.Value, "/32")
		}) {
			return false
		}
	}
	for _, want := range all.Subnets {
		if !slices.ContainsFunc(f.Subnets, func(s subnet) bool { return strings.EqualFold(s.ID, want.ID) }) {
			return false
		}
	}
	return true
}

// decode leaves to alone if there is nothing to read.
func decode(raw json.RawMessage, to any) error {
	if raw == nil {
		return nil
	}
	return json.Unmarshal(raw, to)
}

// covers tells whether a rule, which is an address or a range, has the address.
func covers(rule, address string) bool {
	if rule == address {
		return true
	}
	r, err := netip.ParsePrefix(rule)
	return err == nil && r.Contains(netip.MustParseAddr(address))
}

func (c *Client) armOptions() *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: c.options,
		// The SDK would switch services on in the user's subscription by itself.
		DisableRPRegistration: true,
	}
}

// change has Azure's management API change something, with a context from once
// or watched. Its yes comes with what is there now, which is read into now. It
// has two minutes, as a secret that is saved has: its answer can begin and
// never end, and then nobody knows whether Azure has made it.
func (c *Client) change(ctx context.Context, method, path, version string, body, now any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	return unsure(ctx, c.manage(ctx, method, path, version, body, now))
}

// manage calls Azure's management API and reads the answer into to.
func (c *Client) manage(ctx context.Context, method, path, version string, body, to any) error {
	return c.ask(ctx, method, path, "api-version="+version, body, to)
}

// ask is manage for a question that has more to it than a version.
func (c *Client) ask(ctx context.Context, method, path, query string, body, to any) error {
	client, err := arm.NewClient("strongroom", "v0.0.0", c.cred, c.armOptions())
	if err != nil {
		return err
	}
	r, err := runtime.NewRequest(ctx, method, client.Endpoint()+path+"?"+query)
	if err != nil {
		return err
	}
	if body != nil {
		if err := runtime.MarshalAsJSON(r, body); err != nil {
			return err
		}
	}
	resp, err := client.Pipeline().Do(r)
	if err != nil {
		return err
	}
	if !runtime.HasStatusCode(resp, http.StatusOK, http.StatusCreated) {
		return runtime.NewResponseError(resp)
	}
	if to == nil {
		return nil
	}
	return runtime.UnmarshalAsJSON(resp, to)
}
