package app

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/update"
)

// page is where releases come from. It counts how often somebody asks.
type page struct {
	latest string
	err    error
	asked  int
	from   string // the version that asked

	fixed     bool // this copy cannot replace itself
	broken    error
	slow      bool // downloads take for ever
	prepared  []string
	ready     string
	discarded int
	again     bool
}

func (p *page) CanInstall() bool { return !p.fixed }

func (p *page) Prepare(ctx context.Context, r *update.Release) error {
	p.prepared = append(p.prepared, r.Version)
	if p.slow {
		<-ctx.Done()
		return ctx.Err()
	}
	if p.broken == nil {
		p.ready = r.Version
	}
	return p.broken
}

func (p *page) Discard()              { p.ready = ""; p.discarded++ }
func (p *page) StartAgain(again bool) { p.again = again }

func (p *page) Finish() string {
	version := p.ready
	p.ready = ""
	return version
}

func (p *page) Newer(ctx context.Context, current string) (*update.Release, error) {
	p.asked++
	p.from = current
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.err != nil || p.latest == "" {
		return nil, p.err
	}
	return &update.Release{Version: p.latest}, nil
}

func withUpdates(t *testing.T, saved string, p *page) *fixture {
	t.Helper()
	f := start(t, saved)
	f.o.Updates = p
	f.o.Quit = func() { f.quits++ }
	return f
}

func TestUpdate(t *testing.T) {
	p := &page{latest: "2.1.0"}
	f := withUpdates(t, "", p) // nobody has to be signed in
	if u := f.Update(t.Context()); u != (Update{Version: "2.1.0"}) || p.from != "2.0.0" {
		t.Errorf("got %+v for version %q", u, p.from)
	}
	if err := f.ShowUpdate(); err != nil || len(f.opened) != 1 || f.opened[0] != "https://github.com/IstvanCsVarga/strongroom/releases/tag/v2.1.0" {
		t.Errorf("opened %v, %v", f.opened, err)
	}
}

// The window may ask as often as it likes, and a computer may sleep for days.
func TestUpdateAsksOnceADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{}
		f := withUpdates(t, "", p)
		ask := func(want int, version string) {
			t.Helper()
			if u := f.Update(t.Context()); p.asked != want || u.Version != version || (u.Problem != nil) != (p.err != nil) {
				t.Errorf("asked %d times, want %d; got %+v", p.asked, want, u)
			}
		}
		ask(1, "")
		p.latest = "2.1.0"
		time.Sleep(23 * time.Hour)
		ask(1, "")
		time.Sleep(2 * time.Hour)
		ask(2, "2.1.0")
		ask(2, "2.1.0")
		time.Sleep(25 * time.Hour)
		p.err = errors.New("no network")
		ask(3, "2.1.0") // what it knows is still true
		ask(3, "2.1.0")
		time.Sleep(time.Hour)
		p.err = nil
		ask(4, "2.1.0")
	})
}

func TestUpdateNotWanted(t *testing.T) {
	p := &page{latest: "2.1.0"}
	f := withUpdates(t, `{"updates":"off"}`, p)
	if u := f.Update(t.Context()); u != (Update{}) || p.asked > 0 {
		t.Errorf("got %+v after asking %d times", u, p.asked)
	}
	// Somebody who looks by hand does want to know.
	if u := f.LookForUpdate(t.Context()); u != (Update{Version: "2.1.0"}) {
		t.Errorf("got %+v", u)
	}
	if u := f.Update(t.Context()); u.Version != "" {
		t.Errorf("still says that %s is out", u.Version)
	}
	if err := f.SetUpdates("tell"); err != nil || !strings.Contains(f.saved(t), `"updates": "tell"`) {
		t.Errorf("%v, saved %s", err, f.saved(t))
	}
	if u := f.Update(t.Context()); u.Version != "2.1.0" {
		t.Errorf("got %+v", u)
	}
	if err := f.SetUpdates("sometimes"); err == nil {
		t.Error("accepted a setting that means nothing")
	}
}

func TestLookForUpdate(t *testing.T) {
	p := &page{}
	f := withUpdates(t, "", p)
	for want := 1; want < 4; want++ {
		if u := f.LookForUpdate(t.Context()); u.Problem != nil || p.asked != want {
			t.Errorf("asked %d times, want %d: %+v", p.asked, want, u)
		}
	}
	p.err = &url.Error{Op: "Get", URL: "https://github.com/a/long/address", Err: errors.New("no such host")}
	if u := f.LookForUpdate(t.Context()); u.Problem == nil || u.Problem.Message != "no such host" {
		t.Errorf("got %+v", u)
	}
	// Giving up is no answer, so the next one who wants to know has to ask again.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f = withUpdates(t, "", &page{latest: "2.1.0"})
	f.Update(ctx)
	if u := f.Update(t.Context()); u != (Update{Version: "2.1.0"}) {
		t.Errorf("got %+v", u)
	}
}

// Nothing is installed unless the user wants that, once or always. The app never
// quits by itself, because somebody may be in the middle of something.
func TestInstallUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0"}
		f := withUpdates(t, "", p)
		if f.InstallUpdate(t.Context()) == nil || f.Restart() == nil {
			t.Error("did something before there was anything to install")
		}
		f.Update(t.Context())
		if len(p.prepared) > 0 || f.Restart() == nil {
			t.Errorf("downloaded %v, which nobody has asked for", p.prepared)
		}
		p.broken = errors.New("the disk is full")
		if err := f.InstallUpdate(t.Context()); err == nil || err.Error() != "the disk is full" || f.Restart() == nil {
			t.Errorf("got %v", err)
		}
		p.broken = nil
		if err := f.InstallUpdate(t.Context()); err != nil {
			t.Error(err)
		}
		time.Sleep(25 * time.Hour)
		if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Ready: true}) || f.quits > 0 || p.again {
			t.Errorf("got %+v, and quit %d times", u, f.quits)
		}
		if err := f.Restart(); err != nil || f.quits != 1 || !p.again {
			t.Errorf("got %v, and quit %d times", err, f.quits)
		}
	})
}

func TestInstallUpdateGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0", slow: true}
		f := withUpdates(t, "", p)
		f.Update(t.Context())
		got := make(chan error)
		go func() { got <- f.InstallUpdate(t.Context()) }()
		synctest.Wait()
		// That page is from before, so there is no need to wait for it.
		if err := f.ShowUpdate(); err != nil || len(f.opened) != 1 {
			t.Errorf("opened %v, %v", f.opened, err)
		}
		if err := f.SetUpdates("install"); err != nil {
			t.Error(err)
		}
		if err := <-got; err != nil { // the user has not failed at anything
			t.Error(err)
		}
		p.slow = false
		if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Ready: true}) {
			t.Errorf("got %+v", u)
		}
	})
}

// What the window says is out is what gets installed, or nothing.
func TestUpdateThatWasWithdrawn(t *testing.T) {
	for _, now := range []string{"", "2.2.0"} {
		p := &page{latest: "2.1.0"}
		f := withUpdates(t, "", p)
		f.Update(t.Context())
		if err := f.InstallUpdate(t.Context()); err != nil {
			t.Fatal(err)
		}
		p.latest = now
		if u := f.LookForUpdate(t.Context()); u != (Update{Version: now}) || p.ready != "" {
			t.Errorf("says %+v, and would install %q", u, p.ready)
		}
	}
}

// The app is gone when it turns out that installing did not work, and so is
// whoever could be told.
func TestUpdateThatDidNotWork(t *testing.T) {
	p := &page{latest: "2.1.0"}
	f := withUpdates(t, `{"updates":"install"}`, p)
	f.Update(t.Context())
	f.o.Close()
	if p.ready != "" || !strings.Contains(f.saved(t), `"tried": "2.1.0"`) {
		t.Errorf("%q is still ready, saved %s", p.ready, f.saved(t))
	}

	p = &page{latest: "2.1.0"}
	f = withUpdates(t, f.saved(t), p)
	if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Tried: true}) || len(p.prepared) > 0 {
		t.Errorf("got %+v after %v", u, p.prepared)
	}
	f.o.Close()
	// Whoever wants to can try it again.
	if err := f.InstallUpdate(t.Context()); err != nil {
		t.Error(err)
	}
	if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Ready: true}) {
		t.Errorf("got %+v", u)
	}
	// The next version may well work.
	p.latest = "2.1.1"
	if u := f.LookForUpdate(t.Context()); u != (Update{Version: "2.1.1", Ready: true}) {
		t.Errorf("got %+v", u)
	}
}

func TestCloseWithoutAnUpdate(t *testing.T) {
	f := withUpdates(t, "{}", &page{})
	f.o.Close()
	f.o.Updates = nil
	f.o.Close()
	if strings.Contains(f.saved(t), "tried") {
		t.Errorf("saved %s", f.saved(t))
	}
}

func TestUpdatesByThemselves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0"}
		f := withUpdates(t, "", p)
		if err := f.SetUpdates("install"); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Ready: true}) || len(p.prepared) != 1 || f.quits > 0 {
				t.Errorf("got %+v after %v, and quit %d times", u, p.prepared, f.quits)
			}
		}
		// A still newer one takes its place.
		p.latest = "2.2.0"
		time.Sleep(25 * time.Hour)
		if u := f.Update(t.Context()); u != (Update{Version: "2.2.0", Ready: true}) || p.ready != "2.2.0" {
			t.Errorf("got %+v with %q", u, p.ready)
		}
		// Whoever changes their mind keeps the version that they have.
		if err := f.SetUpdates("tell"); err != nil || p.ready != "" {
			t.Errorf("got %v, and %q is ready", err, p.ready)
		}
		if u := f.Update(t.Context()); u != (Update{Version: "2.2.0"}) {
			t.Errorf("got %+v", u)
		}
	})
}

// Nobody waits for a download that they do not want any more.
func TestSetUpdatesEndsADownload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0", slow: true}
		f := withUpdates(t, `{"updates":"install"}`, p)
		got := make(chan Update)
		go func() { got <- f.Update(t.Context()) }()
		synctest.Wait()
		if err := f.SetUpdates("tell"); err != nil {
			t.Error(err)
		}
		if u := <-got; u != (Update{Version: "2.1.0"}) {
			t.Errorf("got %+v", u)
		}
		if u := f.Update(t.Context()); u != (Update{Version: "2.1.0"}) || len(p.prepared) != 1 {
			t.Errorf("got %+v after %v", u, p.prepared)
		}
	})
}

func TestUpdatesByThemselvesThatFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0", broken: errors.New("the disk is full")}
		f := withUpdates(t, `{"updates":"install"}`, p)
		u := f.Update(t.Context())
		if u.Version != "2.1.0" || u.Ready || u.Problem == nil || u.Problem.Message != "the disk is full" {
			t.Errorf("got %+v", u)
		}
		f.Update(t.Context())
		if len(p.prepared) != 1 {
			t.Errorf("tried %d times without a break", len(p.prepared))
		}
		p.broken = nil
		time.Sleep(61 * time.Minute)
		if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Ready: true}) {
			t.Errorf("got %+v", u)
		}
	})
}

// Such as one for a later macOS. It would be downloaded every hour for nothing.
func TestUpdatesThatDoNotFit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &page{latest: "2.1.0", broken: &update.UnfitError{Err: errors.New("the new version needs macOS 99.0")}}
		f := withUpdates(t, `{"updates":"install"}`, p)
		if u := f.Update(t.Context()); !u.Tried || u.Ready || u.Problem == nil || u.Problem.Message != "the new version needs macOS 99.0" {
			t.Errorf("got %+v", u)
		}
		time.Sleep(61 * time.Minute)
		if u := f.Update(t.Context()); u != (Update{Version: "2.1.0", Tried: true}) {
			t.Errorf("got %+v", u)
		}
		again := withUpdates(t, f.saved(t), p)
		again.Update(t.Context())
		if len(p.prepared) != 1 {
			t.Errorf("got it %d times", len(p.prepared))
		}
	})
}

func TestUpdatesWhereNothingCanBeInstalled(t *testing.T) {
	p := &page{latest: "2.1.0", fixed: true}
	f := withUpdates(t, `{"updates":"install"}`, p)
	if u := f.Update(t.Context()); u != (Update{Version: "2.1.0"}) || len(p.prepared) > 0 || f.Settings().CanInstall {
		t.Errorf("got %+v after %v", u, p.prepared)
	}
	if !withUpdates(t, "", &page{}).Settings().CanInstall {
		t.Error("nobody can choose it where it would work")
	}
}

func TestShowUpdateWithoutOne(t *testing.T) {
	f := withUpdates(t, "", &page{})
	if err := f.ShowUpdate(); err == nil || len(f.opened) > 0 {
		t.Errorf("opened %v, %v", f.opened, err)
	}
}

// The Microsoft Store brings its copies up to date, after it has tried them.
func TestUpdatesFromTheStore(t *testing.T) {
	p := &page{latest: "2.1.0"}
	f := withUpdates(t, `{"updates":"install"}`, p)
	f.o.FromStore = true
	if u := f.Update(t.Context()); u != (Update{}) {
		t.Errorf("got %+v", u)
	}
	if u := f.LookForUpdate(t.Context()); u != (Update{}) || p.asked > 0 || len(p.prepared) > 0 {
		t.Errorf("got %+v after it has asked %d times", u, p.asked)
	}
	if v := f.Settings(); !v.FromStore || v.CanInstall {
		t.Errorf("the settings say %+v", v)
	}
	if withUpdates(t, "", &page{}).Settings().FromStore {
		t.Error("every copy says that it is from the Store")
	}
}
