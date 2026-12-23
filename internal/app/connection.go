package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// connection is everything that belongs to one session and goes away with it.
// Vault names are in lower case.
type connection struct {
	session *auth.Session
	azure   *azure.Client

	// ctx is over when the session is, and leave ends it. What the session
	// reads for all its calls is read with it: see readVaults. The client
	// for Azure has it as well, and sends no change after it: see
	// azure.Client.Session.
	ctx   context.Context
	leave context.CancelFunc

	creating   sync.Mutex // held while secrets are copied to another vault or imported from a file, and while several are deleted or switched
	comparing  sync.Mutex // held while the values of two vaults are compared
	activating sync.Mutex // held while the user is asked about a role, and while Azure is asked to activate it
	allowing   sync.Mutex // held from the look at the user's access policy until Azure has answered to its change

	mu       sync.Mutex
	listing  *listing // the read of Azure's list of vaults that is on its way, if one is
	wanted   *listing // the read after that one, if a call waits for it
	vaults   []azure.Vault
	seen     map[string]bool                // every vault that was ever listed
	open     map[string]*openList           // by vault and kind
	count    int                            // names the pages of open lists
	texts    map[string]map[string][]string // by vault and item: what to search in
	password azure.Value                    // of the certificate that was exported last
	file     *chosenFile                    // what was chosen last for the import of a certificate, if it is still kept
	look     Look                           // into all vaults: the last one, or the one that runs
	found    []Found                        // what that has found
	far      Progress                       // of a copy, an import or a change to several secrets: how far that has come
	doing    string                         // what happens to those secrets, in a word: copied, imported, deleted or switched off
	each     string                         // and what one of them is then: created, deleted or switched off
	stop     chan struct{}                  // closed when the user wants that to end
	read     Progress                       // of a comparison of values: how far that has come
	roles    map[string]offered             // by handle: the roles that the window may ask to activate
}

// openList is a list that the window is going through.
type openList struct {
	list *azure.List
	next string // stands for the page to get next; empty while getting one
}

// errOver is what a call hears that has waited for the list of a session
// that is over: the user has signed out, signed in again or gone to another
// tenant since.
var errOver = errors.New("you have signed in again or signed out since")

// listing is one read of Azure's list of vaults. When it has ended, done is
// closed, and it has the list or the reason why there is none.
type listing struct {
	done   chan struct{}
	vaults []azure.Vault
	err    error
}

func newConnection(s *auth.Session, client *http.Client) *connection {
	c := &connection{
		session: s, azure: azure.New(s.Credential(), client),
		seen: map[string]bool{}, open: map[string]*openList{}, texts: map[string]map[string][]string{}, roles: map[string]offered{},
	}
	c.ctx, c.leave = context.WithCancel(context.Background())
	c.azure.Tenant, c.azure.Session = s.Tenant, c.ctx
	return c
}

// remember takes over what the same person has seen in the same tenant. Searches
// go on working that way while the window reads everything again.
func (c *connection) remember(old *connection) {
	if old.session.Tenant != c.session.Tenant || old.session.Account != c.session.Account {
		return
	}
	old.mu.Lock()
	defer old.mu.Unlock()
	c.vaults, c.seen = old.vaults, maps.Clone(old.seen)
	for vault, texts := range old.texts {
		c.texts[vault] = maps.Clone(texts)
	}
	if !old.look.Running { // one that is under way ends with its session
		c.look, c.found = old.look, old.found
	}
}

// listVaults returns Azure's list of vaults, from a read that began after the
// call came. A list that is on its way then can be older than what the call
// asks about, so the call waits for the next read, with every other call that
// does.
//
// The session reads the list, and no call: one read at a time, see
// readVaults. A call that is given up only stops waiting, and a change waits
// two minutes at most: see ended.
func (c *connection) listVaults(ctx context.Context) (vaults []azure.Vault, err error) {
	c.mu.Lock()
	l := c.wanted
	if l == nil {
		l = &listing{done: make(chan struct{})}
		if c.listing == nil {
			c.listing = l
			go c.readVaults(l)
		} else {
			c.wanted = l
		}
	}
	c.mu.Unlock()
	err = azure.Wait(ctx, func(ctx context.Context) error {
		vaults, err = c.await(ctx, l)
		return err
	})
	return vaults, err
}

// ended waits until the read has ended. It has an error if the call is given
// up before that, or the session ends. So it has if the user stops the copy,
// the import or the change of several secrets that waits: that one waits no
// longer, and the read goes on.
//
// The read has an end of its own, but nothing here relies on it: a request
// can stay away for longer than its two minutes, because what gets its token
// does not always heed that it was given up. So whoever calls this for a
// change does it inside azure.Wait, which gives all the waiting of the call
// two minutes.
func (c *connection) ended(ctx context.Context, l *listing) error {
	select {
	case <-l.done:
		return nil
	case <-c.ctx.Done():
		return azure.Unsent(ctx, errOver)
	case <-azure.Stopped(ctx):
		return azure.ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// await returns what the read has brought when it has ended, or the error of
// ended. A call with a context from azure.ForChange hears as well that its
// change was not sent, if no list has come.
func (c *connection) await(ctx context.Context, l *listing) ([]azure.Vault, error) {
	if err := c.ended(ctx, l); err != nil {
		return nil, err
	}
	return l.vaults, azure.Unsent(ctx, l.err)
}

// readVaults asks Azure for its list of vaults, and once more for as long as
// a call waits for the read after this one. No call can end it. It ends by
// itself, because each page has two minutes and the list has an end, as
// azure.Vaults says. What it brings is kept for the session, whoever still
// waits for it.
//
// If Azure sends no list, the calls that wait for the next read still get
// that one: they came after this read began, and it is not the answer to
// them. None of them waits for good for it, see ended.
//
// A read ends with its session, and what still comes for one that is over
// is not kept.
func (c *connection) readVaults(l *listing) {
	for l != nil {
		if c.ctx.Err() == nil { // Azure is asked for nothing for a session that is over
			l.vaults, l.err = c.ask()
		}
		c.mu.Lock()
		if c.ctx.Err() != nil {
			l.vaults, l.err = nil, errOver
		}
		if l.err == nil {
			c.vaults = l.vaults
			for _, v := range l.vaults {
				c.seen[strings.ToLower(v.Name)] = true
			}
		}
		close(l.done)
		l = c.wanted
		c.listing, c.wanted = l, nil
		c.mu.Unlock()
	}
}

// errFailed is what a call hears that has waited for a read which a panic
// has ended. What the panic says can be anything, so it is not passed on.
var errFailed = errors.New("Strongroom failed while it read Azure's list of your vaults")

// ask asks Azure for its list of vaults. No call of the window runs this, so
// nothing else would catch a panic in it, and Strongroom would end. Here it
// ends the read, as it would end the call.
func (c *connection) ask() (vaults []azure.Vault, err error) {
	defer func() {
		if recover() != nil {
			vaults, err = nil, errFailed
		}
	}()
	return c.azure.Vaults(c.ctx)
}

// lists tells whether Azure has listed the vault, now or before. A list that
// is on its way may have it, and that is enough for a yes. A no is from a
// list that Azure was asked for after the call came, and so is the error
// that says that nobody knows: see until. A vault that Azure has listed stays
// listed, whatever becomes of a read after that.
func (c *connection) lists(ctx context.Context, vault string) (bool, error) {
	key := strings.ToLower(vault)
	return c.until(ctx, func() bool { return c.seen[key] })
}

// where finds the vault in Azure's latest list, for what has to know where
// Azure has it. A vault that this list lacks, or that no list has had yet,
// can be one that Azure lists by now, so the call waits then as until says.
// It is false only after a whole list without the vault that Azure was asked
// for after the call came, and where no list has come the error says why.
func (c *connection) where(ctx context.Context, vault string) (v azure.Vault, ok bool, err error) {
	ok, err = c.until(ctx, func() bool {
		at := slices.IndexFunc(c.vaults, func(v azure.Vault) bool { return strings.EqualFold(v.Name, vault) })
		if at >= 0 {
			v = c.vaults[at]
		}
		return at >= 0
	})
	return v, ok, err
}

// until waits for a yes of has, which looks at what the session has of
// Azure's lists, with c.mu held. A list that is on its way may bring the
// yes. A no is from a list that Azure was asked for after the call came, and
// so is the error that says that nobody knows. The read that is on its way
// once the call has waited for the one before it is such a one, as is the
// one that began while the call looked: the call takes it, and only if there
// is none it has the session read.
//
// With a context from azure.ForChange each of the two waits has two minutes:
// the one for the read from before the call, and the one for the read that
// can answer it, from where that read began. So a read that some other call
// has on its way does not take from the time of the answer. What changes
// something has two minutes for all of its waiting, and so asks from inside
// azure.Wait: see may.
func (c *connection) until(ctx context.Context, has func() bool) (bool, error) {
	c.mu.Lock()
	l, yes := c.listing, has()
	c.mu.Unlock()
	var err error
	if l != nil && !yes {
		// Only a yes can come from a read that began before the call, so
		// what went wrong with it is not the answer to the call. The call
		// goes on when that read has ended, and not before: only then the
		// read that is on its way began after the call came.
		err = azure.Wait(ctx, func(ctx context.Context) error { return c.ended(ctx, l) })
	}
	if err == nil {
		err = azure.Wait(ctx, func(ctx context.Context) error {
			// Whether the yes is there by now and whether a read is on its
			// way are one look. Between two looks a read could end that has
			// brought the yes, and the call would have the session read again.
			c.mu.Lock()
			if has() {
				c.mu.Unlock()
				return nil
			}
			l := c.listing
			if l == nil {
				l = &listing{done: make(chan struct{})}
				c.listing = l
				go c.readVaults(l)
			}
			c.mu.Unlock()
			_, err := c.await(ctx, l)
			return err
		})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if has() {
		return true, nil
	}
	return false, err
}

// listed finds a vault in the latest list.
func (c *connection) listed(vault string) (azure.Vault, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range c.vaults {
		if strings.EqualFold(v.Name, vault) {
			return v, true
		}
	}
	return azure.Vault{}, false
}

// learn keeps what there is to search in items that a list of the vault has
// had, or that Azure has just made. Whoever calls it holds c.mu.
func (c *connection) learn(vault string, items ...azure.Item) {
	if c.texts[vault] == nil {
		c.texts[vault] = map[string][]string{}
	}
	for _, i := range items {
		texts := []string{i.Name, i.ContentType}
		for k, v := range i.Tags {
			texts = append(texts, k, v)
		}
		c.texts[vault][string(i.Kind)+"/"+i.Name] = texts
	}
}

// knows tells whether the vault has such an item, as far as Azure has said.
func (c *connection) knows(vault string, kind azure.Kind, name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.texts[strings.ToLower(vault)][string(kind)+"/"+name]
	return ok
}

func (c *connection) keepPassword(password azure.Value) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.password = password
}

func (c *connection) lastPassword() azure.Value {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.password
}

func (c *connection) findVaults(query string) []string {
	c.mu.Lock()
	vaults := c.vaults
	c.mu.Unlock()
	var texts [][]string
	for _, v := range vaults {
		texts = append(texts, []string{v.Name, v.Subscription, v.ResourceGroup})
	}
	found, _ := search.Find(texts, query, search.Options{}) // only patterns can be wrong
	names := []string{}
	for _, i := range found {
		names = append(names, vaults[i].Name)
	}
	return names
}

type Page struct {
	Items []azure.Item `json:"items"`
	Next  string       `json:"next"` // empty on the last page
}

func (c *connection) items(ctx context.Context, vault string, kind azure.Kind, next string) (Page, error) {
	vault = strings.ToLower(vault)
	key := vault + " " + string(kind)
	replaced := errors.New("this list was replaced by a newer one")

	var l *openList
	if next == "" {
		list, err := c.azure.List(vault, kind)
		if err != nil {
			return Page{}, err
		}
		l = &openList{list: list}
		c.mu.Lock()
		c.open[key] = l
		c.mu.Unlock()
	} else {
		c.mu.Lock()
		l = c.open[key]
		if l == nil || l.next != next {
			c.mu.Unlock()
			return Page{}, replaced
		}
		l.next = ""
		c.mu.Unlock()
	}

	items, err := l.list.Next(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[key] != l {
		return Page{}, replaced
	}
	if err != nil || !l.list.More() {
		delete(c.open, key)
	}
	if err != nil {
		return Page{}, err
	}
	c.learn(vault, items...)
	if l.list.More() {
		c.count++
		l.next = strconv.Itoa(c.count)
	}
	return Page{items, l.next}, nil
}

func (c *connection) findItems(vault, query string, o search.Options) ([]string, error) {
	c.mu.Lock()
	known := maps.Clone(c.texts[strings.ToLower(vault)])
	c.mu.Unlock()
	names := slices.Sorted(maps.Keys(known))
	texts := make([][]string, len(names))
	for i, name := range names {
		texts[i] = known[name]
	}
	positions, err := search.Find(texts, query, o)
	if err != nil {
		return nil, err
	}
	found := []string{}
	for _, i := range positions {
		found = append(found, names[i])
	}
	return found, nil
}

func (c *connection) portalLink(vault string, kind azure.Kind, name string) (string, error) {
	base := "https://portal.azure.com/#@" + string(c.session.Tenant)
	if kind != "" {
		item, err := azure.ItemURL(vault, kind, name)
		if err != nil {
			return "", err
		}
		k := string(kind)
		return base + "/asset/Microsoft_Azure_KeyVault/" + strings.ToUpper(k[:1]) + k[1:] + "/" + item, nil
	}
	v, ok := c.listed(vault)
	if !ok {
		return "", fmt.Errorf("%q is not one of the listed vaults", vault)
	}
	return base + "/resource" + v.Path(), nil
}
