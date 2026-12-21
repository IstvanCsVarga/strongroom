package azure

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
)

// Recovery is whether Azure would keep a secret after it is deleted, and for how
// many days if it says so.
type Recovery struct {
	Possible bool
	Days     int
}

// recovery only counts a clear yes. Azure's levels are Purgeable for what would
// be gone at once, and several others that all begin like Recoverable.
func recovery(a *azsecrets.SecretAttributes) Recovery {
	level := strings.TrimPrefix(value(a.RecoveryLevel), "Customized")
	if !strings.HasPrefix(level, "Recoverable") {
		return Recovery{}
	}
	return Recovery{true, int(value(a.RecoverableDays))}
}

// Deletable is what would go with a secret, and how long it could come back.
type Deletable struct {
	Versions int
	Days     int // 0 if Azure does not say
}

// Deletable has an error if the secret is not there, or if Strongroom does not
// delete it: what belongs to a certificate, and what could not come back.
func (c *Client) Deletable(ctx context.Context, vault, name string) (Deletable, error) {
	versions, err := c.Versions(ctx, vault, Secret, name)
	switch {
	case err != nil:
		return Deletable{}, err
	case len(versions) == 0:
		return Deletable{}, gone(vault, name)
	case versions[0].Managed:
		return Deletable{}, fmt.Errorf("%s belongs to a certificate, and goes when that is deleted", name)
	case !versions[0].recovery.Possible:
		return Deletable{}, fmt.Errorf("%s does not keep what is deleted, so %s would be gone for good. Strongroom only deletes what can be brought back. Somebody who manages the vault can switch on soft delete", vault, name)
	}
	return Deletable{len(versions), versions[0].recovery.Days}, nil
}

// DeleteSecret deletes a secret with all its versions, if it can come back and
// is still as the user has seen it.
func (c *Client) DeleteSecret(ctx context.Context, vault, name string, seen Deletable) error {
	if now, err := c.Deletable(ctx, vault, name); err != nil {
		return err
	} else if now != seen {
		return fmt.Errorf("%s has changed meanwhile, so it was not deleted. Look at it once more", name)
	}
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change := once(ctx)
	deleted, err := v.secrets.DeleteSecret(change, name, nil)
	if err != nil {
		return unsure(change, err)
	}
	if err := named(string(value(deleted.ID))); err != nil {
		return err
	}
	settle(ctx, func() bool {
		_, err := v.secrets.GetDeletedSecret(ctx, name, nil)
		p := Explain(err)
		return p == nil || p.Reason != NotFound
	})
	return nil
}

// settle waits until Azure has finished what it has said yes to, but not
// forever. Until then its lists show what was before, as if nothing had worked.
func settle(ctx context.Context, finished func() bool) {
	for range 30 {
		if finished() {
			return
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// DeletedSecret can still be brought back.
type DeletedSecret struct {
	Name    string     `json:"name"`
	Deleted time.Time  `json:"deleted"`
	Until   *time.Time `json:"until"` // when it will be gone for good
	// Protected says that the vault has purge protection: nobody can remove the
	// secret for good before Until.
	Protected bool `json:"protected"`
}

// protected tells whether Azure says that nobody can purge what is deleted.
// Only a level with "Purgeable" in it lets somebody do that. Without a level,
// nobody knows.
func protected(level *string) bool {
	return level != nil && !strings.Contains(*level, "Purgeable")
}

// DeletedSecrets lists the secrets that can be brought back, the last one that
// was deleted first. What belonged to a certificate only comes back with that.
func (c *Client) DeletedSecrets(ctx context.Context, vault string) ([]DeletedSecret, error) {
	v, err := c.open(vault)
	if err != nil {
		return nil, err
	}
	deleted := []DeletedSecret{}
	ctx = context.WithValue(ctx, pathKey{}, "/deletedsecrets")
	for pages := v.secrets.NewListDeletedSecretPropertiesPager(nil); pages.More(); {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			if s == nil || value(s.Managed) {
				continue
			}
			if i := newItem(Secret, (*string)(s.ID), nil); i.Name != "" {
				deleted = append(deleted, DeletedSecret{i.Name, value(s.DeletedDate), s.ScheduledPurgeDate, protected(value(s.Attributes).RecoveryLevel)})
			}
		}
	}
	slices.SortStableFunc(deleted, func(a, b DeletedSecret) int { return b.Deleted.Compare(a.Deleted) })
	return deleted, nil
}

// Deleted returns a secret that can be brought back, or an error if DeletedSecrets
// does not have it.
func (c *Client) Deleted(ctx context.Context, vault, name string) (DeletedSecret, error) {
	if err := CheckItem(name, ""); err != nil {
		return DeletedSecret{}, err
	}
	deleted, err := c.DeletedSecrets(ctx, vault)
	if err != nil {
		return DeletedSecret{}, err
	}
	for _, d := range deleted {
		if strings.EqualFold(d.Name, name) {
			return d, nil
		}
	}
	return DeletedSecret{}, &finding{NotFound, name + " is not among the deleted secrets of " + vault + " that can be brought back"}
}

// RecoverSecret brings a deleted secret back with all its versions.
func (c *Client) RecoverSecret(ctx context.Context, vault, name string) error {
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	if err := CheckItem(name, ""); err != nil {
		return err
	}
	change := once(ctx)
	back, err := v.secrets.RecoverDeletedSecret(change, name, nil)
	if err != nil {
		return unsure(change, err)
	}
	if err := named(string(value(back.ID))); err != nil {
		return err
	}
	settle(ctx, func() bool {
		versions, err := c.Versions(ctx, vault, Secret, name)
		return err == nil && len(versions) > 0
	})
	return nil
}

// Purgeable returns a deleted secret that somebody can remove for good. It has
// an error if DeletedSecrets does not have it, or if the vault keeps what is
// deleted until its day.
func (c *Client) Purgeable(ctx context.Context, vault, name string) (DeletedSecret, error) {
	d, err := c.Deleted(ctx, vault, name)
	if err == nil && d.Protected {
		err = fmt.Errorf("%s has purge protection, so nobody can purge what is deleted there. Azure removes %s for good when its time is up", vault, name)
	}
	return d, err
}

// PurgeSecret removes a deleted secret for good, with all its versions, if it
// is still the one that the user has seen: nothing can bring it back.
func (c *Client) PurgeSecret(ctx context.Context, vault, name string, seen DeletedSecret) error {
	if now, err := c.Purgeable(ctx, vault, name); err != nil {
		return err
	} else if !now.Deleted.Equal(seen.Deleted) {
		return fmt.Errorf("%s has changed meanwhile, so it was not purged. Look at it once more", name)
	}
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change := once(ctx)
	if _, err := v.secrets.PurgeDeletedSecret(change, name, nil); err != nil {
		return unsure(change, err)
	}
	// Azure's yes to this has no words, so it cannot say what it is about, and
	// anything could pass for it. Whether the secret is still there tells.
	// Nobody waits because of an answer that will stay the same.
	there := true
	settle(ctx, func() bool {
		_, err := v.secrets.GetDeletedSecret(ctx, name, nil)
		there = err == nil
		return !there
	})
	if there {
		return &finding{Unsure, "Azure said yes, but " + name + " is still among the deleted secrets of " + vault}
	}
	return nil
}
