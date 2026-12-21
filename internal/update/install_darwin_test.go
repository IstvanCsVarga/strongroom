package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>strongroom</string>
<key>CFBundleIdentifier</key><string>io.github.istvancsvarga.strongroom.test</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>%s</string>
<key>LSMinimumSystemVersion</key><string>%s</string>
<key>LSUIElement</key><true/>
</dict></plist>`

func tool(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

// bundle makes an app out of a program.
func bundle(t *testing.T, folder, version, system string, program []byte) string {
	t.Helper()
	app := filepath.Join(folder, "Strongroom.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string][]byte{"Info.plist": fmt.Appendf(nil, plist, version, system), "MacOS/strongroom": program} {
		if err := os.WriteFile(filepath.Join(app, "Contents", path), content, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tool(t, "codesign", "--force", "--sign", "-", app)
	return app
}

// image packs an app the way a release does.
func image(t *testing.T, version, system string, program []byte) string {
	t.Helper()
	folder := t.TempDir()
	bundle(t, folder, version, system, program)
	return pack(t, folder)
}

// changed is an app that is not what was signed any more.
func changed(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	app := bundle(t, folder, "2.1.0", "13.0", script("2.1.0"))
	if err := os.WriteFile(filepath.Join(app, "Contents", "MacOS", "strongroom"), script("9.9.9"), 0o755); err != nil {
		t.Fatal(err)
	}
	return pack(t, folder)
}

func pack(t *testing.T, folder string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image.dmg")
	tool(t, "hdiutil", "create", "-volname", "Strongroom", "-srcfolder", folder, "-fs", "HFS+", "-format", "ULFO", path)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func script(version string) []byte { return []byte("#!/bin/sh\necho " + version + "\n") }

func versionOf(t *testing.T, app string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(app, "Contents", "MacOS", "strongroom")).Output()
	if err != nil {
		t.Error(err)
	}
	return strings.TrimSpace(string(out))
}

// installed puts version 2.0.0 into a folder, as if that was Applications.
func installed(t *testing.T, g *github, o owner) *Updater {
	u := newUpdater(g, o)
	u.folder = t.TempDir()
	u.place = bundle(t, u.folder, "2.0.0", "13.0", script("2.0.0"))
	return u
}

func TestInstall(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", image(t, "2.1.0", "13.0", script("2.1.0")))
	u := installed(t, g, o)
	r := newer(t, u)
	for range 2 { // the second time, it is there already
		if err := u.Prepare(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	if v := versionOf(t, u.place); v != "2.0.0" {
		t.Errorf("changed to %s while the app was running", v)
	}
	if tried := u.Finish(); tried != "2.1.0" {
		t.Errorf("says that it installed %q", tried)
	}
	if v := versionOf(t, u.place); v != "2.1.0" {
		t.Errorf("the app is still %s", v)
	}
	tool(t, "codesign", "--verify", "--strict", u.place)
	if left, _ := os.ReadDir(u.folder); len(left) != 1 {
		t.Errorf("left %v", left)
	}
	if out, _ := exec.Command("hdiutil", "info").Output(); strings.Contains(string(out), u.folder) {
		t.Error("the disk image is still open")
	}
}

// A power cut leaves things behind, and so does Windows, where the installer
// still runs when the app has gone.
func TestLeftoversAreRemoved(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", image(t, "2.1.0", "13.0", script("2.1.0")))
	u := installed(t, g, o)
	old := filepath.Join(u.folder, prefix+"1", "Strongroom.app")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	r := newer(t, u)
	if left, _ := os.ReadDir(u.folder); len(left) != 1 {
		t.Errorf("left %v", left)
	}
	if err := u.Prepare(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	newer(t, u)
	u.Finish()
	if v := versionOf(t, u.place); v != "2.1.0" {
		t.Errorf("removed what was ready, and is still %s", v)
	}
}

func TestInstallNotWantedAnyMore(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", image(t, "2.1.0", "13.0", script("2.1.0")))
	u := installed(t, g, o)
	if err := u.Prepare(t.Context(), newer(t, u)); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(u.folder, prefix+"1") // of one that was cut short
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	u.Discard()
	u.Finish()
	if v := versionOf(t, u.place); v != "2.0.0" {
		t.Errorf("changed to %s", v)
	}
	if left, _ := os.ReadDir(u.folder); len(left) != 1 {
		t.Errorf("left %v", left)
	}
}

func TestInstallThatFails(t *testing.T) {
	o := newOwner(t)
	for name, test := range map[string]struct{ content, want string }{
		"for a later macOS": {image(t, "2.1.0", "99.0", script("2.1.0")), "needs macOS 99.0"},
		"no disk image":     {"hello", "hdiutil"},
		"changed":           {changed(t), "codesign"},
	} {
		g := &github{}
		g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", test.content)
		u := installed(t, g, o)
		if err := u.Prepare(t.Context(), newer(t, u)); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v", name, err)
		} else if unfit := (*UnfitError)(nil); !errors.As(err, &unfit) {
			t.Errorf("%s: would get it again and again", name)
		}
		u.Finish()
		if v := versionOf(t, u.place); v != "2.0.0" {
			t.Errorf("%s: changed to %s", name, v)
		}
		if left, _ := os.ReadDir(u.folder); len(left) != 1 {
			t.Errorf("%s: left %v", name, left)
		}
	}
}

// Such as when the app was moved while it was running.
func TestInstallWithoutTheOldApp(t *testing.T) {
	o := newOwner(t)
	g := &github{}
	g.file(t, o, "2.1.0", "Strongroom-2.1.0.dmg", image(t, "2.1.0", "13.0", script("2.1.0")))
	u := installed(t, g, o)
	if err := u.Prepare(t.Context(), newer(t, u)); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "Strongroom.app")
	if err := os.Rename(u.place, elsewhere); err != nil {
		t.Fatal(err)
	}
	u.Finish()
	if left, _ := os.ReadDir(u.folder); len(left) > 0 {
		t.Errorf("left %v", left)
	}
	if v := versionOf(t, elsewhere); v != "2.0.0" {
		t.Errorf("changed to %s", v)
	}
}

func TestPlaceOnMacOS(t *testing.T) {
	folder := t.TempDir()
	app := bundle(t, folder, "2.0.0", "13.0", script("2.0.0"))
	if got := placeOf(filepath.Join(app, "Contents", "MacOS", "strongroom")); got != app {
		t.Errorf("got %q, want %q", got, app)
	}
	moved := bundle(t, filepath.Join(folder, "AppTranslocation", "1", "d"), "2.0.0", "13.0", script("2.0.0"))
	if got := placeOf(filepath.Join(moved, "Contents", "MacOS", "strongroom")); got != "" {
		t.Errorf("would replace the copy %q that macOS has made", got)
	}
	if got := placeOf(filepath.Join(folder, "bin", "strongroom")); got != "" {
		t.Errorf("would replace %q, which is no app", got)
	}
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(folder, 0o700)
	if got := placeOf(filepath.Join(app, "Contents", "MacOS", "strongroom")); got != "" {
		t.Errorf("would replace %q, which somebody else has installed", got)
	}
}
