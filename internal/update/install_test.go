package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// file adds a file to a signed release.
func (g *github) file(t *testing.T, by owner, version, name, content string) {
	t.Helper()
	list := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(content)), name)
	if g.files == nil {
		g.files = map[string]string{}
	}
	g.latest = version
	g.files["v"+version+"/SHA256SUMS"] = list
	g.files["v"+version+"/SHA256SUMS.sig"] = by.sign(t, namespace, list)
	g.files["v"+version+"/"+name] = content
}

func newer(t *testing.T, u *Updater) *Release {
	t.Helper()
	r, err := u.Newer(t.Context(), "2.0.0")
	if err != nil || r == nil {
		t.Fatalf("found %v, %v", r, err)
	}
	return r
}

func names(t *testing.T, folder string) []string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
		if path != folder {
			all = append(all, strings.TrimPrefix(path, folder+string(filepath.Separator)))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestDownloadsAreChecked(t *testing.T) {
	const path = "v2.1.0/Strongroom-2.1.0.dmg"
	o := newOwner(t)
	for name, test := range map[string]struct {
		change func(*github)
		ok     bool
	}{
		"as it was published": {func(*github) {}, true},
		"another file":        {func(g *github) { g.files[path] = "a virus" }, false},
		"a part of it":        {func(g *github) { g.files[path] = g.files[path][:5] }, false},
		"more than it":        {func(g *github) { g.files[path] += "a virus" }, false},
		"nothing there":       {func(g *github) { delete(g.files, path) }, false},
		"no network":          {func(g *github) { g.err = errors.New("no network") }, false},
	} {
		g := &github{}
		g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", "the new version")
		u := newUpdater(g, o)
		r := newer(t, u)
		test.change(g)
		to := filepath.Join(t.TempDir(), "file")
		err := u.download(t.Context(), r, "Strongroom-2.1.0.dmg", to)
		if (err == nil) != test.ok {
			t.Errorf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(to); test.ok && string(b) != "the new version" {
			t.Errorf("%s: saved %q", name, b)
		}
	}
	u := newUpdater(&github{}, o)
	if err := u.download(t.Context(), &Release{Version: "2.1.0"}, "Strongroom-2.1.0.dmg", filepath.Join(t.TempDir(), "file")); err == nil {
		t.Error("downloaded a file that nobody has signed")
	}
}

// A copy that cannot replace itself must not try.
func TestPrepareWithoutAPlace(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.publish(t, "2.1.0", o)
	u := newUpdater(g, o)
	r := newer(t, u)
	asked := len(g.asked)
	if err := u.Prepare(t.Context(), r); err == nil || u.CanInstall() || len(g.asked) > asked {
		t.Errorf("got %v after asking %v", err, g.asked[asked:])
	}
	if tried := u.Finish(); tried != "" {
		t.Errorf("installed %q", tried)
	}
}

// Nor has it anything to tidy. On macOS it looked where it was started.
func TestNothingToTidyWithoutAPlace(t *testing.T) {
	left := filepath.Join(t.TempDir(), prefix+"1")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(left))
	u, err := New(nil)
	if err != nil || u.CanInstall() {
		t.Fatal(u.place, err)
	}
	u.Discard()
	if _, err := os.Stat(left); err != nil || u.folder != "" {
		t.Errorf("looked in %q: %v", u.folder, err)
	}
}

// Quitting may come just before that has begun.
func TestPrepareWhenItIsOver(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", "the new version")
	u := newUpdater(g, o)
	r := newer(t, u)
	u.place, u.folder = filepath.Join(t.TempDir(), "Strongroom"), t.TempDir()
	u.Finish()
	asked := len(g.asked)
	if err := u.Prepare(t.Context(), r); err == nil || len(g.asked) > asked {
		t.Errorf("got %v after asking for %v", err, g.asked[asked:])
	}
}

// Getting a file again only helps if it did not arrive.
func TestWhatIsWorthAnotherTry(t *testing.T) {
	const path = "v2.1.0/Strongroom-2.1.0.dmg"
	o := newOwner(t)
	for name, test := range map[string]struct {
		change func(*github)
		again  bool
	}{
		"another file":            {func(g *github) { g.files[path] = "a virus" }, false},
		"nothing for this system": {func(g *github) { g.file(t, o, "2.1.0", "strongroom_2.1.0_amd64.deb", "") }, false},
		"no network":              {func(g *github) { g.err = errors.New("no network") }, true},
		"GitHub in trouble":       {func(g *github) { delete(g.files, path) }, true},
	} {
		g := &github{}
		g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", "the new version")
		u := newUpdater(g, o)
		if name == "nothing for this system" {
			test.change(g)
		}
		r := newer(t, u)
		test.change(g)
		err := u.download(t.Context(), r, "Strongroom-2.1.0.dmg", filepath.Join(t.TempDir(), "file"))
		var unfit *UnfitError
		if err == nil || errors.As(err, &unfit) == test.again {
			t.Errorf("%s: %T %v", name, err, err)
		}
	}
}

// The standard logger writes nothing in Strongroom: see internal/egress. What
// went wrong with a new version is said through a logger that still writes.
func TestAnInstallThatFailsIsSaidOnTheTerminal(t *testing.T) {
	var said bytes.Buffer
	terminal.SetOutput(&said)
	defer terminal.SetOutput(os.Stderr)
	// Nothing is ready where it says, so no system can put it in place.
	u := &Updater{ready: "2.1.0", work: t.TempDir(), place: filepath.Join(t.TempDir(), "Strongroom")}
	if tried := u.Finish(); tried != "2.1.0" || !strings.HasPrefix(said.String(), "could not change to 2.1.0: ") {
		t.Errorf("tried %q and said %q", tried, said.String())
	}
}

// Whoever quits does not want to wait for a download.
func TestFinishEndsADownload(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("nothing is installed here")
	}
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", asset("2.1.0"), "the new version")
	u := newUpdater(g, o)
	r := newer(t, u)
	u.place, u.folder = filepath.Join(t.TempDir(), "Strongroom"), t.TempDir()
	arrived := make(chan struct{})
	g.stall = func(ctx context.Context) {
		close(arrived)
		<-ctx.Done()
	}
	prepared := make(chan error)
	go func() { prepared <- u.Prepare(t.Context(), r) }()
	<-arrived
	start := time.Now()
	u.Finish()
	if err := <-prepared; err == nil {
		t.Error("goes on although the app has quit")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("quitting took %v", took)
	}
	if left := names(t, u.folder); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}
