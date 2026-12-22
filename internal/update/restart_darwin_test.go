package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The test's own program also plays the app, if it is in one. Then it changes
// itself to the latest version, starts again, and says so in a folder that both
// know.
func TestMain(m *testing.M) {
	program, _ := os.Executable()
	resources := filepath.Join(filepath.Dir(filepath.Dir(program)), "Resources")
	notes, err := os.ReadFile(filepath.Join(resources, "test.json"))
	if err != nil {
		os.Exit(m.Run())
	}
	var about played
	if err := json.Unmarshal(notes, &about); err != nil {
		panic(err)
	}
	about.play(program)
}

type played struct {
	Version, Folder string
	Signer          []byte
	Latest          string
	Files           map[string]string // where to find them
}

func (p played) play(program string) {
	say := func(name, text string) { _ = os.WriteFile(filepath.Join(p.Folder, name), []byte(text), 0o600) }
	say("started-"+p.Version, program)
	g := &github{latest: p.Latest, files: map[string]string{}}
	for name, path := range p.Files {
		b, err := os.ReadFile(path)
		if err != nil {
			say("error", err.Error())
			return
		}
		g.files[name] = string(b)
	}
	u := newUpdater(g)
	key, err := ssh.ParsePublicKey(p.Signer)
	if err == nil {
		u.signers = append(u.signers, key)
		u.place = placeOf(program)
		u.folder = folderFor(u.place)
		var r *Release
		if r, err = u.Newer(context.Background(), p.Version); err == nil && r != nil {
			if err = u.Prepare(context.Background(), r); err == nil {
				u.StartAgain(true)
				u.Finish()
			}
		}
	}
	if err != nil {
		say("error", err.Error())
	}
}

// The real thing: macOS starts an app, which replaces itself and starts again.
// Nobody but macOS can say whether an app may do that to itself.
func TestAnAppThatReplacesItself(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("puts an app into Applications and starts it")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	o := newOwner(t)
	shared := t.TempDir()
	about := played{Folder: shared, Signer: o.PublicKey().Marshal(), Latest: "2.1.0", Files: map[string]string{}}
	app := func(folder, version string) string {
		about.Version = version
		path := bundle(t, folder, version, "13.0", program)
		notes, _ := json.Marshal(about)
		if err := os.MkdirAll(filepath.Join(path, "Contents", "Resources"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "Contents", "Resources", "test.json"), notes, 0o644); err != nil {
			t.Fatal(err)
		}
		tool(t, "codesign", "--force", "--options", "runtime", "--sign", "-", path) // as for a release
		return path
	}

	// The new version finds no release that is newer, and ends.
	staged, dmg := t.TempDir(), filepath.Join(shared, "Strongroom-2.1.0.dmg")
	for _, name := range []string{"SHA256SUMS", "SHA256SUMS.sig"} {
		about.Files["v2.1.0/"+name] = filepath.Join(shared, name)
	}
	app(staged, "2.1.0")
	tool(t, "hdiutil", "create", "-volname", "Strongroom", "-srcfolder", staged, "-fs", "HFS+", "-format", "ULFO", dmg)
	image, err := os.ReadFile(dmg)
	if err != nil {
		t.Fatal(err)
	}
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", string(image))
	for _, name := range []string{"SHA256SUMS", "SHA256SUMS.sig"} {
		if err := os.WriteFile(filepath.Join(shared, name), []byte(g.files["v2.1.0/"+name]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	about.Files["v2.1.0/Strongroom-2.1.0.dmg"] = dmg

	applications, err := os.MkdirTemp("/Applications", "strongroom-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(applications)
	old := app(applications, "2.0.0")
	if out, err := exec.Command("open", "-n", old).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	for range 240 {
		if where, err := os.ReadFile(filepath.Join(shared, "started-2.1.0")); err == nil {
			if !strings.HasPrefix(string(where), old+"/") {
				t.Errorf("the new version runs in %s, want %s", where, old)
			}
			if left, _ := os.ReadDir(applications); len(left) != 1 {
				t.Errorf("left %v", left)
			}
			return
		}
		if why, err := os.ReadFile(filepath.Join(shared, "error")); err == nil {
			t.Fatalf("the app could not replace itself: %s", why)
		}
		time.Sleep(500 * time.Millisecond)
	}
	found, _ := os.ReadDir(shared)
	t.Fatal(fmt.Sprint("the new version has not started; there are ", found))
}
