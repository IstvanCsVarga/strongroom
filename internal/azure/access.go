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

// GrantReading gives who the roles for reading everything in the vault. Azure
// can take ten minutes until they work.
func (c *Client) GrantReading(ctx context.Context, v Vault, who auth.Account) error {
	if who.ObjectID == "" {
		return errors.New("Azure did not say who you are")
	}
	is, err := c.settings(ctx, v)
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
		err := c.change(watched(ctx), http.MethodPut, v.Path()+"/providers/Microsoft.Authorization/roleAssignments/"+uuid.NewV4().String(), "2022-04-01", body)
		if err == nil || errorCode(err) == "RoleAssignmentExists" {
			continue
		}
		if p := Explain(err); i > 0 && p.Reason == NotAllowed { // Azure can let people give away some roles only
			return &finding{Unsure, fmt.Sprintf("You have the role %s now, but not %s: %s", readRoles[0].name, role.name, p.Message)}
		}
		return err
	}
	return nil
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
	is, err := c.settings(ctx, v)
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
	return c.change(once(ctx), http.MethodPatch, v.Path(), settingsVersion, map[string]any{"properties": map[string]any{"networkAcls": network}})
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
// or watched. Its yes comes with what is there now.
func (c *Client) change(ctx context.Context, method, path, version string, body any) error {
	var now struct {
		ID string `json:"id"`
	}
	if err := c.manage(ctx, method, path, version, body, &now); err != nil {
		return unsure(ctx, err)
	}
	return named(now.ID)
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
