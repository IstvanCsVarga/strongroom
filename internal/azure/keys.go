package azure

import (
	"context"
	"fmt"
)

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
