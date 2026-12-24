package azure

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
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
func recovery(level *string, days *int32) Recovery {
	if !strings.HasPrefix(strings.TrimPrefix(value(level), "Customized"), "Recoverable") {
		return Recovery{}
	}
	return Recovery{true, int(value(days))}
}

// Recovery is what a list says of a secret or of a key. Strongroom reads it of
// no certificate there.
func (i Item) Recovery() Recovery { return i.recovery }

// Deletable is what would go with a secret, a key or a certificate, and how
// long it could come back.
type Deletable struct {
	Versions int
	Days     int // 0 if Azure does not say
}

// NotChanged is the error for a secret or a key that is there and stays as it
// is. Nothing was sent for it. Managed says that it belongs to a certificate,
// Already that it is as it was to become, Meanwhile that it is not as the list
// had it that the user was asked about, and Tied that nobody can tell which
// of its versions is the current one.
type NotChanged struct {
	Err                               error
	Managed, Already, Meanwhile, Tied bool
}

func (e *NotChanged) Error() string { return e.Err.Error() }
func (e *NotChanged) Unwrap() error { return e.Err }

// unlike is for one of several secrets that a list of the vault has had, and
// its newest version as it is just before its change. It has an error if the
// two differ: somebody has saved another version since, changed this one, or
// made another secret by that name, and nobody has said yes to that.
//
// Azure's list of a vault has the dates and the switch of the newest version
// of each secret. If it had those of another one, every secret would stay as
// it is, and none would be changed that nobody was asked about.
func unlike(listed, now Item) error {
	if now.Created.Equal(listed.Created) && now.Updated.Equal(listed.Updated) && now.Enabled == listed.Enabled {
		return nil
	}
	return &NotChanged{Err: fmt.Errorf("%s has changed meanwhile, so it was left as it is", listed.Name), Meanwhile: true}
}

// Deletable has an error if the secret is not there, or if Strongroom does not
// delete it: what belongs to a certificate, which is a NotChanged, and what
// could not come back.
func (c *Client) Deletable(ctx context.Context, vault, name string) (Deletable, error) {
	versions, err := c.deletable(ctx, vault, Secret, name)
	if err != nil {
		return Deletable{}, err
	}
	return Deletable{len(versions), versions[0].recovery.Days}, nil
}

// deletable lists the versions of a secret or a key that Strongroom would
// delete, the newest first. Its errors are those of Deletable. It is the look
// before a deletion, for the question and after the yes.
func (c *Client) deletable(ctx context.Context, vault string, kind Kind, name string) ([]Item, error) {
	versions, err := c.allVersions(ctx, vault, kind, name)
	switch {
	case err != nil:
		return nil, err
	case len(versions) == 0:
		return nil, gone(vault, name)
	case managed(versions):
		return nil, &NotChanged{Err: fmt.Errorf("%s belongs to a certificate, and goes when that is deleted", name), Managed: true}
	case !versions[0].recovery.Possible:
		return nil, lost(vault, name)
	}
	return versions, nil
}

// managed tells whether a secret or a key with these versions, the newest
// first, belongs to a certificate. Its newest version says so. Azure only
// tells the second in which a version was made, and lists those from the same
// one in an order of its own, so any of the newest can be the current one. So
// can a version that does not say when it was made. If one of them belongs to
// a certificate, the thing is taken for a certificate's.
func managed(versions []Item) bool {
	return slices.ContainsFunc(versions, func(v Item) bool {
		return v.Managed && (v.Created.IsZero() || v.Created.Equal(versions[0].Created))
	})
}

// lost is the error for what Azure would not keep once it is deleted.
func lost(vault, name string) error {
	return fmt.Errorf("%s does not keep what is deleted, so %s would be gone for good. Strongroom only deletes what can be brought back. Somebody who manages the vault can switch on soft delete", vault, name)
}

// DeleteSecret deletes a secret with all its versions, if it can come back and
// is still as the user has seen it. Each page of the look at it has two
// minutes and its deletion has two, as with DeleteListed.
func (c *Client) DeleteSecret(ctx context.Context, vault, name string, seen Deletable) error {
	if now, err := c.Deletable(ctx, vault, name); err != nil {
		return err
	} else if now != seen {
		return fmt.Errorf("%s has changed meanwhile, so it was not deleted. Look at it once more", name)
	}
	if err := c.remove(ctx, vault, name); err != nil {
		return err
	}
	c.Settled(ctx, vault, []string{name}, func() bool { return true })
	return nil
}

// DeleteListed deletes a secret with all its versions, if it can come back as
// it is now. It is for one of several secrets that a list of the vault has
// had, and that the user was asked about as they were in listed. One that has
// changed since stays, which is a NotChanged. If its newest versions are from
// the same second, it has not changed if one of them is as in listed. Nobody
// can give up on one of them, so each page of the look at it has two minutes,
// as allVersions says, and its deletion has two, as the saving of a secret has.
// It does not wait until Azure has finished: Settled does that for all of them
// at once.
func (c *Client) DeleteListed(ctx context.Context, vault string, listed Item) error {
	versions, err := c.deletable(ctx, vault, Secret, listed.Name)
	if err != nil {
		return err
	}
	// As for older: Azure lists versions from the same second in an order of
	// its own, so the list can have had any of the newest. A deletion takes
	// them all, whichever is the current one.
	asListed := func(now Item) bool { return now.Created.Equal(versions[0].Created) && unlike(listed, now) == nil }
	if !slices.ContainsFunc(versions, asListed) {
		return unlike(listed, versions[0])
	}
	return c.remove(ctx, vault, listed.Name)
}

// remove sends a deletion, once. Azure's yes to it names the secret that it
// has deleted, as about says. It has two minutes, as a secret that is saved
// has: its answer can begin and never end, and then nobody knows whether
// Azure has made it.
func (c *Client) remove(ctx context.Context, vault, name string) error {
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	deleted, err := v.secrets.DeleteSecret(change, name, nil)
	if err != nil {
		return unsure(change, err)
	}
	return about(vault, Secret, name, string(value(deleted.ID)))
}

// Settled waits until Azure has finished deleting these secrets, but not
// forever, and for all of them no longer than for one. Until then its lists
// show what was before, as if nothing had worked. An Azure that is busy is
// asked again, as one that has not finished is. Before each look it asks
// wanted whether to go on: a long run can be stopped, or left behind.
func (c *Client) Settled(ctx context.Context, vault string, names []string, wanted func() bool) {
	v, err := c.open(vault)
	if err != nil || slices.ContainsFunc(names, func(name string) bool { return CheckItem(name, "") != nil }) {
		return
	}
	ctx, cancel := c.settling(ctx)
	defer cancel()
	settle(ctx, func() bool {
		for len(names) > 0 {
			if !wanted() {
				return true
			}
			_, err := v.secrets.GetDeletedSecret(ctx, names[0], nil)
			switch p := Explain(err); {
			case p == nil:
				names = names[1:]
			case p.Reason == NotFound, busy(err):
				return false // not yet, or Azure does not say now
			default:
				return true // any other answer will stay the same
			}
		}
		return true
	})
}

// settle waits until Azure has finished what it has said yes to, but not
// forever. Until then its lists show what was before, as if nothing had worked.
// Its context is from settling, so it waits no longer than two minutes, and
// not for a session that is over.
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

// DeletedItem is a secret, key or certificate that can still be brought back.
type DeletedItem struct {
	Name    string     `json:"name"`
	Deleted time.Time  `json:"deleted"`
	Until   *time.Time `json:"until"` // when it will be gone for good
	// Protected says that the vault has purge protection: nobody can remove the
	// item for good before Until.
	Protected bool `json:"protected"`
}

// protected tells whether Azure says that nobody can purge what is deleted.
// Only a level with "Purgeable" in it lets somebody do that. Without a level,
// nobody knows.
func protected(level *string) bool {
	return level != nil && !strings.Contains(*level, "Purgeable")
}

// deletedItem says of what belonged to a certificate that it is managed. That
// only comes back with the certificate.
func deletedItem(id *string, managed *bool, deleted, until *time.Time, level *string) (DeletedItem, bool) {
	return DeletedItem{newItem("", id, nil).Name, value(deleted), until, protected(level)}, value(managed)
}

func deletedSecret(p *azsecrets.DeletedSecretProperties) (DeletedItem, bool) {
	return deletedItem((*string)(p.ID), p.Managed, p.DeletedDate, p.ScheduledPurgeDate, value(p.Attributes).RecoveryLevel)
}

func deletedKey(p *azkeys.DeletedKeyProperties) (DeletedItem, bool) {
	return deletedItem((*string)(p.KID), p.Managed, p.DeletedDate, p.ScheduledPurgeDate, value(p.Attributes).RecoveryLevel)
}

func deletedCertificate(p *azcertificates.DeletedCertificateProperties) (DeletedItem, bool) {
	return deletedItem((*string)(p.ID), nil, p.DeletedDate, p.ScheduledPurgeDate, value(p.Attributes).RecoveryLevel)
}

// Azure sends 25 deleted things to a page, as it does with secrets, so this
// many pages are a million of them, which no vault keeps. The number only
// keeps a list that goes on and on from keeping whoever reads it, and a
// change that waits for it.
const maxDeletedPages = 40000

// noEnd is the error of a list of deleted things that went on after the last
// page that it may have.
type noEnd struct{ said string }

func (e *noEnd) Error() string { return e.said }

// Endless tells whether an error is that a list of deleted things did not
// end. Whoever goes on without a list that a vault does not have can tell
// that from a vault whose list goes on and on, as from one that says nothing.
func Endless(err error) bool {
	var endless *noEnd
	return errors.As(err, &endless)
}

// deleted reads every page of what is deleted. With a context from ForChange
// each page has two minutes. The list has maxDeletedPages pages at most: of
// names it in the error of one that goes on, as in "the deleted secrets of
// myvault". Azure's answer is a list, an empty one where
// nothing is deleted, and each entry says what it is about. The SDK also takes
// an answer without a list, and an entry that says nothing: unread tells that
// there was one, so that what came back does not say what is deleted. What
// belonged to a certificate is left out, which is no such entry.
func deleted[P, T any](ctx context.Context, path, of string, pages *runtime.Pager[P], items func(P) []*T, item func(*T) (DeletedItem, bool)) (all []DeletedItem, unread bool, err error) {
	all = []DeletedItem{}
	ctx = context.WithValue(ctx, pathKey{}, path)
	for n := 0; pages.More(); n++ {
		if n == maxDeletedPages {
			said := "the list of " + of + " did not end"
			if ctx.Value(forChangeKey{}) != nil {
				said += ", so nothing was changed"
			}
			return nil, false, &noEnd{said}
		}
		page, err := inTime(ctx, pages.NextPage)
		if err != nil {
			return nil, false, err
		}
		entries := items(page)
		unread = unread || entries == nil
		for _, t := range entries {
			if t == nil {
				unread = true
				continue
			}
			switch d, managed := item(t); {
			case d.Name == "":
				unread = true
			case !managed:
				all = append(all, d)
			}
		}
	}
	slices.SortStableFunc(all, func(a, b DeletedItem) int { return b.Deleted.Compare(a.Deleted) })
	return all, unread, nil
}

// DeletedItems lists what is deleted of one kind and can be brought back, the
// last one that was deleted first. With a context from ForChange the list is
// read for a change, and ends with the session, as inSession says.
func (c *Client) DeletedItems(ctx context.Context, vault string, kind Kind) ([]DeletedItem, error) {
	if ctx.Value(forChangeKey{}) != nil {
		var leave context.CancelFunc
		ctx, leave = c.inSession(ctx)
		defer leave()
	}
	all, _, err := c.deletedItems(ctx, vault, kind)
	return all, err
}

// deletedItems is DeletedItems for what goes by the things that the list does
// not have: unread tells that Azure's answer was not all a list as it sends
// one, as deleted says.
func (c *Client) deletedItems(ctx context.Context, vault string, kind Kind) (all []DeletedItem, unread bool, err error) {
	v, err := c.open(vault)
	if err != nil {
		return nil, false, err
	}
	path, of := "/deleted"+string(kind)+"s", "the deleted "+string(kind)+"s of "+vault
	switch kind {
	case Secret:
		return deleted(ctx, path, of, v.secrets.NewListDeletedSecretPropertiesPager(nil), func(p azsecrets.ListDeletedSecretPropertiesResponse) []*azsecrets.DeletedSecretProperties {
			return p.Value
		}, deletedSecret)
	case Key:
		return deleted(ctx, path, of, v.keys.NewListDeletedKeyPropertiesPager(nil), func(p azkeys.ListDeletedKeyPropertiesResponse) []*azkeys.DeletedKeyProperties { return p.Value }, deletedKey)
	case Certificate:
		return deleted(ctx, path, of, v.certificates.NewListDeletedCertificatePropertiesPager(nil), func(p azcertificates.ListDeletedCertificatePropertiesResponse) []*azcertificates.DeletedCertificateProperties {
			return p.Value
		}, deletedCertificate)
	}
	return nil, false, fmt.Errorf("unknown kind %q", kind)
}

// Deleted returns something that can be brought back, or an error if
// DeletedItems does not have it. It is the look before a bring-back or a
// purge. Nobody can give up on those, so each page of the list has two
// minutes, as everything has that is read before a change, and all its pages
// have ten together, as look says. An answer that is not all a list as Azure
// sends it does not tell what is deleted, so it is an error as well, and not
// a thing that is not there.
func (c *Client) Deleted(ctx context.Context, vault string, kind Kind, name string) (DeletedItem, error) {
	if err := CheckItem(name, ""); err != nil {
		return DeletedItem{}, err
	}
	looking, cancel := c.look(ctx)
	defer cancel()
	deleted, unread, err := c.deletedItems(looking, vault, kind)
	switch {
	case err != nil:
		return DeletedItem{}, err
	case unread:
		return DeletedItem{}, &finding{Intercepted, "what came back for the deleted " + string(kind) + "s of " + vault + " is not a list as Azure sends it, so nothing was changed"}
	}
	for _, d := range deleted {
		if strings.EqualFold(d.Name, name) {
			return d, nil
		}
	}
	return DeletedItem{}, &finding{NotFound, name + " is not among the deleted " + string(kind) + "s of " + vault + " that can be brought back"}
}

// Recover brings something that is deleted back with all its versions. A
// certificate brings its key and its secret with it. Nobody can give up on
// it, so it has two minutes, as a secret that is saved has, and the wait
// until the thing is there has two as well. Azure's yes names the thing that
// is back, as about says, and nobody waits for it after another answer.
func (c *Client) Recover(ctx context.Context, vault string, kind Kind, name string) error {
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	if err := CheckItem(name, ""); err != nil {
		return err
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	var id string
	switch kind {
	case Secret:
		back, e := v.secrets.RecoverDeletedSecret(change, name, nil)
		id, err = string(value(back.ID)), e
	case Key:
		back, e := v.keys.RecoverDeletedKey(change, name, nil)
		id, err = string(value(value(back.Key).KID)), e
	case Certificate:
		back, e := v.certificates.RecoverDeletedCertificate(change, name, nil)
		id, err = string(value(back.ID)), e
	default:
		return fmt.Errorf("unknown kind %q", kind)
	}
	if err != nil {
		return unsure(change, err)
	}
	if err := about(vault, kind, name, id); err != nil {
		return err
	}
	waiting, cancel := c.settling(ctx)
	defer cancel()
	settle(waiting, func() bool {
		versions, err := c.Versions(waiting, vault, kind, name)
		return err == nil && len(versions) > 0
	})
	return nil
}

// Purgeable returns something deleted that somebody can remove for good. It
// has an error if DeletedItems does not have it, if the vault keeps what is
// deleted until its day, or if Azure does not say when it was deleted: only
// that time tells it from another one of that name.
func (c *Client) Purgeable(ctx context.Context, vault string, kind Kind, name string) (DeletedItem, error) {
	d, err := c.Deleted(ctx, vault, kind, name)
	switch {
	case err != nil:
	case d.Protected:
		err = fmt.Errorf("%s has purge protection, so nobody can purge what is deleted there. Azure removes %s for good when its time is up", vault, name)
	case d.Deleted.IsZero():
		err = fmt.Errorf("Azure does not say when %s was deleted, so it cannot be told from another of that name, and it was not purged", name)
	}
	return d, err
}

// Purge removes something deleted for good, with all its versions, if it is
// still the one that the user has seen: Strongroom cannot bring it back. A
// certificate takes its key and its secret along. Nobody can give up on it,
// so the look at the thing has two minutes for each page of its list, the
// purge has two, and so have the looks whether it is gone.
func (c *Client) Purge(ctx context.Context, vault string, kind Kind, name string, seen DeletedItem) error {
	if now, err := c.Purgeable(ctx, vault, kind, name); err != nil {
		return err
	} else if !now.Deleted.Equal(seen.Deleted) {
		return fmt.Errorf("%s has changed meanwhile, so it was not purged. Look at it once more", name)
	}
	v, err := c.open(vault)
	if err != nil {
		return err
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	switch kind {
	case Secret:
		_, err = v.secrets.PurgeDeletedSecret(change, name, nil)
	case Key:
		_, err = v.keys.PurgeDeletedKey(change, name, nil)
	case Certificate:
		_, err = v.certificates.PurgeDeletedCertificate(change, name, nil)
	}
	if err != nil {
		return unsure(change, err)
	}
	// Azure's yes to this has no words, so it cannot say what it is about, and
	// anything could pass for it. Only the list that the user has read tells
	// whether the item is gone. A look that fails says nothing about it, and
	// neither does an answer that is not all a list as Azure sends it.
	looking, cancel := c.settling(ctx)
	defer cancel()
	listed, there := false, true
	settle(looking, func() bool {
		now, unread, err := c.deletedItems(looking, vault, kind)
		if err != nil || unread {
			return false
		}
		listed = true
		there = slices.ContainsFunc(now, func(d DeletedItem) bool {
			return strings.EqualFold(d.Name, name) && d.Deleted.Equal(seen.Deleted)
		})
		return !there
	})
	switch {
	case !listed:
		return &finding{Unsure, "Azure said yes to the purge, but did not say whether " + name + " is gone. Look at the deleted items once more"}
	case there:
		return &finding{Unsure, "Azure said yes, but " + name + " is still among the deleted " + string(kind) + "s of " + vault}
	}
	return nil
}
