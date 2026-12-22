package store

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDefaultsWhenNoFile(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if got.Theme != "system" || got.ClipboardSeconds != 30 || got.Updates != "tell" || len(got.Pins) != 0 {
		t.Errorf("unexpected defaults: %+v", got)
	}
}

func TestUpdatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *Settings) { v.Theme = "dark"; v.TenantID = "t1" }); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get(); got.Theme != "dark" || got.TenantID != "t1" || got.ClipboardSeconds != 30 {
		t.Errorf("not persisted: %+v", got)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

// Whatever else is in the folder, only this user can read the settings, and
// nothing is left over.
func TestSavingLeavesOneFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path+".tmp", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := Open(path)
	for _, theme := range []string{"dark", "light"} {
		if err := s.Update(func(v *Settings) { v.Theme = theme }); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(path + ".tmp"); err != nil {
		t.Errorf("took a file that was already there: %v", err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info.Mode(), err)
	}

	// The last step of saving fails if there is a folder in the way.
	_ = os.Remove(path)
	if err := os.MkdirAll(filepath.Join(path, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *Settings) { v.Theme = "dark" }); err == nil {
		t.Error("expected an error")
	}
	if s.Get().Theme != "light" {
		t.Error("kept a change that was not saved")
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("left behind %v", files)
	}
}

func TestPinsIgnoreCaseAndDuplicates(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "settings.json"))
	for _, name := range []string{"Payments", "payments"} {
		if err := s.SetPinned(name, true); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(s.Get().Pins); n != 1 {
		t.Fatalf("got %d pins, want 1", n)
	}
	if err := s.SetPinned("PAYMENTS", false); err != nil {
		t.Fatal(err)
	}
	if n := len(s.Get().Pins); n != 0 {
		t.Errorf("got %d pins after unpin, want 0", n)
	}
}

// What is folded away in one tenant says nothing about another one, and a
// subscription is there once.
func TestFoldedSubscriptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, _ := Open(path)
	same := func(got, want map[string][]string) bool {
		return got != nil && maps.EqualFunc(got, want, slices.Equal[[]string])
	}
	if got := s.Get().Folded; !same(got, map[string][]string{}) {
		t.Errorf("starts with %v", got)
	}
	for _, fold := range [][2]string{{"contoso", "production"}, {"contoso", "staging"}, {"contoso", "PRODUCTION"}, {"fabrikam", "production"}} {
		if err := s.SetFolded(fold[0], fold[1], true); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][]string{"contoso": {"staging", "PRODUCTION"}, "fabrikam": {"production"}}
	if got := s.Get().Folded; !same(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if again, err := Open(path); err != nil || !same(again.Get().Folded, want) {
		t.Errorf("got %v, %v after a restart, want %v", again.Get().Folded, err, want)
	}

	got := s.Get().Folded
	got["contoso"][0], got["lab"] = "changed", []string{"production"}
	if got := s.Get().Folded; !same(got, want) {
		t.Errorf("caller changed the stored settings to %v", got)
	}

	// A tenant with nothing folded leaves nothing behind.
	if err := errors.Join(s.SetFolded("contoso", "Staging", false), s.SetFolded("fabrikam", "production", false), s.SetFolded("lab", "production", false)); err != nil {
		t.Fatal(err)
	}
	if got, want := s.Get().Folded, map[string][]string{"contoso": {"PRODUCTION"}}; !same(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// However many subscriptions somebody folds away, the file stays small. The
// ones that were folded longest ago are shown again.
func TestFoldedSubscriptionsAreFew(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "settings.json"))
	var many []string
	for i := range MaxFolded {
		many = append(many, strconv.Itoa(i))
	}
	if err := s.Update(func(v *Settings) { v.Folded["contoso"] = many }); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.SetFolded("contoso", "one more", true), s.SetFolded("fabrikam", "another", true)); err != nil {
		t.Fatal(err)
	}
	got := s.Get().Folded
	if kept := got["contoso"]; len(kept) != 500 || kept[0] != "1" || kept[499] != "one more" {
		t.Errorf("kept %d of %d, want the newest 500", len(kept), MaxFolded+1)
	}
	if len(got["fabrikam"]) != 1 {
		t.Errorf("the other tenant has %v", got["fabrikam"])
	}
}

// People edit this file by hand, and old versions may have written it.
func TestOddValuesBecomeDefaults(t *testing.T) {
	for _, content := range []string{
		`{"theme":"purple","clipboardSeconds":-5,"pins":null,"folded":null,"signIn":"carrier pigeon","updates":"sometimes"}`,
		`{"clipboardSeconds":99999999999}`, `{}`, `null`,
	} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get(); got.Theme != "system" || got.ClipboardSeconds != 30 || got.Pins == nil || got.Folded == nil || got.SignIn != "" || got.Updates != "tell" {
			t.Errorf("%s gave %+v", content, got)
		}
	}
}

func TestGetReturnsACopy(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "settings.json"))
	_ = s.SetPinned("a", true)
	s.Get().Pins[0] = "changed"
	if s.Get().Pins[0] != "a" {
		t.Error("caller changed the stored settings")
	}
}

// Whatever is wrong with the file, the app has to start, say what happened, and
// not destroy what may still be of use.
func TestUnreadableFileIsKeptAside(t *testing.T) {
	for name, make := range map[string]func(path string) error{
		"broken":    func(path string) error { return os.WriteFile(path, []byte("{nope"), 0o600) },
		"no access": func(path string) error { return os.WriteFile(path, []byte("{nope"), 0) },
		"a folder":  func(path string) error { return os.Mkdir(path, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := make(path); err != nil {
				t.Fatal(err)
			}
			if _, err := os.ReadFile(path); name == "no access" && err == nil {
				t.Skip("this user can read everything")
			}
			s, err := Open(path)
			if err == nil || !strings.Contains(err.Error(), path+".bad") {
				t.Errorf("got %v, want to hear where the file went", err)
			}
			if s.Get().Theme != "system" {
				t.Error("expected defaults")
			}
			if _, err := os.Stat(path + ".bad"); err != nil {
				t.Errorf("the file is gone: %v", err)
			}
			if err := s.Update(func(s *Settings) { s.Theme = "dark" }); err != nil {
				t.Errorf("cannot save: %v", err)
			}
			if again, err := Open(path); err != nil || again.Get().Theme != "dark" {
				t.Errorf("got %+v, %v after a restart", again.Get(), err)
			}
		})
	}
}

func TestEveryUnreadableFileIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, content := range []string{`{"pins":["payments"],`, "{", "{{"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Open(path)
		if err == nil {
			t.Fatalf("read %s", content)
		}
		kept, _ := filepath.Glob(path + "?*") // in alphabetical order
		last := kept[len(kept)-1]
		if b, _ := os.ReadFile(last); string(b) != content || !strings.Contains(err.Error(), last) {
			t.Errorf("%s holds %s, want %s; the user would read %v", last, b, content, err)
		}
	}
	if kept, _ := filepath.Glob(path + "?*"); len(kept) != 3 {
		t.Errorf("kept %v", kept)
	}
}

func TestColumns(t *testing.T) {
	for saved, want := range map[string][]string{
		`{}`:               {"expires", "updated"}, // also the file of an older Strongroom
		`{"columns":null}`: {"expires", "updated"},
		`{"columns":[]}`:   {},
		`{"columns":["tags","value","type","tags"]}`: {"tags", "type"},
	} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if got := s.Get().Columns; err != nil || got == nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %q, %v, want %q", saved, got, err, want)
		}
	}
}

// How wide the user has made the panes of the window and the columns of the
// lists. What is not there is as wide as it is by itself.
func TestWidths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, _ := Open(path)
	if got := s.Get(); got.PaneWidths == nil || len(got.PaneWidths) != 0 || got.ColumnWidths == nil || len(got.ColumnWidths) != 0 {
		t.Errorf("starts with %v and %v", got.PaneWidths, got.ColumnWidths)
	}
	if err := errors.Join(
		s.SetPaneWidth("sidebar", 300), s.SetPaneWidth("details", 400), s.SetPaneWidth("details", 0),
		s.SetColumnWidth("tags", 320), s.SetColumnWidth("type", 160), s.SetColumnWidth("type", 0), s.SetColumnWidth("tags", 300),
	); err != nil {
		t.Fatal(err)
	}
	panes, columns := map[string]int{"sidebar": 300}, map[string]int{"tags": 300}
	same := func(got Settings) bool {
		return maps.Equal(got.PaneWidths, panes) && maps.Equal(got.ColumnWidths, columns)
	}
	if got := s.Get(); !same(got) {
		t.Fatalf("got %v and %v, want %v and %v", got.PaneWidths, got.ColumnWidths, panes, columns)
	}
	if again, err := Open(path); err != nil || !same(again.Get()) {
		t.Errorf("got %+v, %v after a restart", again.Get(), err)
	}
	got := s.Get()
	got.PaneWidths["details"], got.ColumnWidths["tags"] = 400, 64
	if got := s.Get(); !same(got) {
		t.Errorf("caller changed the stored settings to %v and %v", got.PaneWidths, got.ColumnWidths)
	}
}

// An older Strongroom has written a file without them, and people edit it by
// hand. What no pane or column can be is as if it was not there.
func TestOddWidths(t *testing.T) {
	type widths = map[string]int
	for saved, want := range map[string][2]widths{
		`{"theme":"dark","columns":["tags"]}`:     {{}, {}},
		`{"paneWidths":null,"columnWidths":null}`: {{}, {}},
		// Of nothing that there is, too narrow, and too wide.
		`{"paneWidths":{"tabs":300,"":300},"columnWidths":{"value":200,"name":300}}`:                                                             {{}, {}},
		`{"paneWidths":{"sidebar":199,"details":299},"columnWidths":{"expires":79,"updated":87,"created":87,"type":115,"tags":63}}`:              {{}, {}},
		`{"paneWidths":{"sidebar":-200,"details":0},"columnWidths":{"expires":-80,"updated":0}}`:                                                 {{}, {}},
		`{"paneWidths":{"sidebar":481,"details":2001},"columnWidths":{"expires":481,"updated":481,"created":481,"type":481,"tags":99999999999}}`: {{}, {}},
		// As narrow and as wide as each can be.
		`{"paneWidths":{"sidebar":200,"details":300},"columnWidths":{"expires":80,"updated":88,"created":88,"type":116,"tags":64}}`:      {{"sidebar": 200, "details": 300}, {"expires": 80, "updated": 88, "created": 88, "type": 116, "tags": 64}},
		`{"paneWidths":{"sidebar":480,"details":2000},"columnWidths":{"expires":480,"updated":480,"created":480,"type":480,"tags":480}}`: {{"sidebar": 480, "details": 2000}, {"expires": 480, "updated": 480, "created": 480, "type": 480, "tags": 480}},
		`{"paneWidths":{"sidebar":480,"details":299},"columnWidths":{"expires":80,"created":87}}`:                                        {{"sidebar": 480}, {"expires": 80}},
	} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		got := s.Get()
		if err != nil || got.PaneWidths == nil || got.ColumnWidths == nil || !maps.Equal(got.PaneWidths, want[0]) || !maps.Equal(got.ColumnWidths, want[1]) {
			t.Errorf("%s: got %v and %v, %v, want %v", saved, got.PaneWidths, got.ColumnWidths, err, want)
		}
	}
	// The rest of an older file is as it was.
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark","clipboardSeconds":60,"pins":["payments"],"columns":["tags"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if got := s.Get(); err != nil || got.Theme != "dark" || got.ClipboardSeconds != 60 || !slices.Equal(got.Pins, []string{"payments"}) || !slices.Equal(got.Columns, []string{"tags"}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if err := s.SetPaneWidth("sidebar", 240); err != nil || s.Get().PaneWidths["sidebar"] != 240 {
		t.Errorf("got %v, %v", s.Get().PaneWidths, err)
	}
}

// A width that is no whole number of pixels is like any other value of the
// wrong kind: the file cannot be read, so all of it is kept aside and the
// settings start anew. Nothing of it is taken, so nobody has to guess which
// part of it was meant.
func TestWidthsOfAnotherKind(t *testing.T) {
	for _, widths := range []string{
		`"paneWidths":{"sidebar":300.5}`, `"paneWidths":{"sidebar":"300"}`, `"paneWidths":[300]`,
		`"columnWidths":{"tags":99999999999999999999}`, `"columnWidths":{"tags":true}`, `"columnWidths":"wide"`,
	} {
		content := `{"theme":"dark","pins":["payments"],` + widths + `,"columns":["tags"]}`
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if err == nil || !strings.Contains(err.Error(), path+".bad") {
			t.Errorf("%s: got %v, want to hear where the file went", widths, err)
		}
		if b, _ := os.ReadFile(path + ".bad"); string(b) != content {
			t.Errorf("%s: kept %q aside", widths, b)
		}
		if got := s.Get(); got.Theme != "system" || len(got.Pins) != 0 || !slices.Equal(got.Columns, []string{"expires", "updated"}) || len(got.PaneWidths) != 0 || len(got.ColumnWidths) != 0 {
			t.Errorf("%s: starts with %+v", widths, got)
		}
		if err := s.SetPaneWidth("sidebar", 300); err != nil {
			t.Errorf("%s: cannot save: %v", widths, err)
		}
		if again, err := Open(path); err != nil || again.Get().PaneWidths["sidebar"] != 300 {
			t.Errorf("%s: got %v, %v after a restart", widths, again.Get().PaneWidths, err)
		}
	}
}
