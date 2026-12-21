package azure

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Reach says from where a vault can be reached.
type Reach string

const (
	Internet  Reach = "internet"  // from everywhere
	Chosen    Reach = "chosen"    // from what its firewall lets in
	Private   Reach = "private"   // through private endpoints only
	Perimeter Reach = "perimeter" // as its network security perimeter says
	Unclear   Reach = ""          // Azure said something that Strongroom does not know
)

// Setting is a switch of a vault, as far as Azure has said.
type Setting string

const (
	On     Setting = "on"
	Off    Setting = "off"
	Unsaid Setting = "" // Azure left it out
)

// Protection is how a vault is set up to keep what is in it.
type Protection struct {
	SoftDelete      Setting `json:"softDelete"`      // what is deleted can come back
	Days            int     `json:"days"`            // for how long
	PurgeProtection bool    `json:"purgeProtection"` // and nobody can purge it before
	Roles           bool    `json:"roles"`           // Azure roles say who gets in, not access policies
	Reach           Reach   `json:"reach"`
	Addresses       int     `json:"addresses"` // rules of the firewall for addresses
	Subnets         int     `json:"subnets"`   // and for subnets of virtual networks
	Trusted         bool    `json:"trusted"`   // Microsoft's own services get past the firewall
}

// Protection asks Azure how the vault is set up. It changes nothing, and asks
// the vault itself for nothing.
func (c *Client) Protection(ctx context.Context, v Vault) (Protection, error) {
	is, err := c.settings(ctx, v)
	if err != nil {
		return Protection{}, err
	}
	// Azure always names what it answers about. Without the name the answer is
	// not Azure's or not all of it, and would read as a vault with nothing on.
	if !strings.EqualFold(is.Name, v.Name) {
		return Protection{}, fmt.Errorf("the answer is not about %s", v.Name)
	}
	p := is.Properties
	var action, bypass string
	var addresses, subnets []json.RawMessage
	if err := errors.Join(decode(p.Network["defaultAction"], &action), decode(p.Network["bypass"], &bypass), decode(p.Network["ipRules"], &addresses), decode(p.Network["virtualNetworkRules"], &subnets)); err != nil {
		return Protection{}, fmt.Errorf("could not read the firewall of %s: %w", v.Name, err)
	}
	now := Protection{PurgeProtection: p.NoPurge, Roles: p.RBAC}
	switch {
	case p.SoftDelete == nil:
	case *p.SoftDelete:
		now.SoftDelete, now.Days = On, cmp.Or(p.Days, 90) // vaults from before the days could be chosen do not say
	default:
		// Protection against purging does nothing without soft delete.
		now.SoftDelete, now.PurgeProtection = Off, false
	}
	// Microsoft's own services get past a firewall unless the vault says no.
	trusted := !strings.EqualFold(bypass, "None")
	// Old vaults do not say whether they can be reached from the internet. They can.
	switch access := strings.ToLower(cmp.Or(p.Access, "Enabled")); {
	case access == "disabled":
		now.Reach, now.Trusted = Private, trusted
	case access == "securedbyperimeter":
		now.Reach = Perimeter
	case access != "enabled":
		now.Reach = Unclear
	case strings.EqualFold(action, "Deny"):
		now.Reach, now.Addresses, now.Subnets, now.Trusted = Chosen, len(addresses), len(subnets), trusted
	case action == "" || strings.EqualFold(action, "Allow"):
		now.Reach = Internet
	default:
		now.Reach = Unclear
	}
	return now, nil
}
