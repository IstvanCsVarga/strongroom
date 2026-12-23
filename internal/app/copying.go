package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// Copied is what has come of secrets that were to go to another vault. Unless
// a whole vault was the trouble, each of them is in one of the lists, or it is
// the one in Failed.
type Copied struct {
	Created []string `json:"created"` // by the names that they have there
	Skipped []string `json:"skipped"` // the other vault has had these already
	Deleted []string `json:"deleted"` // Azure keeps these names there for deleted secrets
	Left    []string `json:"left"`    // disabled, or a certificate's
	Missing []string `json:"missing"` // not in the vault that they were to come from
	Rest    []string `json:"rest"`    // not tried, because it has ended before
	// Problem is why it has ended early, if it is not that the user wanted it
	// to. Vault is the one of the two that it is about, and Failed the secret, by
	// the name that it has in that vault. A problem with a whole vault has no
	// secret, and one that is not Azure's has no vault either.
	Failed  string   `json:"failed"`
	Vault   string   `json:"vault"`
	Problem *Problem `json:"problem"`
}

// Progress is how far a copy, an import, a comparison of secrets or a change
// to several of them has come.
type Progress struct {
	Done int `json:"done"`
	Of   int `json:"of"` // 0 until the user has said yes, and when it is over
}

// copies is what the lists of two vaults say about secrets that are to go from
// the one to the other.
type copies struct {
	fresh   []string // these can go
	expired []string // those of them that are not valid any more
	there   []string // the other vault has these names
	kept    []string // deleted secrets of the other vault have these names
	left    []string // disabled, or a certificate's
	missing []string // not in the vault that they were to come from
}

// CopySecrets creates secrets in the vault to, out of the current versions of
// secrets in the vault from, if the user says yes. It returns nil if they
// don't. A single secret can get another name, and only so can it stay in its
// vault. What the vault to has stays as it is. Go reads each value and sends it
// on, one after the other, and only after the yes: the window never gets one.
//
// Giving up on this call would cut off a change that is on its way, and lose
// what was done. So the window asks for an end with StopCreating instead.
func (s *Service) CopySecrets(ctx context.Context, from string, names []string, to, as string) (*Copied, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	ctx, err = c.begin(ctx, "copied", "created")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer c.end()
	// Nobody can give up on a copy. So if the session has to ask Azure for its
	// list of vaults first, the copy waits two minutes at most for that: see
	// azure.Wait. A copy waits for that list twice, here and for the vault
	// that gets the secrets, and the two minutes are for both together.
	waiting, waited := azure.ForWaits(ctx)
	defer waited()
	err = s.may(waiting, c, from)
	// Whoever has stopped it meanwhile waits for no list: a stop ends that
	// wait, and it is looked at between two pages of each list that is read,
	// here and in copies.
	if c.ends(0, 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := azure.CheckItem(name, ""); err != nil {
			return nil, s.fail(c, err)
		}
	}
	switch {
	case as == "":
	case len(names) != 1:
		err = errors.New("only a single secret can get another name")
	default:
		err = azure.CheckItem(as, "")
	}
	if err == nil && strings.EqualFold(from, to) && (as == "" || strings.EqualFold(as, names[0])) {
		err = errors.New("a copy in the same vault needs another name")
	}
	if err != nil {
		return nil, s.fail(c, err)
	}

	// The window says where the values go, and whoever runs that vault gets
	// them. So it has to be one that Azure lists for the user now, and the
	// question names it as Azure does. What Azure has listed before is not
	// enough, and neither is a yes to open a vault. Nobody can give up on a
	// copy, so it waits for that list for what is left of its two minutes.
	vaults, err := c.listVaults(waiting)
	if c.ends(0, 0) {
		return nil, nil
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	named := func(vault string) int {
		return slices.IndexFunc(vaults, func(v azure.Vault) bool { return strings.EqualFold(v.Name, vault) })
	}
	if named(to) < 0 {
		return nil, s.fail(c, fmt.Errorf("Azure does not list %q among your vaults, so Strongroom copies nothing to it", to))
	}
	to = vaults[named(to)].Name
	if at := named(from); at >= 0 {
		from = vaults[at].Name
	}

	asked, vault, err := c.copies(ctx, from, names, to, as)
	if errors.Is(err, azure.ErrStopped) {
		return nil, nil
	}
	if azure.Over(err) { // which is no trouble with a vault
		return nil, s.fail(c, err)
	}
	if err != nil {
		return &Copied{Vault: vault, Problem: s.explain(c, err, "")}, nil
	}
	if len(asked.fresh) == 0 {
		return &Copied{Skipped: asked.there, Deleted: asked.kept, Left: asked.left, Missing: asked.missing}, nil
	}
	if c.ends(0, 0) {
		return nil, nil
	}
	q := Question{fmt.Sprintf("Copy %d secrets to %s?", len(asked.fresh), to), "From " + from + ": " + some(asked.fresh) + ".\nStrongroom reads their values for this", "Copy"}
	if len(asked.fresh) == 1 {
		q.Title, q.Text = "Copy "+asked.fresh[0]+" to "+to+"?", "From "+from+".\nStrongroom reads its value for this"
		if as != "" && as != asked.fresh[0] {
			q.Title = "Copy " + asked.fresh[0] + " to " + to + " as " + as + "?"
		}
	}
	q.Text += ", and the log of " + from + " will show that. The content type, the tags and the dates go along. Older versions do not."
	switch expired := len(asked.expired); {
	case expired == 0:
	case len(asked.fresh) == 1:
		q.Text += "\nIt has expired, and the copy keeps that date."
	case expired == 1:
		q.Text += "\n1 of them has expired, and its copy keeps that date: " + asked.expired[0] + "."
	default:
		q.Text += fmt.Sprintf("\n%d of them have expired, and their copies keep those dates: %s.", expired, few(asked.expired))
	}
	// The window lists all that stay behind afterwards. What the vault does not
	// have is not in the question: the page could have made it up.
	for _, behind := range []struct {
		why   string
		names []string
	}{
		{"Already in " + to + ", and left as they are", asked.there},
		{"Left out, because deleted secrets or certificates of " + to + " have these names", asked.kept},
		{"Left out, because they are disabled or belong to a certificate", asked.left},
	} {
		if len(behind.names) > 0 {
			q.Text += fmt.Sprintf("\n%s: %d (%s).", behind.why, len(behind.names), few(behind.names))
		}
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}

	// The yes was for these secrets. A dialog can stay open for long, so the
	// vaults are looked at once more.
	found, vault, err := c.copies(ctx, from, names, to, as)
	if errors.Is(err, azure.ErrStopped) { // as before the first secret: none was tried
		return &Copied{Skipped: asked.there, Deleted: asked.kept, Left: asked.left, Missing: asked.missing, Rest: asked.fresh}, nil
	}
	if azure.Over(err) { // or the session was over by then, as before a secret
		return &Copied{Skipped: asked.there, Deleted: asked.kept, Left: asked.left, Missing: asked.missing, Rest: asked.fresh, Problem: s.explain(c, errMeanwhile, "")}, nil
	}
	if err != nil {
		return &Copied{Vault: vault, Problem: s.explain(c, err, "")}, nil
	}
	if !slices.Equal(found.fresh, asked.fresh) {
		return nil, s.fail(c, fmt.Errorf("what is in %s or in %s has changed meanwhile, so nothing was copied", from, to))
	}
	done := &Copied{Skipped: found.there, Deleted: found.kept, Left: found.left, Missing: found.missing}
	for n, name := range found.fresh {
		if c.ends(n, len(found.fresh)) {
			done.Rest = found.fresh[n:]
			break
		}
		if now, _ := s.current(); now != c {
			done.Rest, done.Problem = found.fresh[n:], s.explain(c, errMeanwhile, "")
			break
		}
		there := cmp.Or(as, name)
		s.sending.Add(1)
		_, err := c.azure.CopySecret(ctx, from, name, to, there)
		s.sending.Add(-1)
		// A stop while it was looked at whether the name is free, or when the
		// secret was about to leave: nothing was sent for this one.
		if errors.Is(err, azure.ErrStopped) {
			done.Rest = found.fresh[n:]
			break
		}
		// Or the session was over before this one left, as before a secret.
		if azure.Over(err) {
			done.Rest, done.Problem = found.fresh[n:], s.explain(c, errMeanwhile, "")
			break
		}
		// A secret can have changed since the lists were read.
		var kept *azure.NotRead
		read, p := !errors.As(err, &kept), s.explain(c, err, "")
		switch {
		case p == nil:
			done.Created = append(done.Created, there)
		case !read && (kept.Managed || p.Reason == azure.Disabled):
			done.Left = append(done.Left, name)
		case !read && p.Reason == azure.NotFound:
			done.Missing = append(done.Missing, name)
		case p.Reason == azure.Exists: // somebody else was faster
			done.Skipped = append(done.Skipped, there)
		case p.Reason == azure.Deleted: // together with a certificate, or just now
			done.Deleted = append(done.Deleted, there)
		default:
			done.Failed, done.Vault, done.Problem = there, to, p
			done.Rest = append(done.Rest, found.fresh[n+1:]...)
			if !read {
				done.Failed, done.Vault = name, from
			}
			return done, nil
		}
	}
	return done, nil
}

// begin is for a copy and for an import of secrets, and for a change to
// several of them. Only one of them runs at a time in a session, so that a stop
// and the progress are about that one. Whoever signs in again has another
// session, and what still runs in the old one ends before its next secret,
// and sends nothing for the one that it looks at: see azure.Client.Session.
// Without an error, end has to follow. doing is what happens to the secrets,
// and each what one of them is then, for whoever wants to quit meanwhile.
//
// It comes before Azure is asked for anything. The window shows its stop from
// the moment it asks for one of them, and a stop is for the one that has begun.
// The context that it returns is the one for all that this one reads and
// sends: each list looks at the stop before each of its pages, and each
// change when it is about to leave, as azure.Stoppable says.
func (c *connection) begin(ctx context.Context, doing, each string) (context.Context, error) {
	if !c.creating.TryLock() {
		return ctx, errors.New("Strongroom is already copying, importing or changing secrets")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.doing, c.each = doing, each
	c.stop = make(chan struct{}) // a stop before this was for the one before, or for none
	return azure.Stoppable(ctx, c.stop), nil
}

// end is for what has begun with begin. There is nothing to tell of it any
// more: the window would take that for the progress of the next one.
func (c *connection) end() {
	c.mu.Lock()
	c.far = Progress{}
	c.mu.Unlock()
	c.creating.Unlock()
}

// ends notes how far that has come, and tells whether it is to end.
func (c *connection) ends(done, of int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.far = Progress{done, of}
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}

// StopCreating ends the copy, the import or the change to several secrets that
// runs, before its next secret, and before the next page of a list that it
// reads. What is on its way to Azure is finished, so that nobody has to wonder
// what has come of it.
func (s *Service) StopCreating() {
	c, err := s.current()
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop == nil { // none has begun in this session
		return
	}
	select {
	case <-c.stop: // they have asked already, or that one is over
	default:
		close(c.stop)
	}
}

// Creating tells how far the copy, the import or the change to several
// secrets has come that runs.
func (s *Service) Creating() Progress {
	c, err := s.current()
	if err != nil {
		return Progress{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.far
}

// few lists the first names of what the user only has to know about.
func few(names []string) string {
	const most = 3
	if more := len(names) - most; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), more)
	}
	return strings.Join(names, ", ")
}

// copies reads the lists of both vaults, and no value. The names are as the
// vault from spells them. Only those in there and kept are the ones that the
// secrets would have in the vault to. With an error it tells which of the two
// vaults has not answered. Between two lists, and between two pages of each,
// it looks whether the user has asked for an end, and reads nothing more
// then: its error is azure.ErrStopped.
func (c *connection) copies(ctx context.Context, from string, names []string, to, as string) (copies, string, error) {
	var found copies
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[strings.ToLower(name)] = true
	}
	ours, err := c.azure.Secrets(ctx, from)
	if err != nil {
		return found, from, err
	}
	var can []azure.Item
	for _, i := range ours {
		switch key := strings.ToLower(i.Name); {
		case !wanted[key]:
			continue
		case i.Enabled && !i.Managed:
			can = append(can, i)
		default:
			found.left = append(found.left, i.Name)
		}
		delete(wanted, strings.ToLower(i.Name))
	}
	for _, name := range names {
		if key := strings.ToLower(name); wanted[key] {
			found.missing = append(found.missing, name)
			delete(wanted, key)
		}
	}

	// If nobody knows what the other vault has, nothing goes there.
	theirs, err := c.azure.Secrets(ctx, to)
	if err != nil {
		return found, to, err
	}
	taken, deleted := map[string]bool{}, map[string]bool{}
	for _, i := range theirs {
		taken[strings.ToLower(i.Name)] = true
	}
	// Not every vault has these, and Azure would refuse the names anyway. A
	// vault that does not answer is another matter, and so is a list that
	// goes on and on, or that the session ends.
	gone, err := c.azure.DeletedItems(azure.ForChange(ctx), to, azure.Secret)
	if azure.Late(err) || azure.Endless(err) || errors.Is(err, azure.ErrStopped) || azure.Over(err) {
		return found, to, err
	}
	for _, d := range gone {
		deleted[strings.ToLower(d.Name)] = true
	}
	for _, i := range can {
		switch there := cmp.Or(as, i.Name); {
		case taken[strings.ToLower(there)]:
			found.there = append(found.there, there)
		case deleted[strings.ToLower(there)]:
			found.kept = append(found.kept, there)
		default:
			found.fresh = append(found.fresh, i.Name)
			if i.Expires != nil && !i.Expires.After(time.Now()) {
				found.expired = append(found.expired, i.Name)
			}
		}
	}
	return found, "", nil
}

// secrets lists all secrets of a vault, for what only reads and ends when the
// window gives up on it. What changes something afterwards has an end of its
// own for that list, in azure.Client.Secrets.
func (c *connection) secrets(ctx context.Context, vault string) ([]azure.Item, error) {
	list, err := c.azure.List(vault, azure.Secret)
	var all []azure.Item
	for err == nil && list.More() {
		var page []azure.Item
		page, err = list.Next(ctx)
		all = append(all, page...)
	}
	return all, err
}
