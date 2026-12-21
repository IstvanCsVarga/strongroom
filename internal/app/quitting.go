package app

import "fmt"

// MayQuit tells whether Strongroom may quit now, or close its window, which
// comes to the same. While a copy or an import creates secrets it may not:
// that would cut off the secret that is on its way, and what there is to say
// about the others would be gone. So the user is asked then, and a yes quits.
// MayQuit does not wait for the answer: the system wants to know at once, on
// the thread that has to show the question.
//
// It is no method of Service, because the page could call that.
func MayQuit(s *Service) bool {
	c, err := s.current()
	if err != nil || s.leaving.Load() {
		return true
	}
	c.mu.Lock()
	far, doing := c.far, c.doing
	c.mu.Unlock()
	if far.Of == 0 { // nothing is on its way before the yes to it, nor after its end
		return true
	}
	q := Question{
		"Quit while secrets are " + doing + "?",
		fmt.Sprintf("%d of %d so far. If Strongroom quits now, the secret that is on its way may be created or not, and the list of what was %s is lost.\nStop ends it after that secret, and keeps the list.", far.Done, far.Of, doing),
		"Quit",
	}
	// Another question that is open comes first, and so does this one if it is.
	if s.o.Confirm == nil || !s.asking.TryLock() {
		return false
	}
	go func() {
		yes := s.o.Confirm(q)
		s.asking.Unlock()
		if yes {
			s.leaving.Store(true)
			s.o.Quit()
		}
	}()
	return false
}
