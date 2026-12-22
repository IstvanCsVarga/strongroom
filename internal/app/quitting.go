package app

import "fmt"

// MayQuit tells whether Strongroom may quit now, or close its window, which
// comes to the same. While a copy or an import creates secrets it may not, nor
// while several are deleted or switched on or off: that would cut off the
// secret that is on its way, and what there is to say about the others would
// be gone. So the user is asked then, and a yes quits.
// MayQuit does not wait for the answer: the system wants to know at once, on
// the thread that has to show the question.
//
// What was let through once is let through from then on. The system asks again
// before it quits after the window has closed, and Strongroom is not to stay
// open without a window, whatever has begun since.
//
// It is no method of Service, because the page could call that.
func MayQuit(s *Service) bool {
	if s.leaving.Load() {
		return true
	}
	q, sent := s.underWay()
	if !sent {
		s.leaving.Store(true)
		return true
	}
	// Another question that is open comes first, and so does this one if it is.
	if s.o.Confirm == nil || !s.asking.TryLock() {
		s.stays()
		return false
	}
	go func() {
		yes := s.o.Confirm(q)
		s.asking.Unlock()
		if !yes {
			s.stays()
			return
		}
		s.leaving.Store(true)
		s.o.Quit()
	}()
	return false
}

// stays is for a try to quit that has come to nothing. Restart may have been
// what tried, and has asked for Strongroom to start again. That is over as
// well: whoever quits later wants it to be gone.
func (s *Service) stays() {
	if s.o.Updates != nil {
		s.o.Updates.StartAgain(false)
	}
}

// underWay tells whether secrets are on their way to Azure, or what there is
// to say about them is still to be told, and what to ask whoever wants to quit
// then. Nothing is on its way before the yes to a copy, an import or a change
// to several secrets, nor after its end.
func (s *Service) underWay() (q Question, sent bool) {
	var far Progress
	var doing, each string
	if c, err := s.current(); err == nil {
		c.mu.Lock()
		far, doing, each = c.far, c.doing, c.each
		c.mu.Unlock()
	}
	switch {
	// All of them were tried: only a deletion of several secrets comes here,
	// while it waits until Azure has finished. Nothing is on its way then.
	case far.Of != 0 && far.Done == far.Of:
		return Question{
			"Quit while Strongroom waits for Azure?",
			"Every secret was tried, and none is on its way. Strongroom only waits until Azure has finished deleting them. If it quits now, the list of what was deleted is lost, and the vault can show deleted secrets for a while.\nStop ends the wait, and keeps the list.",
			"Quit",
		}, true
	case far.Of != 0:
		return Question{
			"Quit while secrets are " + doing + "?",
			fmt.Sprintf("%d of %d so far. If Strongroom quits now, the secret that is on its way may be %s or not, and the list of what was %s is lost.\nStop ends it after that secret, and keeps the list.", far.Done, far.Of, each, doing),
			"Quit",
		}, true
	// Whoever has signed out or signed in again has left a copy, an import or a
	// change to several secrets behind. It ends before its next secret, but the
	// one that it has sent is still on its way. How far it has come, what it was
	// and the way to stop it are for the session of the moment, so this question
	// has none of them.
	case s.sending.Load() > 0:
		return Question{
			"Quit while a secret is on its way?",
			"A copy, an import or a change of several secrets from before you signed out or signed in to something else has one more secret on its way. If Strongroom quits now, nobody knows what has come of that secret.",
			"Quit",
		}, true
	}
	return Question{}, false
}
