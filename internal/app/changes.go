package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/store"
)

// Question is put to the user in a dialog of the system, out of the page's
// reach. Nothing changes in Azure without a yes.
type Question struct {
	Title  string
	Text   string
	Action string // on the button that means yes
}

// errAsking and errAsked are why Strongroom opens no dialog at this moment.
// Nobody was asked then.
var (
	errAsking = errors.New("there is another question to answer first")
	errAsked  = errors.New("Strongroom has asked for a file a moment ago. Try again in a second")
)

// alone makes sure that only one dialog is open at a time.
func (s *Service) alone(show func() error) error {
	if !s.asking.TryLock() {
		return errAsking
	}
	defer s.asking.Unlock()
	return show()
}

// between is how long after a dialog for a file has closed the next one can
// open. The tests choose files faster than anybody does.
var between = time.Second

// over tells whether nobody is to be asked for a file for a call of the
// session c any more: the call was given up, or the session is over. It is
// as with a question in confirmed.
func (s *Service) over(ctx context.Context, c *connection) bool {
	now, _ := s.current()
	return ctx.Err() != nil || now != c
}

// openPath lets the user choose a file to read, as Options.OpenPath does. The
// window can ask for that as often as it likes, and a dialog that comes back
// the moment it is closed keeps the user from everything else. So the next
// one opens a second after the last one has closed, and not before.
//
// No dialog opens for what is over. A file that is chosen for it counts for
// nothing: there is no path then, so that nobody reads the file.
func (s *Service) openPath(ctx context.Context, c *connection, title string, ext ...string) (path string, err error) {
	if s.over(ctx, c) {
		return "", nil
	}
	err = s.alone(func() error {
		if time.Since(s.chosen) < between {
			return errAsked
		}
		defer func() { s.chosen = time.Now() }()
		path, err = s.o.OpenPath(title, ext...)
		return err
	})
	if s.over(ctx, c) {
		path = ""
	}
	return path, err
}

// confirmed asks the user. A yes only counts if the page still waits for it and
// nobody has signed out meanwhile. A call that is over already asks nothing,
// and neither does one of a session that is over: no yes to it would count.
func (s *Service) confirmed(ctx context.Context, c *connection, q Question) (yes bool, err error) {
	if now, _ := s.current(); s.o.Confirm == nil || ctx.Err() != nil || now != c {
		return false, nil
	}
	err = s.alone(func() error { yes = s.o.Confirm(q); return nil })
	now, _ := s.current()
	return yes && ctx.Err() == nil && now == c, err
}

// AllowVault tells whether the window may open a vault. It may if Azure lists
// the vault. If not, the user has to say so once.
func (s *Service) AllowVault(ctx context.Context, vault string) (bool, error) {
	c, err := s.current()
	if err != nil {
		return false, err
	}
	if err := azure.CheckVault(vault); err != nil {
		return false, s.fail(c, err)
	}
	// The window does not give up on this, as on many a change. So it waits
	// as a change does, but not two minutes in all: two at most for a read
	// of Azure's list that is on its way, and two for the read that can
	// answer it, see until. So what the window has called before does not
	// leave the answer too little time.
	listed, err := s.allowed(azure.ForChange(ctx), c, vault)
	if listed {
		return true, nil
	}
	q := Question{"Open " + vault + "?", "Azure does not list this vault among yours.", "Open"}
	if err != nil {
		q.Text = "Azure did not send the list of your vaults, so Strongroom cannot tell whether this is one of them."
	}
	q.Text += " Open it only if you know it: whoever runs a vault can see who asks it for what."
	yes, err := s.confirmed(ctx, c, q)
	if !yes || err != nil {
		return false, s.fail(c, err)
	}
	return true, s.fail(c, s.o.Store.Update(func(v *store.Settings) { v.Opened = append(v.Opened, strings.ToLower(vault)) }))
}

// allowed has an error if it could not find out.
func (s *Service) allowed(ctx context.Context, c *connection, vault string) (bool, error) {
	if slices.ContainsFunc(s.o.Store.Get().Opened, func(opened string) bool { return strings.EqualFold(opened, vault) }) {
		return true, nil
	}
	return c.lists(ctx, vault)
}

// with returns the session for something that contacts a vault, if the window
// may do that. The vault's log tells its owner the names of what was asked for,
// so a script could otherwise send a secret to a vault of its own.
//
// Whether the window may can take Azure's list of vaults, if the session has
// none yet. The window does not give up on every change. So what changes
// something asks with a context from azure.ForChange: it waits two minutes at
// most for that list, and hears then that it was not sent.
func (s *Service) with(ctx context.Context, vault string) (*connection, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	if err := s.may(ctx, c, vault); err != nil {
		return nil, err
	}
	return c, nil
}

// may is the rest of with, for whoever has the session already. What changes
// something has two minutes for all that it waits for here, and not two for
// each read that it waits for, as the question in AllowVault has.
func (s *Service) may(ctx context.Context, c *connection, vault string) error {
	if err := azure.CheckVault(vault); err != nil {
		return s.fail(c, err)
	}
	var ok bool
	err := azure.Wait(ctx, func(ctx context.Context) (err error) {
		ok, err = s.allowed(ctx, c, vault)
		return err
	})
	if !ok && err == nil {
		err = fmt.Errorf("you have not opened %s yet", vault)
	}
	return s.fail(c, err)
}

// withListed is for changes to the vault itself, which need to know where it
// is. Azure's list says that. Whoever has opened the vault before has got
// here without a list, and so has whoever asks about a vault that Azure has
// listed once: the session may have no list yet, or its latest one may lack
// the vault. Then the call waits as where says. That Azure does not list the
// vault is said only after a whole list without it that Azure was asked for
// after the call came, and where no list has come the call hears that.
func (s *Service) withListed(ctx context.Context, vault string) (*connection, azure.Vault, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, azure.Vault{}, err
	}
	var v azure.Vault
	var ok bool
	// The two minutes of a change are for all that it waits for here.
	err = azure.Wait(ctx, func(ctx context.Context) (err error) {
		v, ok, err = c.where(ctx, vault)
		return err
	})
	if err != nil {
		return nil, v, s.fail(c, err)
	}
	if !ok {
		return nil, v, s.fail(c, fmt.Errorf("Azure does not list %q among your vaults, so Strongroom cannot change it", vault))
	}
	return c, v, nil
}

// SaveSecret creates a secret if from is nil, and else adds a version to one, if
// the user says yes. It returns nil if not. A new version starts with the content
// type and the tags that the user saw, which are in from, but without dates.
func (s *Service) SaveSecret(ctx context.Context, vault, name, value string, from *azure.Properties, to azure.Properties) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	was := azure.Properties{Enabled: true}
	if from != nil {
		was.ContentType, was.Tags = from.ContentType, from.Tags
	}
	if err := cmp.Or(azure.CheckItem(name, ""), checkContentType(was, to)); err != nil {
		return nil, s.fail(c, err)
	}
	// A second one that is asked about while this one is on its way would
	// find the name free as well, or the secret as it was before this one.
	done, err := s.only(vault, azure.Secret, name, "saved")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer done()
	size := fmt.Sprintf("%d characters", utf8.RuneCountInString(value))
	if size == "1 characters" {
		size = "1 character"
	}
	q := Question{Title: "Create " + name + "?", Text: "In " + vault + ", with a value of " + size + ".", Action: "Create"}
	save := func() (azure.Item, error) { return c.azure.CreateSecret(ctx, vault, name, value, to) }
	if from != nil {
		// Nobody is asked about a version for the secret of a certificate.
		if err := c.azure.Changeable(ctx, vault, name); err != nil {
			return nil, s.fail(c, err)
		}
		q.Title, q.Action = "Save a new version of "+name+"?", "Save"
		q.Text += " Everything that reads this secret gets the new value."
		save = func() (azure.Item, error) { return c.azure.AddVersion(ctx, vault, name, value, was, to) }
	}
	if strings.HasSuffix(value, "\n") {
		q.Text += "\nThe value ends with a line break."
	}
	if more := describe(was, to); more != "" {
		q.Text += "\n" + more
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	i, err := save()
	if err != nil {
		return nil, s.fail(c, err)
	}
	// The window shows it before a list has had it.
	c.mu.Lock()
	c.learn(strings.ToLower(vault), i)
	c.mu.Unlock()
	return &i, nil
}

// SaveProperties changes what differs between from, which the user saw, and to.
// It returns nil if the user says no.
func (s *Service) SaveProperties(ctx context.Context, vault, name, version string, from, to azure.Properties) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	if err := azure.CheckItem(name, version); err != nil || version == "" {
		return nil, s.fail(c, errors.Join(err, errors.New("only a version of a secret can be changed")))
	}
	if err := checkContentType(from, to); err != nil {
		return nil, s.fail(c, err)
	}
	// Nor about a change to one of its versions, which a switch is as well.
	if err := c.azure.Changeable(ctx, vault, name); err != nil {
		return nil, s.fail(c, err)
	}
	q := Question{Title: "Change " + name + "?", Text: "In " + vault + ", version " + version + ".\n" + describe(from, to), Action: "Change"}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	i, err := c.azure.UpdateSecret(ctx, vault, name, version, from, to)
	if err != nil {
		return nil, s.fail(c, err)
	}
	return &i, nil
}

// MakeCurrent saves an older version of a secret once more, if the user says
// yes, so that everything gets its value again. It returns nil if not. Go reads
// the value and sends it on, and only after the yes: the window never gets it.
func (s *Service) MakeCurrent(ctx context.Context, vault, name, version string) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	seen, err := c.azure.Older(ctx, vault, name, version)
	if err != nil {
		return nil, s.fail(c, err)
	}
	old, current := seen.Old, seen.Current
	// Two versions can be from the same minute, so the question names the one.
	q := Question{
		Title: "Make an older version of " + name + " current?",
		Text: "In " + vault + ". Version " + old.Version + ", from " + old.Created.Local().Format(moment) + ", is saved once more, as the newest one. Everything that reads this secret gets its value again, in place of the one from " +
			current.Created.Local().Format(moment) + ". No version is deleted.",
		Action: "Make current",
	}
	// The copy has what the older version has, and that can differ from now.
	// About a date that is over, and about tags, there is more to say than
	// describe does.
	was, will := properties(current), properties(old)
	if old.Expires != nil && !old.Expires.After(time.Now()) {
		q.Text += "\nThat version expired on " + old.Expires.Local().Format(moment) + ", and the copy keeps that date."
		was.Expires = old.Expires
	}
	was.Tags = old.Tags
	if more := describe(was, will); more != "" {
		q.Text += "\n" + more
	}
	switch {
	case maps.Equal(current.Tags, old.Tags):
	case len(old.Tags) == 0:
		q.Text += "\nIt has no tags, like that version. Those of the current one are not copied."
	default:
		q.Text += "\nIt gets the tags of that version. Those that only the current one has are not copied."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	i, err := c.azure.MakeCurrent(ctx, vault, name, seen)
	if err != nil {
		return nil, s.fail(c, err)
	}
	return &i, nil
}

func properties(i azure.Item) azure.Properties {
	return azure.Properties{Enabled: i.Enabled, Expires: i.Expires, NotBefore: i.NotBefore, ContentType: i.ContentType, Tags: i.Tags}
}

// DeleteSecret deletes a secret with all its versions, if the user says yes and
// it can be brought back.
func (s *Service) DeleteSecret(ctx context.Context, vault, name string) (bool, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	what, err := c.azure.Deletable(ctx, vault, name)
	if err != nil {
		return false, s.fail(c, err)
	}
	q := Question{"Delete " + name + "?", "In " + vault + ", with its only version.", "Delete"}
	if what.Versions > 1 {
		q.Text = fmt.Sprintf("In %s, with all %d versions.", vault, what.Versions)
	}
	q.Text += " Everything that reads this secret stops working."
	if what.Days > 0 {
		q.Text += fmt.Sprintf("\nFor %d days it can be brought back.", what.Days)
	} else {
		q.Text += "\nFor some time it can be brought back."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := c.azure.DeleteSecret(ctx, vault, name, what); err != nil {
		return false, s.fail(c, err)
	}
	return true, nil
}

// DeletedSecrets lists the secrets that can be brought back.
func (s *Service) DeletedSecrets(ctx context.Context, vault string) ([]azure.DeletedItem, error) {
	return s.deleted(ctx, vault, azure.Secret)
}

// DeletedKeys lists the keys that can be brought back. Those of certificates
// are not among them: they come back with the certificate.
func (s *Service) DeletedKeys(ctx context.Context, vault string) ([]azure.DeletedItem, error) {
	return s.deleted(ctx, vault, azure.Key)
}

// DeletedCertificates lists the certificates that can be brought back.
func (s *Service) DeletedCertificates(ctx context.Context, vault string) ([]azure.DeletedItem, error) {
	return s.deleted(ctx, vault, azure.Certificate)
}

func (s *Service) deleted(ctx context.Context, vault string, kind azure.Kind) ([]azure.DeletedItem, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	deleted, err := c.azure.DeletedItems(ctx, vault, kind)
	return deleted, s.fail(c, err)
}

// RecoverSecret brings a deleted secret back, if the user says yes.
func (s *Service) RecoverSecret(ctx context.Context, vault, name string) (bool, error) {
	return s.recoverDeleted(ctx, vault, azure.Secret, name)
}

// RecoverKey brings a deleted key back, if the user says yes.
func (s *Service) RecoverKey(ctx context.Context, vault, name string) (bool, error) {
	return s.recoverDeleted(ctx, vault, azure.Key, name)
}

// RecoverCertificate brings a deleted certificate back with its key and its
// secret, if the user says yes.
func (s *Service) RecoverCertificate(ctx context.Context, vault, name string) (bool, error) {
	return s.recoverDeleted(ctx, vault, azure.Certificate, name)
}

// called is how a question names something deleted. A secret goes by its name
// alone, as it did when Strongroom knew no other kind.
func called(kind azure.Kind, name string) string {
	if kind == azure.Secret {
		return name
	}
	return "the " + string(kind) + " " + name
}

// only lets one purge or bring-back of a thing run at a time, one save of a
// secret, one making of a key, and one making or import of a certificate. A
// second one would ask about what the first is changing, and send it once
// more. The page keeps to that as well, but it is not trusted, and it forgets
// what is on its way when its vault is closed and opened again. Whoever signs
// in again or changes the tenant leaves the first one behind, which goes on,
// so this belongs to no session. doing is what happens to the thing, in the
// words of the refusal, such as purged or brought back. Whoever gets no error
// calls done when theirs has ended, whatever has come of it.
func (s *Service) only(vault string, kind azure.Kind, name, doing string) (done func(), err error) {
	key := strings.ToLower(vault + "/" + string(kind) + "/" + name) // as Azure reads names
	s.mu.Lock()
	defer s.mu.Unlock()
	if first, ok := s.onWay[key]; ok {
		return nil, fmt.Errorf("%s is being %s already. Wait for what Azure says about it", called(kind, name), first)
	}
	s.onWay[key] = doing
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.onWay, key)
	}, nil
}

func (s *Service) recoverDeleted(ctx context.Context, vault string, kind azure.Kind, name string) (bool, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	done, err := s.only(vault, kind, name, "brought back")
	if err != nil {
		return false, s.fail(c, err)
	}
	defer done()
	if _, err := c.azure.Deleted(ctx, vault, kind, name); err != nil {
		return false, s.fail(c, err)
	}
	q := Question{"Bring " + called(kind, name) + " back?", "To " + vault + ", with all its versions as they were", "Bring back"}
	switch kind {
	case azure.Secret:
		q.Text += ". Everything that may read this secret can do so again."
	case azure.Key:
		q.Text += ". Everything that may use this key can do so again."
	case azure.Certificate:
		q.Text += ", and with its key and its secret. Everything that may use them can do so again."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := c.azure.Recover(ctx, vault, kind, name); err != nil {
		return false, s.fail(c, err)
	}
	return true, nil
}

// PurgeSecret removes a deleted secret for good, if the user says yes and the
// vault lets anybody do that. Strongroom cannot bring it back: only a backup
// of it could, if somebody has made one.
func (s *Service) PurgeSecret(ctx context.Context, vault, name string) (bool, error) {
	return s.purge(ctx, vault, azure.Secret, name)
}

// PurgeKey removes a deleted key for good in the same way.
func (s *Service) PurgeKey(ctx context.Context, vault, name string) (bool, error) {
	return s.purge(ctx, vault, azure.Key, name)
}

// PurgeCertificate removes a deleted certificate for good in the same way, and
// with it its key and its secret.
func (s *Service) PurgeCertificate(ctx context.Context, vault, name string) (bool, error) {
	return s.purge(ctx, vault, azure.Certificate, name)
}

func (s *Service) purge(ctx context.Context, vault string, kind azure.Kind, name string) (bool, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	done, err := s.only(vault, kind, name, "purged")
	if err != nil {
		return false, s.fail(c, err)
	}
	defer done()
	seen, err := c.azure.Purgeable(ctx, vault, kind, name)
	if err != nil {
		return false, s.fail(c, err)
	}
	q := Question{
		Title:  "Purge " + called(kind, name) + "?",
		Text:   "In " + vault + ", where it was deleted on " + seen.Deleted.Local().Format(moment) + ".\nStrongroom cannot undo this. ",
		Action: "Purge",
	}
	switch kind {
	case azure.Secret:
		q.Text += "The secret is gone for good with all its versions, and only a backup of it, if somebody has made one, brings it back."
	case azure.Key:
		q.Text += "The key is gone for good with all its versions, and only a backup of it, if somebody has made one, brings it back. Without one, what was encrypted with it can never be read again."
	case azure.Certificate:
		q.Text += "The certificate is gone for good with all its versions, and so are its key and its secret. Only a backup of it, if somebody has made one, brings them back."
	}
	q.Text += " Its name is free again at once."
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := c.azure.Purge(ctx, vault, kind, name, seen); err != nil {
		return false, s.fail(c, err)
	}
	return true, nil
}

// checkContentType refuses a new content type that a question could not show as
// a whole. It is the only text in one that the window can choose freely.
func checkContentType(from, to azure.Properties) error {
	hidden := func(r rune) bool { return !unicode.IsPrint(r) }
	if from.ContentType != to.ContentType && (utf8.RuneCountInString(to.ContentType) > 255 || strings.ContainsFunc(to.ContentType, hidden)) {
		return errors.New("a content type can have up to 255 characters, and all of them have to be visible")
	}
	return nil
}

// moment is how a question writes a time.
const moment = "2 January 2006 at 15:04"

// describe says what differs between two sets of properties, for a question.
func describe(from, to azure.Properties) string {
	var lines []string
	say := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	if from.Enabled && !to.Enabled {
		say("It is switched off, so nothing can read it.")
	} else if to.Enabled && !from.Enabled {
		say("It is switched on.")
	}
	for _, d := range []struct {
		from, to    *time.Time
		set, remove string
	}{{from.NotBefore, to.NotBefore, "is valid from", "has a start date"}, {from.Expires, to.Expires, "expires on", "expires"}} {
		if d.to != nil && (d.from == nil || !d.from.Equal(*d.to)) {
			say("It %s %s.", d.set, d.to.Local().Format(moment))
		} else if d.to == nil && d.from != nil {
			say("It no longer %s.", d.remove)
		}
	}
	// A content type that the window has chosen is as long as checkContentType
	// lets it be. That of an older version is as long as Azure says, which
	// nobody has checked, so the question has an end here.
	if long := utf8.RuneCountInString(to.ContentType); from.ContentType != to.ContentType && long > 255 {
		say("Its content type is too long to show here: it has %d characters.", long)
	} else if from.ContentType != to.ContentType && to.ContentType != "" {
		say("Its content type is %q.", to.ContentType)
	} else if from.ContentType != to.ContentType {
		say("It no longer has a content type.")
	}
	// Without tags before, as with a new secret, none of them changes.
	if !maps.Equal(from.Tags, to.Tags) {
		if len(from.Tags) > 0 {
			say("Its tags change.")
		} else if len(to.Tags) == 1 {
			say("It gets 1 tag.")
		} else {
			say("It gets %d tags.", len(to.Tags))
		}
	}
	return strings.Join(lines, "\n")
}

// GrantAccess gives the user the roles for reading everything in a listed
// vault, if they say yes.
func (s *Service) GrantAccess(ctx context.Context, vault string) (bool, error) {
	c, v, err := s.withListed(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	who := c.session.Account
	if yes, err := s.confirmed(ctx, c, Question{
		Title:  "Give yourself access to " + v.Name + "?",
		Text:   who.Name + " gets the roles Key Vault Secrets User and Key Vault Reader on this vault. That is enough to read everything in it, and lasts until somebody takes the roles away.",
		Action: "Give access",
	}); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := c.azure.GrantReading(ctx, v, who); err != nil {
		return false, s.fail(c, err)
	}
	return true, nil
}

// AllowAddress lets the user's address through the firewall of a listed vault,
// if they say yes.
func (s *Service) AllowAddress(ctx context.Context, vault string) (bool, error) {
	c, v, err := s.withListed(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	// The vault itself says which address it sees. The page could name any.
	// The window does not give up on this, so that answer has two minutes, as
	// everything has that is read before a change.
	secrets, err := c.azure.List(v.Name, azure.Secret)
	if err == nil {
		_, err = secrets.Next(azure.ForChange(ctx))
	}
	p := azure.Explain(err)
	if p == nil {
		return true, nil // it lets the user in by now
	}
	if p.Reason != azure.Firewall {
		return false, s.fail(c, err)
	}
	if err := azure.CheckAddress(p.Address); err != nil {
		return false, s.fail(c, err)
	}
	if yes, err := s.confirmed(ctx, c, Question{
		Title:  "Let " + p.Address + " through the firewall of " + v.Name + "?",
		Text:   "Everyone who shares this address with you, for example in the same office, can then connect to the vault. They still have to sign in. The other rules stay as they are.",
		Action: "Add rule",
	}); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := c.azure.AllowAddress(ctx, v, p.Address); err != nil {
		told := s.explain(c, err, "")
		// A firewall goes to Azure as a whole, made from what it had a moment
		// before. So after no clear answer the window does not say that it is
		// safe to try again, as it does of a role: the address tells it that this
		// was a rule of a firewall.
		if told.Reason == azure.Unsure {
			told.Address, told.Public = p.Address, p.Public
		}
		return false, failure{told}
	}
	return true, nil
}

// Exported is a file the user has saved.
type Exported struct {
	File string `json:"file"` // without its folder
	// Seconds is how long the file's password stays on the clipboard: 0 means
	// for good, or that there is none.
	Seconds int `json:"seconds"`
}

// ExportKey saves the public part of a key. It returns nil if the user doesn't
// choose a place for it.
func (s *Service) ExportKey(ctx context.Context, vault, name, version string) (*Exported, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	info, err := c.azure.KeyDetails(ctx, vault, name, version)
	if err == nil && info.PublicKey == "" {
		err = fmt.Errorf("Strongroom cannot export a key of the kind %s", info.Type)
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	path, err := s.export(ctx, c, "Save the public key of "+name, name+".pem", []byte(info.PublicKey))
	if path == "" {
		return nil, s.fail(c, err)
	}
	return &Exported{File: filepath.Base(path)}, nil
}

// ExportCertificate saves a certificate, also with its private key. Such a file
// needs a password, which goes to the clipboard and never to the window. It
// returns nil if the user doesn't choose a place.
func (s *Service) ExportCertificate(ctx context.Context, vault, name, version string, private bool) (*Exported, error) {
	// The password takes its turn when the export is asked for, as a secret
	// does in Copy. Azure can take a while, and so can the user over where to
	// save the file. What is copied meanwhile is asked for later, and stays.
	// A file without a password copies nothing, and takes no turn.
	var this int64
	if private {
		if err := s.secretFile(); err != nil {
			return nil, err
		}
		this = s.copies.Add(1)
	}
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	if !private {
		info, err := c.azure.CertificateDetails(ctx, vault, name, version)
		if err != nil {
			return nil, s.fail(c, err)
		}
		path, err := s.export(ctx, c, "Save the certificate "+name, name+".crt", []byte(info.PEM))
		if path == "" {
			return nil, s.fail(c, err)
		}
		return &Exported{File: filepath.Base(path)}, nil
	}

	file, password, err := c.azure.PrivateCertificate(ctx, vault, name, version)
	if err != nil {
		return nil, s.fail(c, err)
	}
	path, err := s.export(ctx, c, "Save "+name+" with its private key", name+".pfx", file)
	if path == "" {
		return nil, s.fail(c, err)
	}
	seconds, err := s.toClipboard(c, this, password.Reveal(), true)
	if err != nil {
		_ = os.Remove(path) // nobody could ever open it
		return nil, s.fail(c, err)
	}
	c.keepPassword(password)
	return &Exported{filepath.Base(path), seconds}, nil
}

// CopyPassword puts the password of the certificate that was exported last on
// the clipboard once more.
func (s *Service) CopyPassword() (int, error) {
	c, err := s.current()
	if err != nil {
		return 0, err
	}
	password := c.lastPassword().Reveal()
	if password == "" {
		return 0, s.fail(c, errors.New("nothing has been exported with a password yet"))
	}
	seconds, err := s.toClipboard(c, s.copies.Add(1), password, true)
	return seconds, s.fail(c, err)
}

// secretFile refuses a file with a secret's value or a private key in it where
// the organization's rules forbid such files. What writes one asks this first:
// before it asks the user anything, and before it asks Azure for what would
// go into the file.
func (s *Service) secretFile() error {
	if s.o.Store.Rules().NoFiles {
		return s.fail(nil, errors.New("your organization does not allow files with secrets"))
	}
	return nil
}

// export writes a file to where the user wants it, readable only by them. The
// path is empty if they don't want it, or if it failed. Nobody is asked where
// to save a file for what is over, as in openPath, and nothing is written
// for it.
func (s *Service) export(ctx context.Context, c *connection, title, name string, content []byte) (path string, err error) {
	if s.o.SavePath == nil || s.over(ctx, c) {
		return "", nil
	}
	err = s.alone(func() error { path, err = s.o.SavePath(title, name); return err })
	if now, _ := s.current(); err != nil || path == "" || ctx.Err() != nil || now != c {
		return "", err
	}
	// Not by way of a temporary file: macOS lets the app write to the path that
	// was chosen, and not next to it.
	create := func() (*os.File, error) { return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) }
	f, err := create()
	if errors.Is(err, fs.ErrExist) {
		// The user wants it replaced. It may be open to others, or lead elsewhere.
		if err = os.Remove(path); err == nil {
			f, err = create()
		}
	}
	if err != nil {
		return "", err
	}
	_, err = f.Write(content)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(path)) // rather none than half of it
	}
	return path, nil
}
