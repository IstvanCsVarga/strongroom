package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/IstvanCsVarga/strongroom/internal/update"
)

// Updates finds newer versions and installs them. Package update does it for
// real.
type Updates interface {
	// Newer returns the latest release if it is newer than current, or nil.
	Newer(ctx context.Context, current string) (*update.Release, error)
	CanInstall() bool
	// Prepare gets a release ready, and Discard drops it.
	Prepare(ctx context.Context, r *update.Release) error
	Discard()
	// StartAgain tells whether Finish is to start the app once more.
	StartAgain(again bool)
	// Finish installs what is ready, and returns the version of that.
	Finish() string
}

// Close is the last thing that the app does.
func (o Options) Close() {
	_ = o.Clipboard.Close()
	if o.Updates == nil {
		return
	}
	if version := o.Updates.Finish(); version != "" {
		_ = o.Store.Update(func(v *store.Settings) { v.Tried = version })
	}
}

// Update is what is known about newer versions.
type Update struct {
	Version string   `json:"version"` // the newest one, if it is newer than this one
	Ready   bool     `json:"ready"`   // it is installed when Strongroom quits
	Tried   bool     `json:"tried"`   // that was so the last time, and did not work
	Problem *Problem `json:"problem"` // why the last look found nothing out, or got nothing ready
}

// Update tells whether there is a newer version, unless the user does not want
// to know. The window can call it at any time, because it asks GitHub once a
// day, or after an hour if that did not work.
func (s *Service) Update(ctx context.Context) Update {
	if s.o.Store.Get().Updates == store.NoUpdates {
		return Update{}
	}
	s.looking.Lock()
	defer s.looking.Unlock()
	if time.Now().Before(s.next) {
		return s.known
	}
	return s.look(ctx)
}

// LookForUpdate asks GitHub now, because the user wants to know.
func (s *Service) LookForUpdate(ctx context.Context) Update {
	s.looking.Lock()
	defer s.looking.Unlock()
	return s.look(ctx)
}

// look needs s.looking. Where the organization's rules switch updates off,
// nothing asks GitHub, also not a user who wants to know.
func (s *Service) look(ctx context.Context) Update {
	if s.o.Updates == nil || s.o.FromStore || !s.o.Store.Allows(store.TellUpdates) {
		return Update{}
	}
	ctx, done := s.untilNotWanted(ctx)
	defer done()
	newest, err := s.o.Updates.Newer(ctx, s.o.Version)
	if ctx.Err() != nil {
		return s.known // nobody waits for this any more
	}
	wait := 24 * time.Hour
	if err == nil {
		before, saved := s.known, s.o.Store.Get()
		s.known = Update{}
		s.newest.Store(newest)
		if newest != nil {
			s.known.Version = newest.Version
			s.known.Ready = before.Ready && before.Version == newest.Version
			s.known.Tried = !s.known.Ready && saved.Tried == newest.Version
			// What did not work would not work tomorrow either.
			if s.canInstall() && saved.Updates == store.InstallUpdates && !s.known.Tried {
				err = s.o.Updates.Prepare(ctx, newest)
				s.known.Ready = err == nil
				if unfit := (*update.UnfitError)(nil); errors.As(err, &unfit) {
					s.known.Tried = true
					_ = s.o.Store.Update(func(v *store.Settings) { v.Tried = newest.Version })
				}
			}
		}
		if before.Ready && !s.known.Ready { // it is not the newest, or was withdrawn
			s.o.Updates.Discard()
		}
	}
	if ctx.Err() != nil {
		return s.known
	}
	s.known.Problem = s.explainUpdate(err)
	if err != nil {
		wait = time.Hour
	}
	// Without Round, the time in which a computer sleeps would not count.
	s.next = time.Now().Add(wait).Round(0)
	return s.known
}

// untilNotWanted ends with SetUpdates, which may come in the middle of a long
// download.
func (s *Service) untilNotWanted(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	s.giveUp.Store(&cancel)
	return ctx, cancel
}

func (s *Service) explainUpdate(err error) *Problem {
	if far := (*url.Error)(nil); errors.As(err, &far) {
		err = far.Err // without the long address
	}
	return s.explain(nil, err, "")
}

// canInstall tells whether this copy can replace itself, and may. Where an
// organization has a rule about newer versions, it brings them itself.
func (s *Service) canInstall() bool {
	return s.o.Updates != nil && !s.o.FromStore && s.o.Updates.CanInstall() && s.o.Store.Allows(store.InstallUpdates)
}

// InstallUpdate gets the newest version ready. It takes the place of this one
// when the app quits.
func (s *Service) InstallUpdate(ctx context.Context) error {
	s.looking.Lock()
	defer s.looking.Unlock()
	newest := s.newest.Load()
	if newest == nil || !s.canInstall() {
		return s.fail(nil, errors.New("there is nothing to install"))
	}
	ctx, done := s.untilNotWanted(ctx)
	defer done()
	if err := s.o.Updates.Prepare(ctx, newest); err != nil {
		if ctx.Err() != nil {
			return nil // the user has changed the setting
		}
		return failure{s.explainUpdate(err)}
	}
	s.known = Update{Version: newest.Version, Ready: true}
	return nil
}

// Restart quits the app to install what is ready, and starts it again.
func (s *Service) Restart() error {
	s.looking.Lock()
	defer s.looking.Unlock()
	if !s.known.Ready {
		return s.fail(nil, errors.New("there is nothing to install"))
	}
	s.o.Updates.StartAgain(true)
	s.o.Quit()
	return nil
}

// ShowUpdate shows in the browser what is new.
func (s *Service) ShowUpdate() error {
	newest := s.newest.Load() // without s.looking, which a download can hold for long
	if newest == nil {
		return s.fail(nil, errors.New("there is no newer version"))
	}
	return s.fail(nil, s.o.OpenURL(newest.Page()))
}

// SetUpdates sets what to do about newer versions.
func (s *Service) SetUpdates(what string) error {
	if !slices.Contains(store.Updates, what) {
		return s.fail(nil, fmt.Errorf("there is no setting %q for newer versions", what))
	}
	if !s.o.Store.Allows(what) {
		return s.fail(nil, errors.New("your organization does not allow that setting for newer versions"))
	}
	if err := s.o.Store.Update(func(v *store.Settings) { v.Updates = what }); err != nil {
		return s.fail(nil, err)
	}
	if cancel := s.giveUp.Load(); cancel != nil {
		(*cancel)()
	}
	s.looking.Lock()
	defer s.looking.Unlock()
	if what == store.InstallUpdates {
		s.next = time.Time{} // so that the next look gets it ready
	} else if s.canInstall() {
		s.o.Updates.Discard()
		s.known.Ready = false
	}
	return nil
}
