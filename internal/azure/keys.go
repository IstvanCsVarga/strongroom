package azure

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
)

// KeySpec is a key as somebody wants it made. Strongroom makes the kinds that
// a vault keeps in software. A new key is switched on, and can be used for
// everything that its kind does: see Operations.
type KeySpec struct {
	Name    string     `json:"name"`
	Kind    string     `json:"kind"`    // RSA or EC
	Size    int        `json:"size"`    // of an RSA key, in bits: 2048, 3072 or 4096
	Curve   string     `json:"curve"`   // of an EC key: P-256, P-384 or P-521
	Expires *time.Time `json:"expires"` // nil if it does not expire
}

// CheckKey has an error for a key that Strongroom does not make, which says
// what to change.
func CheckKey(spec KeySpec) error {
	if err := CheckItem(spec.Name, ""); err != nil {
		return err
	}
	switch spec.Kind {
	case "RSA":
		if spec.Curve != "" {
			return errors.New("an RSA key has a size and no curve")
		}
		if !slices.Contains([]int{2048, 3072, 4096}, spec.Size) {
			return errors.New("an RSA key has 2048, 3072 or 4096 bits")
		}
	case "EC":
		if spec.Size != 0 {
			return errors.New("an EC key has a curve and no size")
		}
		if !slices.Contains([]string{"P-256", "P-384", "P-521"}, spec.Curve) {
			return errors.New("an EC key is on the curve P-256, P-384 or P-521")
		}
	default:
		return errors.New("a key is of the kind RSA or EC. Strongroom makes no other")
	}
	if spec.Expires != nil && !spec.Expires.After(time.Now()) {
		return errors.New("a new key cannot expire in the past. Choose a later date, or none")
	}
	// A year has four digits where a date is written and where it is sent to
	// the window, and on the last day of 9999 some time zone is a year further.
	if spec.Expires != nil && !spec.Expires.Before(time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)) {
		return errors.New("a new key cannot expire after the year 9999. Choose an earlier date, or none")
	}
	return nil
}

// CreateKey makes a new key. If the name is taken, it changes nothing: Key
// Vault itself would add a version to the key that is there. Azure's answer
// about the versions of the name is a list, an empty one where the name is
// free, and each entry says which key it is about. The SDK also takes an
// answer without a list, and an entry that says nothing. Neither tells that
// the name is free, so nothing is sent then. That list is read as look says:
// each page has two minutes, and all of them ten together.
func (c *Client) CreateKey(ctx context.Context, vault string, spec KeySpec) (Item, error) {
	if err := CheckKey(spec); err != nil {
		return Item{}, err
	}
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	unread := false
	versions := list("/keys/"+spec.Name+"/versions", v.keys.NewListKeyPropertiesVersionsPager(spec.Name, nil), func(p azkeys.ListKeyPropertiesVersionsResponse) []Item {
		items := convert(p.Value, keyItem)
		unread = p.Value == nil || len(items) != len(p.Value)
		return items
	})
	reading, cancel := c.look(ctx)
	defer cancel()
	for versions.More() {
		page, err := versions.Next(reading)
		if p := Explain(err); p != nil && p.Reason == NotFound {
			break
		}
		if err != nil {
			return Item{}, err
		}
		if unread {
			return Item{}, &finding{Intercepted, "what came back for the versions of " + spec.Name + " is not a list as Azure sends it, so the key was not made"}
		}
		if len(page) > 0 && page[0].Managed {
			return Item{}, &finding{Exists, fmt.Sprintf("%s already has a key named %s, which belongs to a certificate", vault, spec.Name)}
		}
		if len(page) > 0 {
			return Item{}, &finding{Exists, fmt.Sprintf("%s already has a key named %s. Open that key to give it a new version", vault, spec.Name)}
		}
	}
	return c.makeKey(ctx, vault, spec.Name, parameters(spec, Operations(spec.Kind), nil))
}

// Operations is what a new key of a kind can be used for: everything that
// such a key does in a vault. Strongroom names it to Azure and to the user,
// so that neither is left to guess.
func Operations(kind string) []string {
	if kind == "RSA" {
		return []string{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}
	}
	return []string{"sign", "verify"}
}

// parameters is what Azure is asked for a key that CheckKey lets through, and
// that can be used for these operations. It says that the key is switched on,
// as it would be if nothing was said.
func parameters(spec KeySpec, operations []string, tags map[string]*string) azkeys.CreateKeyParameters {
	p := azkeys.CreateKeyParameters{Kty: new(azkeys.KeyType(spec.Kind)), Tags: tags}
	for _, op := range operations {
		p.KeyOps = append(p.KeyOps, new(azkeys.KeyOperation(op)))
	}
	if spec.Kind == "RSA" {
		p.KeySize = new(int32(spec.Size))
	} else {
		p.Curve = new(azkeys.CurveName(spec.Curve))
	}
	p.KeyAttributes = &azkeys.KeyAttributes{Enabled: new(true), Expires: spec.Expires}
	return p
}

// Renewable is the current version of a key as somebody has looked at it, for
// a new version like it.
type Renewable struct {
	Like       KeySpec    // what a new version would be: of this kind and size or curve, without a date
	Operations []string   // what the current version can be used for, as a new one could
	Expires    *time.Time // when the current version expires, if it does. A new one has no date
	version    string     // which version that is
	updated    time.Time
}

// Renewable says what a new version of a key would be like: of the kind and
// the size or curve of the current version, and for the same operations. It
// has an error if the key is not there, if it belongs to a certificate, whose
// versions Azure makes, and if it is of a kind that Strongroom does not make.
// So it has if a new version would not be like the current one. What
// Strongroom makes is switched on and valid at once, and cannot be exported.
// It names its operations, because nobody knows which ones Azure gives a key
// that names none. It is the look before the question about a new version,
// which the window does not give up on, so it has two minutes, as the look
// after the yes has.
func (c *Client) Renewable(ctx context.Context, vault, name string) (Renewable, error) {
	looking, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	like, _, err := c.current(looking, vault, name)
	return like, late(looking, err)
}

// current reads what a new version of a key takes over from the current one,
// which also has its tags. Its errors are those of Renewable.
func (c *Client) current(ctx context.Context, vault, name string) (Renewable, map[string]*string, error) {
	v, err := c.open(vault)
	if err != nil {
		return Renewable{}, nil, err
	}
	if err := CheckItem(name, ""); err != nil {
		return Renewable{}, nil, err
	}
	got, err := v.keys.GetKey(ctx, name, "", nil)
	if err != nil {
		return Renewable{}, nil, err
	}
	k, a := value(got.Key), value(got.Attributes)
	now := Renewable{Like: KeySpec{Name: name, Kind: string(value(k.Kty))}}
	switch now.Like.Kind {
	case "RSA":
		now.Like.Size = new(big.Int).SetBytes(k.N).BitLen()
	case "EC":
		now.Like.Curve = string(value(k.Crv))
	}
	for _, op := range k.KeyOps {
		now.Operations = append(now.Operations, string(value(op)))
	}
	now.Expires, now.version, now.updated = utc(a.Expires), newItem(Key, (*string)(k.KID), nil).Version, value(a.Updated)
	unlike := ""
	switch {
	case value(got.Managed):
		return Renewable{}, nil, fmt.Errorf("%s belongs to a certificate, and Azure makes its versions", name)
	case CheckKey(now.Like) != nil:
		return Renewable{}, nil, fmt.Errorf("%s is a key of a kind that Strongroom does not make, such as one in an HSM, so it gets no new version here", name)
	// Azure says which version it is. Without that, nobody could tell later
	// whether the key is still the one that the user was asked about.
	case now.version == "":
		return Renewable{}, nil, &finding{Intercepted, "what came back for " + name + " is not a key as Azure sends it"}
	case !value(a.Enabled):
		unlike = "is switched off"
	case a.NotBefore != nil && a.NotBefore.After(time.Now()):
		unlike = "is not valid yet"
	case got.ReleasePolicy != nil: // such a key can be exported as well
		unlike = "has a release policy"
	case value(a.Exportable):
		unlike = "can be exported"
	case len(now.Operations) == 0:
		unlike = "can be used for nothing"
	}
	if unlike != "" {
		return Renewable{}, nil, fmt.Errorf("the current version of %s %s, and Strongroom cannot make a version like that", name, unlike)
	}
	return now, got.Tags, nil
}

// NewKeyVersion gives a key a new version, which becomes the current one: a
// key of the kind and the size or curve of the current version, for the same
// operations and with its tags, as a new version of a secret takes over the
// tags that nobody has touched. Dates belong to a version, so it has none. It
// is made as a new key is, under the name that is taken, and the versions
// before it stay. Nothing is sent unless the key is still as in seen, which
// the user was asked about: the same version is the current one, and Azure
// says that nothing about it has changed since. That look has an end, as the
// one before a new key has: after it nothing is sent. Its errors before that
// are those of Renewable.
func (c *Client) NewKeyVersion(ctx context.Context, vault, name string, seen Renewable) (Item, error) {
	looking, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	now, tags, err := c.current(looking, vault, name)
	switch {
	case err != nil:
		return Item{}, late(looking, err)
	case now.Like != seen.Like || now.version != seen.version || !now.updated.Equal(seen.updated) || !slices.Equal(now.Operations, seen.Operations):
		return Item{}, fmt.Errorf("%s has changed meanwhile, so it got no new version. Look at it once more", name)
	}
	return c.makeKey(ctx, vault, name, parameters(now.Like, now.Operations, tags))
}

// makeKey sends the making of a key, once: a new key, or a new version of the
// one that has the name.
func (c *Client) makeKey(ctx context.Context, vault, name string, p azkeys.CreateKeyParameters) (Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	if err := CheckItem(name, ""); err != nil {
		return Item{}, err
	}
	change, cancel := context.WithTimeout(once(ctx), patience)
	defer cancel()
	made, err := v.keys.CreateKey(change, name, p, nil)
	if err != nil {
		return Item{}, unsure(change, err)
	}
	kid := value(made.Key).KID
	if err := about(vault, Key, name, string(value(kid))); err != nil {
		return Item{}, err
	}
	return keyItem(&azkeys.KeyProperties{KID: kid, Attributes: made.Attributes, Tags: made.Tags, Managed: made.Managed}), nil
}

// about is for the ID in Azure's yes to a change of a secret, a key or a
// certificate. It names a thing of that kind in the vault, by the name that
// the change was for, whatever its capitals. A yes with another ID is a yes to something that
// nobody has asked for, and one without an ID is as named says. The change may
// have been made or not.
func about(vault string, kind Kind, name, id string) error {
	if err := named(id); err != nil {
		return err
	}
	at, _ := vaultURL(vault)
	if u, err := url.Parse(id); err == nil && strings.EqualFold(u.Scheme+"://"+u.Hostname(), at) {
		if parts := strings.Split(u.Path, "/"); len(parts) > 2 && parts[1] == string(kind)+"s" && strings.EqualFold(parts[2], name) {
			return nil
		}
	}
	return &finding{Unsure, "the answer was a yes that is not about " + name}
}

// Removable is a Deletable key or certificate, and which one it is: the one
// that has this newest version. Another one by its name, made after it was
// deleted and purged, has other versions.
type Removable struct {
	Deletable
	// Purgeable says that the vault has no purge protection: somebody with the
	// right can remove the thing for good before its days are over.
	Purgeable bool
	newest    string
}

// DeletableKey has an error if the key is not there, or if Strongroom does not
// delete it: the key of a certificate, which goes with that and is a
// NotChanged, and what could not come back.
func (c *Client) DeletableKey(ctx context.Context, vault, name string) (Removable, error) {
	versions, err := c.deletable(ctx, vault, Key, name)
	if err != nil {
		return Removable{}, err
	}
	return Removable{Deletable{len(versions), versions[0].recovery.Days}, versions[0].purgeable, versions[0].Version}, nil
}

// DeletableCertificate has an error if the certificate is not there, or if it
// could not come back. The list of its versions says how many there are. In
// Microsoft's example of that list no version says whether Azure would keep
// it, as those of a secret and of a key do, so that is read of the certificate
// itself, which has two minutes of its own.
func (c *Client) DeletableCertificate(ctx context.Context, vault, name string) (Removable, error) {
	versions, err := c.allVersions(ctx, vault, Certificate, name)
	switch {
	case err != nil:
		return Removable{}, err
	case len(versions) == 0:
		return Removable{}, gone(vault, name)
	}
	v, err := c.open(vault)
	if err != nil {
		return Removable{}, err
	}
	looking, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	got, err := v.certificates.GetCertificate(looking, name, "", nil)
	if err != nil {
		return Removable{}, late(looking, err)
	}
	a := value(got.Attributes)
	kept := recovery(a.RecoveryLevel, a.RecoverableDays)
	if !kept.Possible {
		return Removable{}, lost(vault, name)
	}
	return Removable{Deletable{len(versions), kept.Days}, !protected(a.RecoveryLevel), versions[0].Version}, nil
}

// DeleteKey deletes a key with all its versions, if it can come back and is
// still as the user has seen it.
func (c *Client) DeleteKey(ctx context.Context, vault, name string, seen Removable) error {
	return c.delete(ctx, vault, Key, name, seen)
}

// DeleteCertificate deletes a certificate with all its versions in the same
// way. Azure deletes its key and its secret with it.
func (c *Client) DeleteCertificate(ctx context.Context, vault, name string, seen Removable) error {
	return c.delete(ctx, vault, Certificate, name, seen)
}

// delete sends the deletion of a key or of a certificate, once, and waits until
// Azure has finished it, as Settled does for secrets: until the thing is among
// the deleted ones, or the look at them gets an answer that will stay the same.
// The look before it has an end: after that nothing is sent. So has the
// deletion, as the making of a key has: its answer can begin and never end,
// and then nobody knows whether Azure has made it.
func (c *Client) delete(ctx context.Context, vault string, kind Kind, name string, seen Removable) error {
	look := c.DeletableKey
	if kind == Certificate {
		look = c.DeletableCertificate
	}
	if now, err := look(ctx, vault, name); err != nil {
		return err
	} else if now != seen {
		return fmt.Errorf("%s has changed meanwhile, so it was not deleted. Look at it once more", name)
	}
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change, cancel := context.WithTimeout(once(ctx), patience)
	defer cancel()
	var id string
	if kind == Certificate {
		was, e := v.certificates.DeleteCertificate(change, name, nil)
		id, err = string(value(was.ID)), e
	} else {
		was, e := v.keys.DeleteKey(change, name, nil)
		id, err = string(value(value(was.Key).KID)), e
	}
	if err != nil {
		return unsure(change, err)
	}
	if err := about(vault, kind, name, id); err != nil {
		return err
	}
	waiting, stop := context.WithTimeout(ctx, patience)
	defer stop()
	settle(waiting, func() bool {
		if kind == Certificate {
			_, err = v.certificates.GetDeletedCertificate(waiting, name, nil)
		} else {
			_, err = v.keys.GetDeletedKey(waiting, name, nil)
		}
		p := Explain(err)
		return p == nil || p.Reason != NotFound && !busy(err)
	})
	return nil
}
