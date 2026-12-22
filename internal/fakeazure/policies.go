package fakeazure

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Policy is one entry of a vault's access policies. It says what somebody may
// do with what is in a vault that does not use roles.
type Policy struct {
	Tenant      string              `json:"tenantId"`                // the vault's if empty
	ObjectID    string              `json:"objectId"`                // a user, a group or an application
	Application string              `json:"applicationId,omitempty"` // if set, only through this application
	Permissions map[string][]string `json:"permissions"`             // by kind, such as "secrets"
}

// permissions are the names that Microsoft's reference has for each kind. It
// writes them in small letters in one place and with capitals in another, so
// the fake takes both.
var permissions = map[string][]string{
	"secrets":      strings.Fields("all get list set delete backup restore recover purge"),
	"keys":         strings.Fields("all encrypt decrypt wrapKey unwrapKey sign verify get list create update import delete backup restore recover purge release rotate getrotationpolicy setrotationpolicy"),
	"certificates": strings.Fields("all get list delete create import update managecontacts getissuers listissuers setissuers deleteissuers manageissuers recover purge backup restore"),
	"storage":      strings.Fields("all get list delete set update regeneratekey recover purge backup restore setsas listsas getsas deletesas"),
}

// same tells whether two entries are for the same one.
func (p *Policy) same(other *Policy) bool {
	return strings.EqualFold(p.ObjectID, other.ObjectID) && strings.EqualFold(p.Application, other.Application)
}

// policies is what the vault says its access policies are.
func (v *Vault) policies() []*Policy {
	all := make([]*Policy, 0, len(v.Policies))
	for _, p := range v.Policies {
		shown := *p
		shown.Tenant = cmp.Or(p.Tenant, v.Tenant, Tenant)
		all = append(all, &shown)
	}
	return all
}

// allows tells whether the own entry of who asks has a permission for a kind
// in the policies that the vault goes by. They are who their token says that
// they are in the vault's tenant.
//
// Two guesses, from memory. Azure's word for everything, "all", is not for
// purging. And an entry with an application is for somebody who comes through
// that application, which the fake's user never does.
func allows(policies []*Policy, who, kind, permission string) bool {
	return slices.ContainsFunc(policies, func(p *Policy) bool {
		return strings.EqualFold(p.ObjectID, who) && p.Application == "" && slices.ContainsFunc(p.Permissions[kind], func(has string) bool {
			return strings.EqualFold(has, permission) || strings.EqualFold(has, "all") && permission != "purge"
		})
	})
}

// needs is the kind and the permission that an access policy must have for a
// request. Microsoft lists the permissions, but not which request takes which:
// this is from memory. The fake only changes secrets, so "set" is all that a
// change can need.
func needs(r *http.Request) (kind, permission string) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	kind, deleted := strings.CutPrefix(parts[0], "deleted")
	switch {
	case r.Method == http.MethodGet && (len(parts) == 1 || len(parts) == 3 && parts[2] == "versions"):
		return kind, "list"
	case r.Method == http.MethodGet:
		return kind, "get"
	case r.Method == http.MethodPost:
		return kind, "recover"
	case r.Method == http.MethodDelete && deleted:
		return kind, "purge"
	case r.Method == http.MethodDelete:
		return kind, "delete"
	}
	return kind, "set"
}

// changePolicies is accessPolicies/add, replace and remove. Microsoft's
// reference has the request, and the answer to one that adds a single entry.
// It says that a vault has room for 1024 entries and a request for 16, and
// that all of them must be of the vault's tenant. The rest is a guess:
//
//   - that add puts new permissions into the entry that somebody has, and
//     leaves what is there. ReplacesPolicies makes it the other way.
//   - that replace puts what is sent in the place of all entries. It may well
//     change only the entries that it names: Terraform's provider uses it to
//     change one.
//   - that remove takes away the whole entry of everybody that it names.
//     Strongroom uses neither replace nor remove, so nothing rests on these two.
//   - that the answer lists all entries of the vault, with 201 if one of them
//     is new and 200 if not.
//   - every refusal: its status, its code and its words.
//   - that a change works at once. Propagation makes it take time.
func (a *Azure) changePolicies(w http.ResponseWriter, r *http.Request, v *Vault) {
	var body struct {
		Properties struct {
			Policies []*Policy `json:"accessPolicies"`
		} `json:"properties"`
	}
	refuse := func(message string) { fail(w, http.StatusBadRequest, "BadRequest", message, "") }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Properties.Policies == nil {
		refuse("The request has no access policies.")
		return
	}
	sent := body.Properties.Policies
	if len(sent) > 16 {
		refuse("A request can have up to 16 access policies.")
		return
	}
	tenant := cmp.Or(v.Tenant, Tenant)
	for _, p := range sent {
		if p == nil || !strings.EqualFold(p.Tenant, tenant) || p.ObjectID == "" || p.Application != "" && !guid.MatchString(p.Application) {
			refuse("An access policy needs the tenant ID of the vault, an object ID and, if it has one, an application ID that is a GUID.")
			return
		}
		for kind, names := range p.Permissions {
			for _, name := range names {
				if !slices.ContainsFunc(permissions[kind], func(known string) bool { return strings.EqualFold(known, name) }) {
					refuse("'" + name + "' is not a permission for " + kind + ".")
					return
				}
			}
		}
	}
	next, status := slices.Clone(v.Policies), http.StatusOK
	switch r.PathValue("kind") {
	case "add":
		for _, p := range sent {
			i := slices.IndexFunc(next, p.same)
			if i < 0 {
				next, status = append(next, p), http.StatusCreated
				continue
			}
			had := *next[i]
			if a.ReplacesPolicies {
				had.Permissions = p.Permissions
			} else {
				had.Permissions = joined(had.Permissions, p.Permissions)
			}
			next[i] = &had
		}
	case "replace":
		next = sent
	case "remove":
		next = slices.DeleteFunc(next, func(has *Policy) bool { return slices.ContainsFunc(sent, has.same) })
	default:
		refuse("The operation kind '" + r.PathValue("kind") + "' is not one of add, replace and remove.")
		return
	}
	if len(next) > 1024 {
		refuse("A vault can have up to 1024 access policies.")
		return
	}
	// A change takes a while. Until then the vault goes by what it had: one that
	// gets more goes on allowing what it allowed. A second change meanwhile does
	// not bring the first one forward.
	if time.Since(v.policed) >= a.Propagation {
		v.was = v.Policies
	}
	v.Policies, v.policed = next, time.Now()
	reply(w, status, map[string]any{
		"id": v.ID() + "/accessPolicies/", "type": "Microsoft.KeyVault/vaults/accessPolicies",
		"properties": map[string]any{"accessPolicies": v.policies()},
	})
}

// joined is what two entries allow together, by kind.
func joined(had, more map[string][]string) map[string][]string {
	all := map[string][]string{}
	for kind, names := range had {
		all[kind] = slices.Clone(names)
	}
	for kind, names := range more {
		for _, name := range names {
			if !slices.ContainsFunc(all[kind], func(has string) bool { return strings.EqualFold(has, name) }) {
				all[kind] = append(all[kind], name)
			}
		}
	}
	return all
}
