package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// OpenTerminal opens the system's own terminal in a new window, with the
// vault's name, its subscription and the tenant of the session in three
// variables, and returns the names of those that it has set. The window names
// the vault and nothing else: no program, no argument, no folder and no value.
// The subscription is the one in Azure's list, so a vault that Azure does not
// list gets none. Nothing changes in Azure, so nobody is asked. At most one
// terminal opens in a second, so that a page that has gone wrong cannot fill
// the screen with them.
func (s *Service) OpenTerminal(ctx context.Context, vault string) ([]string, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	v := terminal.Values{Vault: strings.ToLower(vault), Tenant: string(c.session.Tenant)}
	if listed, ok := c.listed(vault); ok {
		v.Vault, v.Subscription = listed.Name, listed.SubscriptionID
	}
	s.mu.Lock()
	soon := time.Since(s.started) < time.Second
	if !soon {
		s.started = time.Now() // also if it does not open: a program has run for it
	}
	s.mu.Unlock()
	if soon {
		return nil, s.fail(c, errors.New("a terminal was opened less than a second ago, so wait a moment and try again"))
	}
	names, err := s.o.OpenTerminal(v)
	return names, s.fail(c, err)
}
