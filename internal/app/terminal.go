package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// OpenTerminal opens the system's own terminal in a new window, with the
// vault's name, its subscription and the tenant of the session in three
// variables, and returns the names of those that it has set. The window names
// the vault and nothing else: no program, no argument, no folder and no value.
// The subscription is the one in Azure's list, so a vault that Azure does not
// list gets none. Where that list has not come, nobody knows whether the
// vault has one there, and no terminal opens: az in a terminal without the
// variable goes by a subscription of its own choice. See located. Nothing
// changes in Azure, so nobody is asked. A page that has gone wrong can ask
// again and again, so few terminals open: see mayOpenTerminal.
func (s *Service) OpenTerminal(ctx context.Context, vault string) ([]string, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	v := terminal.Values{Vault: strings.ToLower(vault), Tenant: string(c.session.Tenant)}
	listed, ok, err := s.located(ctx, c, vault, fmt.Sprintf("Strongroom does not know the subscription of %q and has opened no terminal", vault))
	if err != nil {
		return nil, err
	}
	if ok {
		v.Vault, v.Subscription = listed.Name, listed.SubscriptionID
	}
	if err := s.mayOpenTerminal(); err != nil {
		return nil, s.fail(c, err)
	}
	names, err := s.o.OpenTerminal(v)
	return names, s.fail(c, err)
}

// mayOpenTerminal counts a terminal that opens now, or says how long to wait:
// at most one opens in a second and five in a minute, for all vaults together.
// One that does not open counts as well, because a program has run for it.
func (s *Service) mayOpenTerminal() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.started = slices.DeleteFunc(s.started, func(at time.Time) bool { return now.Sub(at) >= time.Minute })
	if n := len(s.started); n > 0 && now.Sub(s.started[n-1]) < time.Second {
		return errors.New("a terminal was opened less than a second ago, so wait a moment and try again")
	}
	if len(s.started) >= 5 {
		wait := "1 second"
		if seconds := (time.Minute - now.Sub(s.started[0]) + time.Second - 1) / time.Second; seconds > 1 {
			wait = fmt.Sprintf("%d seconds", seconds)
		}
		return fmt.Errorf("five terminals were opened within a minute, so wait %s and try again", wait)
	}
	s.started = append(s.started, now)
	return nil
}
