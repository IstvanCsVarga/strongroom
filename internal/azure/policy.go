package azure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
)

// Level is how much an access policy lets somebody do with what a vault has of
// one kind.
type Level string

const (
	Read   Level = "read"   // see what is there, and read it
	Write  Level = "write"  // make it, and add a version to it
	Delete Level = "delete" // delete it, and bring it back
)

// Want is one thing that the user wants their access policy to allow.
type Want struct {
	Kind  Kind  `json:"kind"`
	Level Level `json:"level"`
}

// ticks is every permission that Strongroom ever adds to an access policy, in
// Azure's words. Nobody can ask it for another one: not for purging, which
// cannot be undone, nor for backup and restore, for what a key does, such as
// signing, for the issuers and contacts of certificates, or for anything about
// storage accounts. A tick is for what Strongroom does itself and no more, so
// there is no "update" for keys and certificates, and no "import" for keys.
var ticks = map[Kind]map[Level][]string{
	Secret:      {Read: {"get", "list"}, Write: {"set"}, Delete: {"delete", "recover"}},
	Key:         {Read: {"get", "list"}, Write: {"create"}, Delete: {"delete", "recover"}},
	Certificate: {Read: {"get", "list"}, Write: {"create", "import"}, Delete: {"delete", "recover"}},
}

// Permissions is what a level stands for with a kind, in Azure's words. The
// kind is as Azure calls it, such as "secrets".
func Permissions(kind string, level Level) []string {
	return slices.Clone(ticks[Kind(strings.TrimSuffix(kind, "s"))][level])
}

var (
	levels = []Level{Read, Write, Delete}
	// The kinds that an access policy has permissions for, as Azure calls them.
	policyKinds = []string{"secrets", "keys", "certificates", "storage"}
	// Azure's permissions are words such as "get" and "wrapKey".
	permissionName = regexp.MustCompile(`^[A-Za-z]{1,32}$`)
)

// Allowed is what an access policy allows of one kind, or what of that is new.
type Allowed struct {
	Kind   string   // as Azure calls it: "secrets", "keys", "certificates" or "storage"
	Levels []Level  // the levels that it has all of. Of what is new: those that it had nothing of
	Others []string // what else it has, in Azure's words. Of what is new: what a level lacked that it had a part of
}

// OwnPolicy is the user's own entry in the access policies of a vault, with
// what they want added to it, as it was when somebody looked.
type OwnPolicy struct {
	Had   bool      // whether the user has an entry already
	After []Allowed // what the entry allows once the change is made
	New   []Allowed // what of that is new. Nothing, if the entry has it all
	// ReadsSecrets tells whether the entry lets the user get a secret then. The
	// private key of a certificate that can be exported is one: Key Vault keeps
	// it as a secret.
	ReadsSecrets bool

	wants  []Want
	tenant string
	had    []string            // what the entry had, to tell whether it has changed
	send   map[string][]string // what it had and what is new, by kind
}

// policyEntry is what Azure says about one entry of a vault's access policies.
type policyEntry struct {
	Tenant      string              `json:"tenantId"`
	ObjectID    string              `json:"objectId"`
	Application string              `json:"applicationId"`
	Permissions map[string][]string `json:"permissions"`
}

// checked returns the ticks in wants, each once and in the order of the table.
func checked(wants []Want) ([]Want, error) {
	if len(wants) == 0 {
		return nil, errors.New("tick what the access policy should allow first")
	}
	if slices.ContainsFunc(wants, func(w Want) bool { return ticks[w.Kind][w.Level] == nil }) {
		return nil, errors.New("Strongroom only writes access policies for reading, writing and deleting secrets, keys and certificates")
	}
	var all []Want
	for _, kind := range []Kind{Secret, Key, Certificate} {
		for _, level := range levels {
			if w := (Want{kind, level}); slices.Contains(wants, w) {
				all = append(all, w)
			}
		}
	}
	return all, nil
}

// allows tells whether a list of permissions has one. Azure's "all" has
// everything that Strongroom asks for.
func allows(names []string, name string) bool {
	return slices.ContainsFunc(names, func(has string) bool { return strings.EqualFold(has, name) || strings.EqualFold(has, "all") })
}

// OwnPolicy asks Azure what the user's own access policy on the vault allows,
// and works out what it would allow with wants. It changes nothing. Only a
// vault that uses access policies has an answer, and only Azure says which
// one does.
//
// The user's own entry is the one with their object ID and no application.
// That ID is theirs in the tenant of the session, so only a vault of that
// tenant has an answer.
// Its permissions are Azure's words, written by whoever manages the vault, and
// the user is to read them in a question. So an entry with anything but plain
// words in it is left alone.
func (c *Client) OwnPolicy(ctx context.Context, v Vault, who auth.Account, wants []Want) (OwnPolicy, error) {
	wants, err := checked(wants)
	if err != nil {
		return OwnPolicy{}, err
	}
	if who.ObjectID == "" {
		return OwnPolicy{}, errors.New("Azure did not say who you are")
	}
	looking, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	is, err := c.settings(looking, v)
	if err != nil {
		return OwnPolicy{}, late(looking, err)
	}
	p := is.Properties
	var entries []policyEntry
	switch {
	// As in Protection: without the name the answer is not Azure's or not all of
	// it, and would read as a vault that nobody has a policy for.
	case !strings.EqualFold(is.Name, v.Name):
		return OwnPolicy{}, fmt.Errorf("the answer is not about %s", v.Name)
	case p.RBAC:
		return OwnPolicy{}, &finding{NoRole, v.Name + ` uses Azure roles, so an access policy would have no effect on it. "Give yourself access" asks for a role instead`}
	case !guid.MatchString(p.Tenant):
		return OwnPolicy{}, fmt.Errorf("Azure did not say which tenant %s belongs to, and an access policy has to name it", v.Name)
	// The entry names who.ObjectID, which is somebody in the tenant of the
	// session only. A vault of another tenant would take it and let nobody in.
	case !strings.EqualFold(p.Tenant, string(c.Tenant)):
		return OwnPolicy{}, &finding{WrongTenant, v.Name + " belongs to another tenant than the one that you are signed in to. Azure knows you by another ID in each tenant, so an access policy from here would be for nobody"}
	}
	// Azure sends the list with every vault, if only an empty one. Without it
	// nobody knows what the user has, and what is sent could take its place.
	if err := decode(p.Policies, &entries); err != nil {
		return OwnPolicy{}, fmt.Errorf("could not read the access policies of %s: %w", v.Name, err)
	} else if entries == nil {
		return OwnPolicy{}, fmt.Errorf("Azure did not send the access policies of %s", v.Name)
	}
	own := OwnPolicy{wants: wants, tenant: p.Tenant, send: map[string][]string{"secrets": {}, "keys": {}, "certificates": {}}}
	unshown := fmt.Errorf("your access policy on %s has something in it that Strongroom cannot show you, so it leaves the policy as it is. The Azure portal can change it", v.Name)
	for _, e := range entries {
		if !strings.EqualFold(e.ObjectID, who.ObjectID) || e.Application != "" {
			continue
		}
		// Azure only takes entries of the vault's tenant. One that names another
		// is not what Microsoft describes, and what is sent would not be it.
		if !strings.EqualFold(e.Tenant, p.Tenant) {
			return OwnPolicy{}, unshown
		}
		own.Had = true
		for kind, names := range e.Permissions {
			for _, name := range names {
				if !slices.Contains(policyKinds, kind) || !permissionName.MatchString(name) {
					return OwnPolicy{}, unshown
				}
				if !slices.ContainsFunc(own.send[kind], func(has string) bool { return strings.EqualFold(has, name) }) {
					own.send[kind] = append(own.send[kind], name)
					own.had = append(own.had, strings.ToLower(kind+" "+name))
				}
				// Azure has 21 permissions for keys and fewer for the others. With
				// far more of a kind, the question would be one that nobody reads.
				if len(own.send[kind]) > 40 {
					return OwnPolicy{}, unshown
				}
			}
		}
	}
	slices.Sort(own.had)
	// A level is new if the entry had nothing of it. If it had a part, the rest
	// is new, and is told in Azure's words.
	fresh, lacked := map[string][]Level{}, map[string][]string{}
	for _, w := range wants {
		kind, all := string(w.Kind)+"s", ticks[w.Kind][w.Level]
		missing := slices.DeleteFunc(slices.Clone(all), func(name string) bool { return allows(own.send[kind], name) })
		own.send[kind] = append(own.send[kind], missing...)
		if len(missing) == len(all) {
			fresh[kind] = append(fresh[kind], w.Level)
		} else {
			lacked[kind] = append(lacked[kind], missing...)
		}
	}
	// Strongroom lists what a vault has before it creates, deletes or brings
	// back anything. Reading is not added by itself: only what was ticked is.
	for _, w := range wants {
		if kind := string(w.Kind) + "s"; w.Level != Read && !(allows(own.send[kind], "get") && allows(own.send[kind], "list")) {
			return OwnPolicy{}, fmt.Errorf("writing or deleting %s is of no use here without reading them: Strongroom lists what a vault has before it creates, deletes or brings back anything. Tick reading for %[1]s as well", kind)
		}
	}
	own.ReadsSecrets = allows(own.send["secrets"], "get")
	for _, kind := range policyKinds {
		if len(fresh[kind])+len(lacked[kind]) > 0 {
			own.New = append(own.New, Allowed{Kind: kind, Levels: fresh[kind], Others: lacked[kind]})
		}
		if len(own.send[kind]) == 0 {
			continue
		}
		// A level is told as one if the entry has all of it by name. The rest is
		// told in Azure's words.
		after := Allowed{Kind: kind, Others: slices.Clone(own.send[kind])}
		for _, level := range levels {
			part := ticks[Kind(strings.TrimSuffix(kind, "s"))][level]
			rest := slices.DeleteFunc(slices.Clone(after.Others), func(name string) bool {
				return slices.ContainsFunc(part, func(of string) bool { return strings.EqualFold(of, name) })
			})
			if len(part) > 0 && len(rest) == len(after.Others)-len(part) {
				after.Levels, after.Others = append(after.Levels, level), rest
			}
		}
		if len(after.Others) == 0 {
			after.Others = nil
		}
		own.After = append(own.After, after)
	}
	return own, nil
}

// AllowMore adds what is new in seen to the user's own access policy on the
// vault, or makes them one. The vault can take some seconds until it goes by
// that.
//
// It looks once more first, and sends nothing unless the user's entry is as it
// was in seen. That look refuses a vault of another tenant as the first one
// does, so the tenant is the one of the session both times. Then it sends that
// entry alone, with what it had and what is new, for Azure to add to the
// vault's list. Microsoft does not say whether Azure adds to an entry that is
// there or puts the new one in its place, and so the entry comes out the same
// either way. Nothing is sent about any other entry, or about the vault itself.
func (c *Client) AllowMore(ctx context.Context, v Vault, who auth.Account, seen OwnPolicy) error {
	now, err := c.OwnPolicy(ctx, v, who, seen.wants)
	switch {
	case err != nil:
		return err
	case now.Had != seen.Had || !slices.Equal(now.had, seen.had):
		return fmt.Errorf("your access policy on %s has changed meanwhile, so nothing was sent. Try again to see what it allows now", v.Name)
	case len(now.New) == 0:
		return nil
	}
	body := map[string]any{"properties": map[string]any{"accessPolicies": []any{map[string]any{
		"tenantId": now.tenant, "objectId": who.ObjectID, "permissions": now.send,
	}}}}
	change, cancel := context.WithTimeout(once(ctx), patience)
	defer cancel()
	var yes struct {
		ID string `json:"id"`
	}
	if err := c.manage(change, http.MethodPut, v.Path()+"/accessPolicies/add", settingsVersion, body, &yes); err != nil {
		// If the time is over before the change has left, as when its token does
		// not come, nothing was sent.
		if left, _ := change.Value(leftKey{}).(*bool); left != nil && !*left {
			return late(change, err)
		}
		return unsure(change, err)
	}
	// Azure's yes names the access policies of the vault. One that names
	// something else is not Azure's, or not to this change.
	if err := named(yes.ID); err != nil || v.holds(yes.ID) {
		return err
	}
	return &finding{Unsure, "the answer was a yes about something else than " + v.Name}
}

// holds tells whether an ID from Azure is the vault's, or of something in it.
// Azure writes the same ID in other letters at times.
func (v Vault) holds(id string) bool {
	own := []string{"", "subscriptions", v.SubscriptionID, "resourceGroups", v.ResourceGroup, "providers", "Microsoft.KeyVault", "vaults", v.Name}
	parts := strings.Split(id, "/")
	return len(parts) >= len(own) && slices.EqualFunc(parts[:len(own)], own, strings.EqualFold)
}
