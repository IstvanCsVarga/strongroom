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

// DeleteKey deletes a key with all its versions, if it can come back and is
// still as the user has seen it.
func (c *Client) DeleteKey(ctx context.Context, vault, name string, seen Deletable) error {
	if now, err := c.DeletableKey(ctx, vault, name); err != nil {
		return err
	} else if now != seen {
		return fmt.Errorf("%s has changed meanwhile, so it was not deleted. Look at it once more", name)
	}
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change := once(ctx)
	was, err := v.keys.DeleteKey(change, name, nil)
	if err != nil {
		return unsure(change, err)
	}
	if err := named(string(value(value(was.Key).KID))); err != nil {
		return err
	}
	finished(ctx, func(ctx context.Context) error {
		_, err := v.keys.GetDeletedKey(ctx, name, nil)
		return err
	})
	return nil
}

// finished waits until Azure has finished a deletion that it has said yes to,
// as Settled does for secrets: until look finds the thing among the deleted
// ones, or gets an answer that will stay the same.
func finished(ctx context.Context, look func(context.Context) error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	settle(ctx, func() bool {
		err := look(ctx)
		p := Explain(err)
		return p == nil || p.Reason != NotFound && !busy(err)
	})
}
