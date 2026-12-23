package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// Changed is what has come of secrets that were to be deleted, or switched on
// or off. Each of them is in one of the lists, or it is the one in Failed.
type Changed struct {
	Done      []string `json:"done"`      // deleted, or switched on or off
	Already   []string `json:"already"`   // switched as they were to be
	Managed   []string `json:"managed"`   // a certificate's
	Unkept    []string `json:"unkept"`    // not deleted, because they could not be brought back
	Meanwhile []string `json:"meanwhile"` // not as the question had them any more, so left as they are
	Tied      []string `json:"tied"`      // not switched: their two newest versions are from the same second, so nobody can tell which is the current one
	Missing   []string `json:"missing"`   // not in the vault
	Rest      []string `json:"rest"`      // not tried, because it has ended before
	// Problem is why it has ended early, if it is not that the user wanted it
	// to, and Failed the secret that it is about. Without a clear answer from
	// Azure that one may have been changed. Whoever has signed in to something
	// else meanwhile has no trouble with a secret.
	Failed  string   `json:"failed"`
	Problem *Problem `json:"problem"`
}

// oneYes is how many secrets one yes can be for. The question names each of
// them, so that whoever says yes has had every name to read, and a dialog of
// the system is no place for a list without an end.
const oneYes = 50

// several is one way to change several secrets of a vault.
type several struct {
	doing string // what happens to them, in a word, as begin takes it
	does  string // what Strongroom does to them, for a sentence about that
	// stays puts a secret that the vault lists into the list of those that are
	// left as they are, and tells whether it has.
	stays func(azure.Item, *Changed) bool
	asks  func(can []azure.Item, left *Changed) Question
	// sends changes one secret, if it is still as the question had it.
	sends func(ctx context.Context, a *azure.Client, asked azure.Item) error
	// waits is for what Azure has still to finish, and may be nil. It asks
	// wanted before each look whether to go on.
	waits func(ctx context.Context, a *azure.Client, done []string, wanted func() bool)
}

// DeleteSecrets deletes secrets with all their versions, if the user says yes.
// It returns nil if they don't. A secret that could not be brought back stays,
// and so does one that belongs to a certificate. The window sends names and
// gets names: no value has any part in it.
//
// Giving up on this call would cut off a change that is on its way, and lose
// what was done. So the window asks for an end with StopCreating instead.
func (s *Service) DeleteSecrets(ctx context.Context, vault string, names []string) (*Changed, error) {
	return s.several(ctx, vault, names, several{
		doing: "deleted",
		does:  "deletes",
		stays: func(i azure.Item, left *Changed) bool {
			switch {
			case i.Managed:
				left.Managed = append(left.Managed, i.Name)
			case !i.Recovery().Possible:
				left.Unkept = append(left.Unkept, i.Name)
			default:
				return false
			}
			return true
		},
		asks: func(can []azure.Item, left *Changed) Question {
			q := Question{fmt.Sprintf("Delete %d secrets?", len(can)), "In " + vault + ", each with all its versions: " + strings.Join(namesOf(can), ", ") + ".\nEverything that reads these secrets stops working.", "Delete"}
			it := "they"
			if len(can) == 1 {
				q.Title, q.Text, it = "Delete "+can[0].Name+"?", "In "+vault+", with all its versions. Everything that reads this secret stops working.", "it"
			}
			// Azure keeps all secrets of a vault for the same time. If it does not
			// say for how long for one of them, the question does not either.
			days := can[0].Recovery().Days
			for _, i := range can {
				days = min(days, i.Recovery().Days)
			}
			if days > 0 {
				q.Text += fmt.Sprintf("\nFor %d days %s can be brought back.", days, it)
			} else {
				q.Text += "\nFor some time " + it + " can be brought back."
			}
			q.Text += behind("Left out, because they belong to a certificate", left.Managed) + behind("Left out, because they could not be brought back", left.Unkept)
			return q
		},
		sends: func(ctx context.Context, a *azure.Client, asked azure.Item) error {
			return a.DeleteListed(ctx, vault, asked)
		},
		waits: func(ctx context.Context, a *azure.Client, done []string, wanted func() bool) {
			a.Settled(ctx, vault, done, wanted)
		},
	})
}

// EnableSecrets switches the current version of secrets on or off, if the user
// says yes. It returns nil if they don't. Nothing else about a secret is sent,
// and its other versions stay as they are. A secret that is switched so already
// stays, and so does one that belongs to a certificate. The window sends names
// and gets names: no value has any part in it.
//
// It is stopped as DeleteSecrets is.
func (s *Service) EnableSecrets(ctx context.Context, vault string, names []string, enabled bool) (*Changed, error) {
	to, then := "on", "everything that may read these secrets can do so again"
	if !enabled {
		to, then = "off", "everything that reads these secrets stops working"
	}
	return s.several(ctx, vault, names, several{
		doing: "switched " + to,
		does:  "switches " + to,
		stays: func(i azure.Item, left *Changed) bool {
			switch {
			case i.Managed:
				left.Managed = append(left.Managed, i.Name)
			case i.Enabled == enabled:
				left.Already = append(left.Already, i.Name)
			default:
				return false
			}
			return true
		},
		asks: func(can []azure.Item, left *Changed) Question {
			q := Question{fmt.Sprintf("Switch %s %d secrets?", to, len(can)), "In " + vault + ": " + strings.Join(namesOf(can), ", ") + ".\nThe current version of each is switched " + to + ", so " + then + ". Their other versions stay as they are.", "Switch " + to}
			if len(can) == 1 {
				q.Title = "Switch " + to + " " + can[0].Name + "?"
				q.Text = "In " + vault + ".\nIts current version is switched " + to + ", so " + strings.Replace(then, "these secrets", "this secret", 1) + ". Its other versions stay as they are."
			}
			q.Text += behind("Already switched "+to+", and left as they are", left.Already) + behind("Left out, because they belong to a certificate", left.Managed)
			return q
		},
		sends: func(ctx context.Context, a *azure.Client, asked azure.Item) error {
			return a.Enable(ctx, vault, asked, enabled)
		},
	})
}

// several changes secrets of a vault in one of the ways, one after the other,
// after one yes for all of them. More than oneYes that could be changed are an
// error, and nobody is asked. It stops at the first trouble. That is also an
// answer that is not clear: the next one could go the same way, and nobody
// would know what has come of any of them.
func (s *Service) several(ctx context.Context, vault string, names []string, how several) (*Changed, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	ctx, err = c.begin(ctx, how.doing, how.doing)
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer c.end()
	// Nobody can give up on this. So if the session has to ask Azure for its
	// list of vaults first, it waits two minutes at most for that: see
	// azure.Wait.
	err = s.may(azure.ForChange(ctx), c, vault)
	// Whoever has stopped it meanwhile waits for no list: a stop ends that
	// wait, and it is looked at between two pages of the list of the vault.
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

	left, can, err := c.sorted(ctx, vault, names, how.stays)
	if errors.Is(err, azure.ErrStopped) {
		return nil, nil
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	if len(can) == 0 {
		return left, nil
	}
	if len(can) > oneYes {
		return nil, s.fail(c, fmt.Errorf("Strongroom %s at most %d secrets at a time, so that its question can name each of them", how.does, oneYes))
	}
	if c.ends(0, 0) {
		return nil, nil
	}
	if yes, err := s.confirmed(ctx, c, how.asks(can, left)); !yes || err != nil {
		return nil, s.fail(c, err)
	}

	// The yes was for these secrets as they were. A dialog can stay open for
	// long, so the vault is looked at once more.
	asked := map[string]azure.Item{}
	for _, i := range can {
		asked[i.Name] = i
	}
	done, now, err := c.sorted(ctx, vault, names, how.stays)
	if errors.Is(err, azure.ErrStopped) { // as before the first secret: none was tried
		left.Rest = namesOf(can)
		return left, nil
	}
	if azure.Over(err) { // or the session was over by then, as before a secret
		left.Rest, left.Problem = namesOf(can), s.explain(c, errMeanwhile, "")
		return left, nil
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	var todo []string
	for _, i := range now {
		if was, ok := asked[i.Name]; ok && was.Created.Equal(i.Created) && was.Updated.Equal(i.Updated) && was.Enabled == i.Enabled && was.Recovery() == i.Recovery() {
			todo = append(todo, i.Name)
		} else {
			done.Meanwhile = append(done.Meanwhile, i.Name)
		}
	}
	for n, name := range todo {
		if c.ends(n, len(todo)) {
			done.Rest = todo[n:]
			break
		}
		if now, _ := s.current(); now != c {
			done.Rest, done.Problem = todo[n:], s.explain(c, errMeanwhile, "")
			break
		}
		s.sending.Add(1)
		err := how.sends(ctx, c.azure, asked[name])
		s.sending.Add(-1)
		// A stop while it was looked at, or when its change was about to
		// leave: nothing was sent for this one.
		if errors.Is(err, azure.ErrStopped) {
			done.Rest = todo[n:]
			break
		}
		// Or the session was over before this one left, as before a secret.
		if azure.Over(err) {
			done.Rest, done.Problem = todo[n:], s.explain(c, errMeanwhile, "")
			break
		}
		// A secret can have changed since the list was read, and a long run takes
		// its time. Nobody has said yes to what it is by now.
		var stays *azure.NotChanged
		errors.As(err, &stays)
		switch p := s.explain(c, err, ""); {
		case p == nil:
			done.Done = append(done.Done, name)
		case stays != nil && stays.Managed:
			done.Managed = append(done.Managed, name)
		case stays != nil && stays.Already:
			done.Already = append(done.Already, name)
		case stays != nil && stays.Meanwhile:
			done.Meanwhile = append(done.Meanwhile, name)
		case stays != nil && stays.Tied:
			done.Tied = append(done.Tied, name)
		case p.Reason == azure.NotFound:
			done.Missing = append(done.Missing, name)
		default:
			done.Failed, done.Problem = name, p
			done.Rest = append(done.Rest, todo[n+1:]...)
		}
		if done.Problem != nil {
			break
		}
	}
	// After trouble the window is to hear of it at once. Nobody waits for a
	// vault that they have left, and a stop ends the wait as it ends the run.
	if how.waits != nil && len(done.Done) > 0 && done.Problem == nil {
		how.waits(ctx, c.azure, done.Done, func() bool {
			now, _ := s.current()
			return now == c && !c.ends(len(todo), len(todo))
		})
	}
	return done, nil
}

// sorted reads the list of a vault, and no value. It tells which of the named
// secrets can be changed, and has the others in the lists that say why not.
// The names are as the vault spells them, and each one comes once.
func (c *connection) sorted(ctx context.Context, vault string, names []string, stays func(azure.Item, *Changed) bool) (*Changed, []azure.Item, error) {
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[strings.ToLower(name)] = true
	}
	all, err := c.azure.Secrets(ctx, vault)
	if err != nil {
		return nil, nil, err
	}
	left, can := &Changed{}, []azure.Item(nil)
	for _, i := range all {
		if key := strings.ToLower(i.Name); wanted[key] {
			if !stays(i, left) {
				can = append(can, i)
			}
			delete(wanted, key)
		}
	}
	for _, name := range names {
		if key := strings.ToLower(name); wanted[key] {
			left.Missing = append(left.Missing, name)
			delete(wanted, key)
		}
	}
	return left, can, nil
}

// namesOf lists the names of items.
func namesOf(items []azure.Item) []string {
	names := make([]string, len(items))
	for n, i := range items {
		names[n] = i.Name
	}
	return names
}

// behind says in a question which secrets stay as they are, and why. What the
// vault does not have is not in the question: the page could have made it up.
func behind(why string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\n%s: %d (%s).", why, len(names), few(names))
}
