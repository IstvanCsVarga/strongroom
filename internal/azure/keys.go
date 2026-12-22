package azure

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
)

// KeySpec is a key as somebody wants it made. Strongroom makes the kinds that
// a vault keeps in software, and leaves the rest to Azure: what the key can be
// used for, and that it is switched on.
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
	return nil
}

// CreateKey makes a new key. If the name is taken, it changes nothing: Key
// Vault itself would add a version to the key that is there.
func (c *Client) CreateKey(ctx context.Context, vault string, spec KeySpec) (Item, error) {
	if err := CheckKey(spec); err != nil {
		return Item{}, err
	}
	versions, err := c.versions(vault, Key, spec.Name)
	if err != nil {
		return Item{}, err
	}
	reading, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for versions.More() {
		page, err := versions.Next(reading)
		if p := Explain(err); p != nil && p.Reason == NotFound {
			break
		}
		if err != nil {
			return Item{}, late(reading, err)
		}
		if len(page) > 0 && page[0].Managed {
			return Item{}, &finding{Exists, fmt.Sprintf("%s already has a key named %s, which belongs to a certificate", vault, spec.Name)}
		}
		if len(page) > 0 {
			return Item{}, &finding{Exists, fmt.Sprintf("%s already has a key named %s. Open that key to give it a new version", vault, spec.Name)}
		}
	}
	p := azkeys.CreateKeyParameters{Kty: new(azkeys.KeyType(spec.Kind))}
	if spec.Kind == "RSA" {
		p.KeySize = new(int32(spec.Size))
	} else {
		p.Curve = new(azkeys.CurveName(spec.Curve))
	}
	if spec.Expires != nil {
		p.KeyAttributes = &azkeys.KeyAttributes{Expires: spec.Expires}
	}
	return c.makeKey(ctx, vault, spec.Name, p)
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
	i := keyItem(&azkeys.KeyProperties{KID: value(made.Key).KID, Attributes: made.Attributes, Tags: made.Tags, Managed: made.Managed})
	return i, named(i.Name)
}

// DeletableKey has an error if the key is not there, or if Strongroom does not
// delete it: the key of a certificate, which goes with that and is a
// NotChanged, and what could not come back.
func (c *Client) DeletableKey(ctx context.Context, vault, name string) (Deletable, error) {
	versions, err := c.deletable(ctx, vault, Key, name)
	if err != nil {
		return Deletable{}, err
	}
	return Deletable{len(versions), versions[0].recovery.Days}, nil
}

// DeletableCertificate has an error if the certificate is not there, or if it
// could not come back. The list of its versions says how many there are. In
// Microsoft's example of that list no version says whether Azure would keep
// it, as those of a secret and of a key do, so that is read of the certificate
// itself.
func (c *Client) DeletableCertificate(ctx context.Context, vault, name string) (Deletable, error) {
	versions, err := c.Versions(ctx, vault, Certificate, name)
	switch {
	case err != nil:
		return Deletable{}, err
	case len(versions) == 0:
		return Deletable{}, gone(vault, name)
	}
	v, err := c.open(vault)
	if err != nil {
		return Deletable{}, err
	}
	got, err := v.certificates.GetCertificate(ctx, name, "", nil)
	if err != nil {
		return Deletable{}, err
	}
	a := value(got.Attributes)
	kept := recovery(a.RecoveryLevel, a.RecoverableDays)
	if !kept.Possible {
		return Deletable{}, lost(vault, name)
	}
	return Deletable{len(versions), kept.Days}, nil
}

// DeleteKey deletes a key with all its versions, if it can come back and is
// still as the user has seen it.
func (c *Client) DeleteKey(ctx context.Context, vault, name string, seen Deletable) error {
	return c.delete(ctx, vault, Key, name, seen)
}

// DeleteCertificate deletes a certificate with all its versions in the same
// way. Azure deletes its key and its secret with it.
func (c *Client) DeleteCertificate(ctx context.Context, vault, name string, seen Deletable) error {
	return c.delete(ctx, vault, Certificate, name, seen)
}

// delete sends the deletion of a key or of a certificate, once, and waits until
// Azure has finished it, as Settled does for secrets: until the thing is among
// the deleted ones, or the look at them gets an answer that will stay the same.
func (c *Client) delete(ctx context.Context, vault string, kind Kind, name string, seen Deletable) error {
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
	change := once(ctx)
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
	if err := named(id); err != nil {
		return err
	}
	waiting, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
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
