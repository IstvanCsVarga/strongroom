package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// A look into all vaults shows up in the log of each one, and some companies
// watch those. So it asks only a few at the same time, and the window gets
// only the first of what a search finds.
const (
	vaultsAtOnce = 4
	mostFound    = 200
)

var kinds = []azure.Kind{azure.Secret, azure.Key, azure.Certificate}

// Look is how far Strongroom has come with asking the vaults what they hold.
type Look struct {
	Running bool `json:"running"`
	Asked   int  `json:"asked"`  // vaults that are done with, whether they answered or refused
	Vaults  int  `json:"vaults"` // how many Azure has listed for it
	// At is when it ended or was stopped: nil while it runs, and if there was
	// none yet.
	At      *time.Time `json:"at"`
	Refused []Refusal  `json:"refused"`
}

// Refusal is a kind of thing that a vault did not list, or not to the end.
type Refusal struct {
	Vault   string     `json:"vault"`
	Kind    azure.Kind `json:"kind"`
	Problem *Problem   `json:"problem"`
}

// Found is something that a look has found in a vault.
type Found struct {
	Vault   string     `json:"vault"`
	Kind    azure.Kind `json:"kind"`
	Name    string     `json:"name"`
	Expires *time.Time `json:"expires"`
	Enabled bool       `json:"enabled"`
}

// Expiry is what a search in all vaults can be narrowed down to. Empty stands
// for everything.
type Expiry string

const (
	Expired     Expiry = "expired" // its date has passed
	ExpiresSoon Expiry = "soon"    // will expire within the time that soon is
	NoExpiry    Expiry = "none"    // has no date at all
)

// soon is how long before its end something expires soon. A vault's list in the
// window warns of the same days: validity in frontend/src/format.ts.
const soon = 30 * 24 * time.Hour

// Matches are the first of the things that match, and how many there are.
type Matches struct {
	Items []Found `json:"items"`
	Total int     `json:"total"`
}

// LookInside asks every vault that Azure lists what it holds, through the lists
// that a vault's view reads as well. Those carry names, dates and tags, and
// never a value. Of each thing Go keeps the vault's name, the kind, the name,
// when it expires and whether it is enabled, in place of what the last look has
// found, until the session ends and in no file.
//
// The window says how many vaults it has told the user of, and takes no names.
// LookInside returns how many Azure lists now. If that is another number, it has
// asked none of them. Two looks never run at the same time, and one ends early
// if the window gives up on it.
func (s *Service) LookInside(ctx context.Context, told int) (int, error) {
	c, err := s.current()
	if err != nil {
		return 0, err
	}
	if !s.inside.TryLock() {
		return 0, s.fail(c, errors.New("Strongroom is already looking inside the vaults"))
	}
	defer s.inside.Unlock()
	// Whoever has signed in again meanwhile has the last look, which is not this one.
	gone := errors.New("you have signed in again or signed out since, so this look has ended")
	// If Azure does not even say which vaults there are, what the last look has
	// found is worth more than nothing.
	vaults, err := c.listVaults(ctx)
	if err == errMeanwhile {
		err = gone
	}
	if err != nil {
		return 0, s.fail(c, err)
	}
	if len(vaults) != told {
		return len(vaults), nil
	}
	c.mu.Lock()
	c.look, c.found = Look{Running: true, Vaults: len(vaults)}, nil
	c.mu.Unlock()

	var wg sync.WaitGroup
	free := make(chan bool, vaultsAtOnce)
	for _, v := range vaults {
		free <- true
		wg.Go(func() {
			defer func() { <-free }()
			s.lookInto(ctx, c, v.Name)
		})
	}
	wg.Wait()
	at := time.Now()
	c.mu.Lock()
	c.look.Running, c.look.At = false, &at
	c.mu.Unlock()
	if now, _ := s.current(); now != c {
		return 0, s.fail(c, gone)
	}
	return len(vaults), nil
}

// lookInto lists what a vault holds, one page after the other, and keeps the
// kinds and the names, with when each thing expires and whether it is enabled.
func (s *Service) lookInto(ctx context.Context, c *connection, vault string) {
	// Like everything that contacts a vault. This also ends the look with the
	// session, and when the window gives up.
	may := func() bool {
		now, err := s.with(ctx, vault)
		return err == nil && now == c && ctx.Err() == nil
	}
	var items []azure.Item
	var refused []Refusal
	for n, kind := range kinds {
		list, err := c.azure.List(vault, kind)
		for err == nil && list.More() {
			if !may() {
				return
			}
			var page []azure.Item
			page, err = list.Next(ctx)
			items = append(items, page...)
		}
		if err == nil {
			continue
		}
		if !may() {
			return // which is not the vault's doing
		}
		p := s.explain(c, err, "")
		refused = append(refused, Refusal{vault, kind, p})
		// Each kind has its own role, and its own permission in a policy. Whatever
		// else keeps a vault from answering would only do so again.
		if p.Reason != azure.NoRole && p.Reason != azure.NoPolicy {
			for _, rest := range kinds[n+1:] {
				refused = append(refused, Refusal{vault, rest, p})
			}
			break
		}
	}
	// Azure keeps a secret and a key for each certificate. One of the three
	// stands for them: the certificate, or its secret if the vault has not listed
	// the certificates, or else its key. They come in the order of the kinds.
	stands := map[string]azure.Kind{}
	for _, i := range items {
		if i.Kind == azure.Certificate || i.Managed && stands[i.Name] == "" {
			stands[i.Name] = i.Kind
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, i := range items {
		if !i.Managed || stands[i.Name] == i.Kind {
			c.found = append(c.found, Found{vault, i.Kind, i.Name, i.Expires, i.Enabled})
		}
	}
	c.look.Asked++
	c.look.Refused = append(c.look.Refused, refused...)
}

// Looked tells how far the look has come, or what the last one has come to.
func (s *Service) Looked() Look {
	c, err := s.current()
	if err != nil {
		return Look{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	look := c.look
	// Vaults answer in any order.
	look.Refused = slices.SortedStableFunc(slices.Values(look.Refused), func(a, b Refusal) int { return strings.Compare(a.Vault, b.Vault) })
	return look
}

// FindInside searches the names of what the last look has found, or of what the
// one that runs has found so far, among what expiry asks for. What has expired
// and what expires soon come in the order of the dates, the nearest to now
// first, because the window only gets the first of them. It never asks Azure.
func (s *Service) FindInside(query string, o search.Options, expiry Expiry) (Matches, error) {
	c, err := s.current()
	if err != nil {
		return Matches{}, err
	}
	now := time.Now()
	var wanted func(Found) bool
	switch expiry {
	case "":
		wanted = func(Found) bool { return true }
	case Expired:
		wanted = func(i Found) bool { return i.Expires != nil && !i.Expires.After(now) }
	case ExpiresSoon:
		wanted = func(i Found) bool { return i.Expires != nil && i.Expires.After(now) && i.Expires.Before(now.Add(soon)) }
	case NoExpiry:
		wanted = func(i Found) bool { return i.Expires == nil }
	default:
		return Matches{}, s.fail(c, fmt.Errorf("there is no choice %q", expiry))
	}
	c.mu.Lock()
	all := slices.DeleteFunc(slices.Clone(c.found), func(i Found) bool { return !wanted(i) })
	c.mu.Unlock()
	texts := make([][]string, len(all))
	for n, i := range all {
		texts[n] = []string{i.Name}
	}
	positions, err := search.Find(texts, query, o)
	if err != nil {
		return Matches{}, s.fail(c, err)
	}
	items := make([]Found, len(positions))
	for n, at := range positions {
		items[n] = all[at]
	}
	slices.SortFunc(items, func(a, b Found) int {
		nearest := 0
		switch expiry {
		case Expired:
			nearest = b.Expires.Compare(*a.Expires)
		case ExpiresSoon:
			nearest = a.Expires.Compare(*b.Expires)
		}
		return cmp.Or(nearest, strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Vault, b.Vault), slices.Index(kinds, a.Kind)-slices.Index(kinds, b.Kind))
	})
	return Matches{items[:min(len(items), mostFound)], len(items)}, nil
}
