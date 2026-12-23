package azure

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
)

// Properties are what people can change about a secret without changing its
// value.
type Properties struct {
	Enabled     bool              `json:"enabled"`
	Expires     *time.Time        `json:"expires"`
	NotBefore   *time.Time        `json:"notBefore"`
	ContentType string            `json:"contentType"`
	Tags        map[string]string `json:"tags"`
}

// CreateSecret makes a new secret. If the name is taken, it changes nothing:
// Key Vault itself would add a version to the secret that is there. As for a
// new key, an answer about the versions of the name that has no list, or an
// entry that says nothing, does not tell that the name is free, so nothing is
// sent then. That list is read as look says: each page has two minutes, and
// all of them ten together.
func (c *Client) CreateSecret(ctx context.Context, vault, name, value string, p Properties) (Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	if err := CheckItem(name, ""); err != nil {
		return Item{}, err
	}
	unread := false
	versions := list("/secrets/"+name+"/versions", v.secrets.NewListSecretPropertiesVersionsPager(name, nil), func(p azsecrets.ListSecretPropertiesVersionsResponse) []Item {
		items := convert(p.Value, secretItem)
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
			return Item{}, &finding{Intercepted, "what came back for the versions of " + name + " is not a list as Azure sends it, so the secret was not made"}
		}
		if len(page) > 0 {
			return Item{}, &finding{Exists, fmt.Sprintf("%s already has a secret named %s", vault, name)}
		}
	}
	return c.set(ctx, vault, name, value, p, tags(nil, nil, p.Tags))
}

// AddVersion adds a version, which becomes the current one. It gets what to
// says, except where that is what the user saw in the version before, which is
// from: a content type or a tag that they have not touched is taken over as it
// is now, because others may have changed it meanwhile. Its errors before
// anything is sent are those of Changeable.
func (c *Client) AddVersion(ctx context.Context, vault, name, value string, from, to Properties) (Item, error) {
	now, err := c.changeable(ctx, vault, name)
	if err != nil {
		return Item{}, err
	}
	p := to
	if from.ContentType == to.ContentType {
		p.ContentType = now[0].ContentType
	}
	return c.set(ctx, vault, name, value, p, tags(now[0].Tags, from.Tags, to.Tags))
}

// Changeable has an error if the secret is not there, or if Strongroom gives
// it no version and changes none of its versions: what belongs to a
// certificate, whose versions Azure makes and looks after.
func (c *Client) Changeable(ctx context.Context, vault, name string) error {
	_, err := c.changeable(ctx, vault, name)
	return err
}

// changeable lists the versions of a secret that Strongroom would change, the
// newest first. Its errors are those of Changeable.
func (c *Client) changeable(ctx context.Context, vault, name string) ([]Item, error) {
	versions, err := c.allVersions(ctx, vault, Secret, name)
	switch {
	case err != nil:
		return nil, err
	case len(versions) == 0:
		return nil, gone(vault, name)
	case slices.ContainsFunc(versions, func(v Item) bool { return v.Managed }):
		return nil, fmt.Errorf("%s belongs to a certificate, and Strongroom leaves those as they are", name)
	}
	return versions, nil
}

// Restorable is an older version of a secret that can become the current one
// again, and the one that is current, as they were when somebody looked.
type Restorable struct {
	Old, Current Item
	versions     []string // the IDs of all that the secret had then, sorted
}

// Older finds a version of a secret that can become the current one again. It
// reads no value. It has an error for a version that no other one is newer
// than, for one that is disabled, because Azure does not give out its value,
// for what belongs to a certificate, and if only a value would tell which
// version is the current one.
func (c *Client) Older(ctx context.Context, vault, name, version string) (Restorable, error) {
	all, err := c.versionsFor(ctx, vault, name, version)
	if err != nil {
		return Restorable{}, err
	}
	return older(all, vault, name, version)
}

// versionsFor lists the versions of a secret, the newest first, for making
// version the current one.
func (c *Client) versionsFor(ctx context.Context, vault, name, version string) ([]Item, error) {
	if err := CheckItem(name, version); err != nil {
		return nil, err
	}
	if version == "" {
		return nil, errors.New("only a version of a secret can become the current one")
	}
	return c.allVersions(ctx, vault, Secret, name)
}

func older(all []Item, vault, name, version string) (Restorable, error) {
	i := slices.IndexFunc(all, func(v Item) bool { return v.Version == version })
	switch {
	case i < 0:
		return Restorable{}, gone(vault, name)
	// As before a deletion, see managed: any of the newest versions can be the
	// current one, and so can one that does not say when it was made.
	case managed(all) || all[i].Managed:
		return Restorable{}, fmt.Errorf("%s belongs to a certificate, and Azure makes its versions", name)
	// Azure only tells the second in which a version was made, and lists those
	// from the same one in an order of its own.
	case len(all) > 1 && all[0].Created.Equal(all[1].Created):
		return Restorable{}, fmt.Errorf("the two newest versions of %s are from the same second, and only a value would tell which of them is the current one. Copy the older value and save it as a new version instead", name)
	case i == 0:
		return Restorable{}, fmt.Errorf("%s has no newer version than this one, so it is the current one already", name)
	case !all[i].Enabled:
		return Restorable{}, &finding{Disabled, "this version of " + name + " is disabled, and Azure only gives out values that are enabled"}
	}
	return Restorable{all[i], all[0], ids(all)}, nil
}

func ids(versions []Item) []string {
	all := make([]string, len(versions))
	for i, v := range versions {
		all[i] = v.Version
	}
	slices.Sort(all)
	return all
}

// MakeCurrent saves an older version once more: its value, with the content
// type, the tags and the dates that it has. The copy is the current version
// then, and no other version changes. Nothing is saved unless the secret has
// the versions that it had in seen, whatever their dates say, and the two that
// the user was asked about are as they were. The value that is read for it
// has two minutes, as the one that CopySecret reads.
func (c *Client) MakeCurrent(ctx context.Context, vault, name string, seen Restorable) (Item, error) {
	all, err := c.versionsFor(ctx, vault, name, seen.Old.Version)
	if err != nil {
		return Item{}, err
	}
	changed := fmt.Errorf("%s has changed meanwhile, so nothing was saved. Look at it once more", name)
	if len(all) > 0 && !slices.Equal(ids(all), seen.versions) {
		return Item{}, changed
	}
	now, err := older(all, vault, name, seen.Old.Version)
	switch {
	case err != nil:
		return Item{}, err
	case !now.Current.Updated.Equal(seen.Current.Updated) || !now.Old.Updated.Equal(seen.Old.Updated):
		return Item{}, changed
	}
	reading, cancel := c.glance(ctx)
	defer cancel()
	secret, err := c.SecretValue(reading, vault, name, now.Old.Version)
	if err != nil {
		return Item{}, late(reading, err)
	}
	p := Properties{Enabled: true, Expires: now.Old.Expires, NotBefore: now.Old.NotBefore, ContentType: now.Old.ContentType}
	return c.set(ctx, vault, name, secret.Reveal(), p, tags(now.Old.Tags, nil, nil))
}

// NotRead is CopySecret's error if it is the vault from that has kept the copy
// from being made. Nothing was asked of the other vault then. Managed says that
// the secret belongs to a certificate.
type NotRead struct {
	Err     error
	Managed bool
}

func (e *NotRead) Error() string { return e.Err.Error() }
func (e *NotRead) Unwrap() error { return e.Err }

// CopySecret makes a new secret named as in the vault to, out of the current
// version of a secret in from: its value, with the content type, the tags and
// the dates that it has, as MakeCurrent takes them. It changes nothing if the
// name is taken. It has an error for what belongs to a certificate, and Azure
// gives out no value that is disabled: both are a NotRead.
func (c *Client) CopySecret(ctx context.Context, from, name, to, as string) (Item, error) {
	v, err := c.open(from)
	if err != nil {
		return Item{}, err
	}
	// No value is read for a place that cannot be.
	if err := cmp.Or(CheckItem(name, ""), CheckVault(to), CheckItem(as, "")); err != nil {
		return Item{}, err
	}
	reading, cancel := c.glance(ctx)
	defer cancel()
	secret, now, err := v.read(reading, name, "")
	if err != nil {
		return Item{}, &NotRead{Err: late(reading, err)}
	}
	if now.Managed {
		return Item{}, &NotRead{fmt.Errorf("%s belongs to a certificate, and Strongroom does not copy those", name), true}
	}
	return c.CreateSecret(ctx, to, as, secret, Properties{Enabled: true, Expires: now.Expires, NotBefore: now.NotBefore, ContentType: now.ContentType, Tags: now.Tags})
}

func gone(vault, name string) error {
	return &finding{NotFound, name + " is not in " + vault + " any more"}
}

// patience is how long Azure has for a secret that is saved, and for each
// thing that CreateSecret and CopySecret read before that: the value, and
// each page of the list that tells whether the name is free. It answers within
// seconds, and the connection gives up if no answer begins within a minute. But
// an answer that has begun can stall, and nothing else would end that: a copy
// and an import do not give up on a secret that is on its way, and they end
// between two secrets only.
const patience = 2 * time.Minute

// errLate says that a change was not sent because Azure did not answer in
// time: what was read before it did not come, or the change did not leave.
var errLate = &finding{Unreachable, "Azure did not answer in time, so the change was not sent"}

// late is for the error of something that was read before a change, or of a
// change that has not left, and the context that has given it patience. If
// that is over, Azure has not answered. Nothing was sent that changes
// anything, so nobody has to wonder what has come of it. If the session is
// over by then, the error is that, whatever went wrong: see over.
func late(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case over(ctx):
		return errOver
	case ctx.Err() == context.DeadlineExceeded:
		return errLate
	}
	return err
}

// Late tells whether an error is that Azure did not answer in time to
// something that was read before a change. Whoever goes on without a list
// that a vault does not have can tell that from a vault that says nothing.
func Late(err error) bool { return errors.Is(err, errLate) }

// errOver says that a change was not sent because its session was over by
// then: the user has signed out, or signed in to something else.
var errOver = &finding{Other, "you have signed out or signed in again since, so the change was not sent"}

// errNotAgain says that Azure has refused a change in the form of its
// errors, and that the change was not sent again because its session was over
// by then.
var errNotAgain = &finding{Other, "Azure refused the change, and you have signed out or signed in again since, so it was not sent again"}

// Over tells whether an error is that the session was over before a change
// was sent, see Client.Session. Nothing was sent then.
func Over(err error) bool { return errors.Is(err, errOver) }

// forChangeKey marks the context of a list that is read before a change.
type forChangeKey struct{}

// ForChange returns the context for the other lists that are read before
// something changes: for a copy and an import the deleted secrets of a vault.
// Nobody can give up on those either, so each page of a list that is read
// with it has two minutes, as in Secrets. So has the page of a vault's secrets
// that tells which address the vault sees, before a rule for it goes into the
// firewall. The window's own lists of a vault are read without it: the window
// can give up on them, and no change waits for them.
//
// The vaults that Azure lists, which whatever changes something may have to
// wait for first, have two minutes for each page whoever waits: see Vaults.
// With this context what a call waits for inside Wait has two minutes at
// most, and Unsent tells it that its change was not sent.
func ForChange(ctx context.Context) context.Context {
	return context.WithValue(ctx, forChangeKey{}, true)
}

// lookTime is how long all the pages of a list have together that is read
// before one thing changes: the versions of a thing, what is deleted in a
// vault, and whether a name is free. Nobody can stop such a change. Each page
// has two minutes, and a list has a last page that it may have, but a list
// whose pages keep coming in time would still keep the change for hours. At a
// page a second, ten minutes are 15000 versions.
const lookTime = 10 * time.Minute

// look returns the context for such a list: ForChange, and lookTime for all
// of it. After that the error of its next page is that Azure did not answer
// in time, and nothing is sent. The list ends with the session as well, as
// inSession says.
func (c *Client) look(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, leave := c.inSession(ctx)
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	return ctx, func() { cancel(); leave() }
}

// glance is look for what is no list: one thing that a change reads before
// it leaves, such as the settings of a vault, a key or the value of a secret.
// It has two minutes, and ends with the session as well.
func (c *Client) glance(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, leave := c.inSession(ctx)
	ctx, cancel := context.WithTimeout(ctx, patience)
	return ctx, func() { cancel(); leave() }
}

// settling returns the context for what is looked at after Azure's yes to a
// change, until Azure has finished it: see settle. It has two minutes, and
// ends with the session. It is not from ForChange: the change was made, so no
// error of these looks says that it was not sent.
func (c *Client) settling(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	leave := context.AfterFunc(c.Session, cancel)
	return ctx, func() { leave(); cancel() }
}

// inSession returns ForChange for what a client reads for a change, which
// ends with the session: what is on its way is given up then, and late makes
// its error errOver.
func (c *Client) inSession(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithValue(ForChange(ctx), sessionKey{}, c.Session))
	leave := context.AfterFunc(c.Session, cancel)
	return ctx, func() { leave(); cancel() }
}

// sessionKey is where the context of what a client reads or sends for a
// change keeps the session of that client.
type sessionKey struct{}

// over tells whether such a context is of a session that is over by now.
// Whatever went wrong before anything has left is told as that then: the
// user has left. A session can have no token once it is over, and ask for a
// sign-in, and whoever has signed out is not to hear that of a change.
func over(ctx context.Context) bool {
	session, _ := ctx.Value(sessionKey{}).(context.Context)
	return session != nil && session.Err() != nil
}

// stopKey marks the context of what the user can stop.
type stopKey struct{}

// Stoppable returns the context for a copy, an import or a change of several
// secrets, which the user can stop: stop is closed when they ask for an end.
// A list that is read with it looks at that before each page, and reads no
// other one then, and a change looks at it once more when it is about to
// leave, see leaving, and does not leave then, nor if the stop comes while
// it waits for its connection. The error of both is ErrStopped. A page that
// is on its way is read, and so is a change finished that is on its way.
func Stoppable(ctx context.Context, stop <-chan struct{}) context.Context {
	return context.WithValue(ctx, stopKey{}, stop)
}

// Stopped returns what tells that the user has asked for an end, and nil for
// a context that is not from Stoppable.
func Stopped(ctx context.Context) <-chan struct{} {
	stop, _ := ctx.Value(stopKey{}).(<-chan struct{})
	return stop
}

// ErrStopped is the error of a list that was not read to its end, or of a
// change that did not leave, because the user has asked for an end, see
// Stoppable. Nothing was sent that changes anything. Nobody gets to read it.
var ErrStopped = errors.New("stopped")

// inTime reads one page of a list, or waits for a list as Wait says. With a
// context from ForChange that has patience, and its error says so if that is
// over. With one from Stoppable it reads nothing once the user has asked for
// an end.
func inTime[P any](ctx context.Context, read func(context.Context) (P, error)) (P, error) {
	select {
	case <-Stopped(ctx):
		var none P
		return none, ErrStopped
	default:
	}
	if ctx.Value(forChangeKey{}) == nil {
		return read(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	page, err := read(ctx)
	return page, late(ctx, err)
}

// set adds a version, and the secret if there is none with that name.
func (c *Client) set(ctx context.Context, vault, name, value string, p Properties, tags map[string]*string) (Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	if err := CheckItem(name, ""); err != nil {
		return Item{}, err
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	made, err := v.secrets.SetSecret(change, name, azsecrets.SetSecretParameters{
		Value: &value, ContentType: &p.ContentType, Tags: tags,
		SecretAttributes: &azsecrets.SecretAttributes{Enabled: &p.Enabled, Expires: p.Expires, NotBefore: p.NotBefore},
	}, nil)
	if err != nil {
		return Item{}, unsaid(unsure(change, err), err, "secret", "the value of the secret", value)
	}
	return changed(vault, name, made.Secret)
}

// UpdateSecret changes one version. Only what differs between from and to is
// sent, so it does not undo what somebody else changes at the same time. The
// change has two minutes, as a secret that is saved has. The tags that are
// read for it first come with the versions, as allVersions reads them.
func (c *Client) UpdateSecret(ctx context.Context, vault, name, version string, from, to Properties) (Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	if err := CheckItem(name, version); err != nil {
		return Item{}, err
	}
	if version == "" {
		return Item{}, errors.New("a change needs the version it is for")
	}
	var send azsecrets.UpdateSecretPropertiesParameters
	a := azsecrets.SecretAttributes{Expires: changedDate(from.Expires, to.Expires), NotBefore: changedDate(from.NotBefore, to.NotBefore)}
	if from.Enabled != to.Enabled {
		a.Enabled = &to.Enabled
	}
	if a != (azsecrets.SecretAttributes{}) {
		send.SecretAttributes = &a
	}
	if from.ContentType != to.ContentType {
		send.ContentType = &to.ContentType
	}
	if !maps.Equal(from.Tags, to.Tags) {
		now, err := c.allVersions(ctx, vault, Secret, name)
		if err != nil {
			return Item{}, err
		}
		i := slices.IndexFunc(now, func(i Item) bool { return i.Version == version })
		if i < 0 {
			return Item{}, gone(vault, name)
		}
		send.Tags = tags(now[i].Tags, from.Tags, to.Tags)
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	got, err := v.secrets.UpdateSecretProperties(change, name, version, send, nil)
	if err != nil {
		return Item{}, unsure(change, err)
	}
	i, err := changed(vault, name, got.Secret)
	if err != nil {
		return Item{}, err
	}
	// The change was for one version, and Azure's yes names the one that it
	// has changed.
	if i.Version != version {
		return Item{}, &finding{Unsure, "the answer was a yes that is not about this version of " + name}
	}
	if azcore.IsNullValue(a.Expires) && i.Expires != nil || azcore.IsNullValue(a.NotBefore) && i.NotBefore != nil {
		return Item{}, errors.New("Azure saved the change but kept a date that should go. A new version of the secret can do without it")
	}
	return i, nil
}

// Enable switches the current version of a secret on or off, and sends nothing
// else about it. It is for one of several secrets that a list of the vault has
// had, and that the user was asked about as they were in listed, so each page
// of the look at it has two minutes and the switch has two, as with
// DeleteListed. Nothing is sent for a secret that is switched so already, nor
// for one that belongs to a certificate, has changed since the list, or has
// two newest versions from the same second: each of them is a NotChanged.
func (c *Client) Enable(ctx context.Context, vault string, listed Item, enabled bool) error {
	name := listed.Name
	versions, err := c.allVersions(ctx, vault, Secret, name)
	switch {
	case err != nil:
		return err
	case len(versions) == 0:
		return gone(vault, name)
	case managed(versions):
		return &NotChanged{Err: fmt.Errorf("%s belongs to a certificate, and Strongroom leaves those as they are", name), Managed: true}
	// As for older: Azure lists versions from the same second in an order of its own.
	case len(versions) > 1 && versions[0].Created.Equal(versions[1].Created):
		return &NotChanged{Err: fmt.Errorf("the two newest versions of %s are from the same second, and only a value would tell which of them is the current one. Open the secret and change the version that you mean", name), Tied: true}
	case versions[0].Enabled == enabled:
		return &NotChanged{Err: fmt.Errorf("%s is like that already", name), Already: true}
	}
	if err := unlike(listed, versions[0]); err != nil {
		return err
	}
	_, err = c.UpdateSecret(ctx, vault, name, versions[0].Version, Properties{Enabled: !enabled}, Properties{Enabled: enabled})
	return err
}

// changedDate returns nil if there is nothing to change, and the SDK's null if
// the date should go.
func changedDate(from, to *time.Time) *time.Time {
	switch {
	case to == nil && from != nil:
		return azcore.NullValue[*time.Time]()
	case to == nil || from != nil && from.Equal(*to):
		return nil
	}
	return to
}

// tags changes what differs between from and to in the tags that are there now.
// It is never nil, because Azure replaces all tags or none.
func tags(now, from, to map[string]string) map[string]*string {
	all := map[string]*string{}
	for name, value := range now {
		_, saw := from[name]
		if _, wanted := to[name]; wanted || !saw {
			all[name] = &value
		}
	}
	for name, value := range to {
		if was, saw := from[name]; !saw || was != value {
			all[name] = &value
		}
	}
	return all
}

// leftKey is where a change keeps what has become of its tries.
type leftKey struct{}

// tries is what a change keeps of its tries.
type tries struct {
	left bool // one has left for Azure
	open bool // one that left did not get Azure's no, so it may have made the change
}

// watched returns the context for a request that changes something. From it,
// unsure reads whether the request has left for Azure, and whether the
// session is over if it has not. The SDK sends such a request again if Azure
// is busy or does not answer.
func (c *Client) watched(ctx context.Context) context.Context {
	return context.WithValue(context.WithValue(ctx, sessionKey{}, c.Session), leftKey{}, new(tries))
}

// onceKey marks the context of a change that Azure is to get once.
type onceKey struct{}

// once is watched, and keeps the SDK from sending a change again if Azure is
// busy or does not answer. That could save a secret twice, or undo what others
// have changed while it waited.
func (c *Client) once(ctx context.Context) context.Context {
	return policy.WithRetryOptions(context.WithValue(c.watched(ctx), onceKey{}, true), policy.RetryOptions{MaxRetries: -1})
}

// errSentOnce is what a change from once gets in place of a second try.
var errSentOnce = errors.New("the change has left once, and is not sent again")

// held is the error of a change that was kept from leaving: its session was
// over, or the user had asked for an end. The SDK does not try again after it.
type held struct{ error }

func (held) NonRetriable() {}

func (h held) Unwrap() error { return h.error }

// leaving notes that a request leaves with a token, and for read whether a yes
// has come back. The SDK runs it after its own policy for signing in, which
// sends a vault's first request without a token to ask which one the vault
// takes. It is the last that a change passes before the transport, with the
// token that it has waited for, so it is where a change is kept that is not
// to leave any more: here, and while it waits for its connection after that,
// see door.
type leaving struct{ c *Client }

func (l leaving) Do(r *policy.Request) (*http.Response, error) {
	// A call that was given up, or whose time is over, sends nothing any more.
	// So such a try has not left, and nobody has to wonder what it changed.
	if err := r.Raw().Context().Err(); err != nil {
		return nil, err
	}
	// The yes to a change was to one in the session that the user had then,
	// and what they have stopped is to send nothing more. Both can have come
	// while the change looked at what is there, or waited for its token, so
	// each try looks once more here. A try that has left is not touched.
	if r.Raw().Context().Value(leftKey{}) != nil {
		if err := l.kept(r.Raw().Context()); err != nil {
			return nil, held{err}
		}
	}
	// The SDK sends a request again after a 401 that names a sign-in, in
	// whatever form that 401 comes. Azure's own was no try that has left: see
	// tokenRefused. Any other can hide a change that was made, so a change
	// from once does not leave a second time, and unsure says that nobody knows.
	tried, _ := r.Raw().Context().Value(leftKey{}).(*tries)
	if tried != nil && tried.left && r.Raw().Context().Value(onceKey{}) != nil {
		return nil, errSentOnce
	}
	next, kept := r, func() error { return nil }
	if tried != nil {
		ctx, why, done := l.door(r.Raw().Context())
		defer done()
		next, kept = r.WithContext(ctx), why
	}
	resp, err := next.Next()
	if why := kept(); why != nil && err != nil {
		return nil, held{why}
	}
	// The SDK tries no more after a yes that has come back as a whole, so what
	// it then says is about that yes.
	if yes, ok := r.Raw().Context().Value(yesKey{}).(*bool); ok && err == nil && resp.StatusCode/100 == 2 {
		*yes = true
	}
	// A connection that somebody else than Azure took never got to Azure. The
	// SDK may try again, so this is about each try: one that has left stays so.
	var elsewhere *egress.InterceptedError
	away := errors.As(err, &elsewhere) && !errors.Is(err, egress.ErrWebPage)
	if tried != nil && r.Raw().Header.Get("Authorization") != "" && !away && !tokenRefused(resp, err) {
		tried.left = true
		// Azure's no is about the try that it answers. Whatever else a try ends
		// with leaves open whether Azure has made the change, and so it stays
		// when the SDK tries again.
		if err != nil || resp.StatusCode/100 != 4 || errorCode(runtime.NewResponseError(resp)) == "" {
			tried.open = true
		}
	}
	return resp, err
}

// door is where a try of a change waits for its connection. Go's transport
// says when a request asks for one and when it has one, and writes nothing of
// the request before that. A new connection can take ten seconds to open and
// ten more for its handshake, see egress.Transport, and the session can end
// meanwhile, or a stop can come. Nothing of the try has left by then, so it
// is given up there. One that has its connection is on its way, and is left
// alone.
//
// The transport can hand a connection to a try that was given up at that
// moment, and it can ask for another one after the first. Something of the
// change may have been written then, so such a try has left, whatever was
// given up. A transport that says nothing of its connections, as those of
// most tests, has no try that waits.
type door struct {
	mu      sync.Mutex
	waiting bool               // it has asked for a connection, and has none yet
	had     bool               // it has had a connection
	why     error              // why it was given up while it waited, if it was
	kept    func() error       // why the change is not to leave any more, if so
	giveUp  context.CancelFunc // ends the try
}

// look gives the try up if it waits for a connection and the change is not
// to leave any more.
func (d *door) look() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.waiting {
		return
	}
	if d.why = d.kept(); d.why != nil {
		d.giveUp()
	}
}

// door returns the context for a try of the change that ctx is of, and done
// for when the try is over. After it, why tells why the try was given up
// before it had any connection, if it was: nothing of it has left then.
func (l leaving) door(ctx context.Context) (try context.Context, why func() error, done context.CancelFunc) {
	ends, giveUp := context.WithCancel(ctx)
	d := &door{kept: func() error { return l.kept(ctx) }, giveUp: giveUp}
	unwatch := context.AfterFunc(l.c.Session, d.look)
	if stop := Stopped(ctx); stop != nil {
		go func() {
			select {
			case <-stop:
				d.look()
			case <-ends.Done():
			}
		}()
	}
	try = httptrace.WithClientTrace(ends, &httptrace.ClientTrace{
		GetConn: func(string) {
			d.mu.Lock()
			d.waiting = true
			d.mu.Unlock()
			d.look() // for what has come since the look in leaving
		},
		GotConn: func(httptrace.GotConnInfo) {
			d.mu.Lock()
			d.waiting, d.had = false, true
			d.mu.Unlock()
		},
	})
	return try, func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.had {
			return nil
		}
		return d.why
	}, func() { unwatch(); giveUp() }
}

// kept tells why a change is not to leave any more, if so: its session is
// over, or the user has asked for an end. Where both are so, it is the first,
// every time.
func (l leaving) kept(ctx context.Context) error {
	if l.c.Session.Err() != nil {
		return errOver
	}
	select {
	case <-Stopped(ctx):
		return ErrStopped
	default:
		return nil
	}
}

// tokenRefused tells whether an answer is Azure's no to the token of a request:
// a 401 in the form of its errors. Azure has not looked at the change then, so
// that try counts like one that never left. The SDK can ask the session for
// another token after such a no, and send the request once more, which is a
// try of its own. If the session needs the user for that token, what the user
// hears is that, as for anything that is read: unsure would make of it a change
// that may have been made.
func tokenRefused(resp *http.Response, err error) bool {
	return err == nil && resp.StatusCode == http.StatusUnauthorized && errorCode(runtime.NewResponseError(resp)) != ""
}

// unsure is for the error of a request that was to change something, and the
// context that once or watched made for it. Azure takes no change without a
// token, so whatever went wrong before a try left with one stays what it is,
// and so does what went wrong after Azure has refused a try for its token. If
// the time of the change is over by then, as when its token does not come, it
// is that Azure did not answer in time and that the change was not sent.
// After that only Azure's no is as clear, which comes in the form of its errors,
// and only if every try that left before it got such a no as well: the SDK
// sends a change from watched again, and Azure's no to a later try says
// nothing about one before it. Azure's answer stays in the error then, for
// whoever takes one of its codes for more than a no.
// Everything else may hide a change that was made. A proxy can pass a change on
// and keep what Azure says about it, and HTTP/2 can give up an answer that has
// begun. What comes back can hold a secret, so the error quotes Azure's errors
// and those of the network, and nothing else.
//
// Azure is asked again after some of its errors, such as that it is busy. If
// such a try is kept because the session is over, see leaving, or gets no
// token from a session that is over, and every try before it got Azure's own
// no, nothing was changed, and the error says that and why no other try has
// left.
func unsure(ctx context.Context, err error) error {
	tried, _ := ctx.Value(leftKey{}).(*tries)
	if err == nil || tried == nil || !tried.left {
		return late(ctx, err)
	}
	var answer *azcore.ResponseError
	if !tried.open && (Over(err) || over(ctx) && !errors.As(err, &answer)) {
		return errNotAgain
	}
	p := Explain(err)
	message, network := "the change was sent, but no answer to it could be read", false
	switch {
	case ctx.Err() == context.DeadlineExceeded: // the end that set gives a change
		message = "the change was sent, but the answer to it did not end in time"
	case errors.Is(err, egress.ErrWebPage):
		message, network = p.Message, true
	case errors.As(err, &answer) && errorCode(err) == "":
		message, network = "the answer was "+inWords(answer.StatusCode), answer.StatusCode/100 == 4
	case answer != nil && answer.StatusCode/100 == 4 && !tried.open:
		return err // Azure's no
	case answer != nil && answer.StatusCode/100 == 4:
		return errors.Join(&finding{Unsure, "the change was sent more than once, and Azure's no is only about the last time: " + p.Message}, err)
	case answer != nil, p.Reason == Unreachable:
		message = p.Message
	}
	if network {
		return errors.Join(&finding{Unsure, message}, errNotAzure)
	}
	return &finding{Unsure, message}
}

// unsaid is told, which is what unsure has made of the error of a change,
// unless the answer repeats something that went to Azure with the change: the
// value of a secret, or the password of a file and the file. What Azure
// answers can repeat what it was sent: its no to a secret names the property
// that it does not like. Such an answer is not passed on, neither in Azure's
// words nor as the error of the SDK, which holds all of the answer. What
// Strongroom has sorted it as stays, with Strongroom's words in place of
// Azure's: why Azure said no to the thing that was sent, or that the answer
// leaves open whether the change was made. what names in words what was sent,
// as in "the value of the secret".
//
// raw is the error as the SDK gave it. Only an answer can repeat anything, so
// where raw holds none, told goes back as it is: whoever is offline or has to
// sign in hears that, whatever went with the change. With an answer it is
// otherwise. Something sent can be as short as a digit, which every answer has
// somewhere, and whoever sent it still has to hear that they lack a role.
func unsaid(told, raw error, thing, what string, sent ...string) error {
	var answer *azcore.ResponseError
	// The error of the SDK has the answer as it came, and the message has what
	// JSON makes of it.
	if !errors.As(raw, &answer) || !repeats([]string{raw.Error(), explainResponse(answer).Message}, sent) {
		return told
	}
	p := Explain(told)
	p.Message = "Azure refused the " + thing + ". Its words are not shown here, because they repeat " + what
	if p.Reason == Unsure {
		p.Message = "the change was sent, and the answer to it is not shown here, because it repeats " + what
	}
	return &retold{*p}
}

// row is how many characters of something that was sent an answer may not
// have in a row, counted in bytes.
const row = 24

// repeats tells whether one of the texts of an answer holds something that
// was sent with a change: all of it in one of its writings, or 24 characters
// in a row of it as it was sent.
//
// A file can have a megabyte, and an answer can be as large. So the pieces of
// what was sent are in a set, and each text is read once, piece by piece:
// that takes as long as the two are, and not one times the other.
func repeats(answer, sent []string) bool {
	pieces := map[string]struct{}{}
	for _, s := range sent {
		for _, written := range writings(s) {
			if written != "" && slices.ContainsFunc(answer, func(text string) bool { return strings.Contains(text, written) }) {
				return true
			}
		}
		for i := 0; i+row <= len(s); i++ {
			pieces[s[i:i+row]] = struct{}{}
		}
	}
	for _, text := range answer {
		for i := 0; i+row <= len(text); i++ {
			if _, found := pieces[text[i:i+row]]; found {
				return true
			}
		}
	}
	return false
}

// writings are the forms in which an answer can repeat something as a whole:
// as it is, without the spaces at its ends, as JSON writes it inside a text,
// and as a URL writes it. JSON has two forms here: Go writes <, > and & as
// numbers, and most others write them as they are. A URL has two as well,
// which differ in how they write a space and a few signs.
func writings(s string) []string {
	inJSON, _ := json.Marshal(s) // in quotes
	var plainer strings.Builder
	as := json.NewEncoder(&plainer)
	as.SetEscapeHTML(false)
	_ = as.Encode(s) // in quotes, and a line end after them
	return []string{
		s, strings.TrimSpace(s),
		string(inJSON[1 : len(inJSON)-1]), plainer.String()[1 : plainer.Len()-2],
		url.QueryEscape(s), url.PathEscape(s),
	}
}

// changed is Azure's yes to a change of a secret, without the value, which it
// sends back with a new version. Its error is that of about: the yes has to
// name the secret that the change was for.
func changed(vault, name string, s azsecrets.Secret) (Item, error) {
	i := secretItem(&azsecrets.SecretProperties{ID: s.ID, ContentType: s.ContentType, Attributes: s.Attributes, Tags: s.Tags, Managed: s.Managed})
	return i, about(vault, Secret, name, string(value(s.ID)))
}

// named is for what Azure's yes to a change says that the change was about.
// Azure always says it. If it is missing, the yes is not Azure's or not all of
// it, and the change may have been made or not.
func named(what string) error {
	if what == "" {
		return &finding{Unsure, "the answer was a yes that does not say to what"}
	}
	return nil
}
