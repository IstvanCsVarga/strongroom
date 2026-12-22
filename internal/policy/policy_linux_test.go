package policy

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// place makes a folder for rules as an administrator would, with a file in it
// if there is something to write, and returns the path of that file. In a
// test, both belong to whoever runs it.
func place(t *testing.T, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "strongroom")
	path := filepath.Join(dir, "policy.json")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// mode sets who may do what, whatever the umask of the test is, and puts back
// what lets the test's folder be removed.
func mode(t *testing.T, path string, to fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err == nil {
		err = os.Chmod(path, to)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, info.Mode()) })
}

const rules = `{"Updates": "off", "FilesWithSecrets": false}`

func TestRulesInAFile(t *testing.T) {
	me := uint32(os.Getuid())
	want := Rules{Updates: Off, NoFiles: true}
	path := place(t, rules)
	mode(t, filepath.Dir(path), 0o755)
	mode(t, path, 0o644)
	if got := fromFile(path, me); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// Others need not be able to read it.
	mode(t, filepath.Dir(path), 0o700)
	mode(t, path, 0o600)
	if got := fromFile(path, me); got != want {
		t.Errorf("for its owner alone: got %+v, want %+v", got, want)
	}

	if got := fromFile(place(t, ""), me); got != (Rules{}) {
		t.Errorf("a folder without the file: got %+v", got)
	}
	if got := fromFile(filepath.Join(t.TempDir(), "strongroom", "policy.json"), me); got != (Rules{}) {
		t.Errorf("without the folder: got %+v", got)
	}
	// A file where the folder would be has no file in it.
	if got := fromFile(filepath.Join(place(t, rules), "policy.json"), me); got != (Rules{}) {
		t.Errorf("a file in place of the folder: got %+v", got)
	}
}

// Whoever can write the rules can make them say anything, so they are only
// those of the administrator if nobody else can.
func TestAFileThatOthersCanWriteIsNoRule(t *testing.T) {
	me := uint32(os.Getuid())
	ignored := func(what, path string, owner uint32) {
		t.Helper()
		got := fromFile(path, owner)
		// The sentence says what the file has to be, for whoever has to put it right.
		if want := "Strongroom has ignored the rules in " + path + ". That has to be a plain file, not a link, a folder or anything else, in a folder that is no link. Both have to belong to root, and nobody else may be able to write to them."; got.Unclear != want {
			t.Errorf("%s: says %q, want %q", what, got.Unclear, want)
		}
		if got.Unclear = ""; got != (Rules{}) {
			t.Errorf("%s: got %+v", what, got)
		}
	}
	for _, tt := range []struct {
		what         string
		folder, file fs.FileMode
	}{
		{"a file that its group can write", 0o755, 0o664},
		{"a file that everybody can write", 0o755, 0o646},
		{"a folder that its group can write", 0o775, 0o644},
		{"a folder that everybody can write", 0o757, 0o644},
		{"a folder that everybody can write, where only owners delete", 0o777 | fs.ModeSticky, 0o644},
	} {
		path := place(t, rules)
		mode(t, filepath.Dir(path), tt.folder)
		mode(t, path, tt.file)
		ignored(tt.what, path, me)
	}

	path := place(t, rules)
	ignored("a file of somebody else", path, me+1)
	if me != 0 {
		ignored("a file that is not root's", path, 0)
	}

	// A link can lead to where others write.
	elsewhere := place(t, rules)
	path = place(t, "")
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Fatal(err)
	}
	ignored("a link in place of the file", path, me)
	linked := filepath.Join(t.TempDir(), "strongroom")
	if err := os.Symlink(filepath.Dir(elsewhere), linked); err != nil {
		t.Fatal(err)
	}
	ignored("a link in place of the folder", filepath.Join(linked, "policy.json"), me)

	path = place(t, "")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	ignored("a folder in place of the file", path, me)
}

// Rules that are the administrator's and that cannot be read are still rules.
func TestAFileThatCannotBeRead(t *testing.T) {
	me := uint32(os.Getuid())
	all := func(what, path string) {
		t.Helper()
		got := fromFile(path, me)
		if got.Unclear == "" || strings.Contains(got.Unclear, "ignored") {
			t.Errorf("%s: says %q", what, got.Unclear)
		}
		if got.Unclear = ""; got != strictest {
			t.Errorf("%s: got %+v, want %+v", what, got, strictest)
		}
	}
	all("a file that is cut short", place(t, `{"Updates": "tell"`))
	all("a file with something else", place(t, "Updates=tell\n"))
	if me == 0 {
		t.Skip("root reads every file")
	}
	path := place(t, rules)
	mode(t, path, 0o000)
	all("a file that nobody may read", path)
	path = place(t, rules)
	mode(t, filepath.Dir(path), 0o000)
	all("a folder that nobody may look into", path)
}
