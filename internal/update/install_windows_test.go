package update

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

// The test's own program also plays the installer: it notes how it was started.
func TestMain(m *testing.M) {
	if notes := os.Getenv("STRONGROOM_NOTES"); notes != "" {
		_ = os.WriteFile(notes+".new", []byte(strings.Join(os.Args, "\n")), 0o600)
		_ = os.Rename(notes+".new", notes)
		return
	}
	os.Exit(m.Run())
}

func TestInstallerIsStarted(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	setup, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	o := newOwner(t)
	for _, again := range []bool{false, true} {
		g := &github{}
		g.file(t, o, "2.1.0", "Strongroom-2.1.0-setup.exe", string(setup))
		u := newUpdater(g, o)
		// People have all kinds of names, and so do their folders.
		u.place, u.folder = t.TempDir(), filepath.Join(t.TempDir(), "Zoë O'Neil & Co", "Strongroom")
		notes := filepath.Join(t.TempDir(), "notes")
		t.Setenv("STRONGROOM_NOTES", notes)
		if err := u.Prepare(t.Context(), newer(t, u)); err != nil {
			t.Fatal(err)
		}
		want := []string{"/S", "/UPDATE"}
		// Whoever has asked for it and did not quit then does not get it later.
		u.StartAgain(true)
		u.StartAgain(again)
		if again {
			want = append(want, "/RESTART")
		}
		if tried := u.Finish(); tried != "2.1.0" {
			t.Errorf("says that it installed %q", tried)
		}
		var got []byte
		for range 100 {
			if got, err = os.ReadFile(notes); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		args := strings.Split(string(got), "\n")
		if err != nil || !slices.Equal(args[1:], want) || !strings.HasPrefix(args[0], u.folder) {
			t.Errorf("started %q (%v), want %v", args, err, want)
		}
		time.Sleep(time.Second) // until it has ended
		next := newUpdater(g, o)
		next.folder = u.folder
		newer(t, next)
		if left := names(t, u.folder); len(left) > 0 {
			t.Errorf("left %v", left)
		}
	}
}

func TestPlaceOnWindows(t *testing.T) {
	const path = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Strongroom`
	folder := t.TempDir()
	if got := placeOf(filepath.Join(folder, "strongroom.exe")); got != "" {
		t.Errorf("would replace %q, which no installer knows", got)
	}
	if os.Getenv("CI") == "" {
		t.Skip("has to write into the registry")
	}
	entry, existed, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS|registry.WOW64_32KEY)
	if err != nil || existed {
		t.Fatalf("there is an entry already: %v, %v", existed, err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer entry.Close()
	if err := entry.SetStringValue("InstallLocation", strings.ToUpper(folder)); err != nil {
		t.Fatal(err)
	}
	if got := placeOf(filepath.Join(folder, "strongroom.exe")); got != folder {
		t.Errorf("got %q, want %q", got, folder)
	}
	if got := placeOf(filepath.Join(t.TempDir(), "strongroom.exe")); got != "" {
		t.Errorf("would replace %q, which somebody has only copied there", got)
	}
}
