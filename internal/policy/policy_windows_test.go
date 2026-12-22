package policy

import (
	"crypto/rand"
	"errors"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The rules are read from a key that this test has made for itself, by the
// function that reads the one of the organization.
func TestRulesInTheRegistry(t *testing.T) {
	path := `Software\Strongroom-test-` + rand.Text()
	if got := fromKey(registry.CURRENT_USER, path); got != (Rules{}) {
		t.Errorf("without a key: got %+v", got)
	}
	k, existed, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil || existed {
		t.Fatalf("no key of our own: %v, there before: %t", err, existed)
	}
	t.Cleanup(func() {
		k.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Errorf("left %s behind: %v", path, err)
		}
	})
	set := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := fromKey(registry.CURRENT_USER, path); got != (Rules{}) {
		t.Errorf("a key without values: got %+v", got)
	}

	set(k.SetStringValue("AppID", app))
	set(k.SetStringValue("AppTenant", tenant))
	set(k.SetStringValue("Updates", "tell"))
	set(k.SetDWordValue("ClipboardSeconds", 60))
	set(k.SetDWordValue("FilesWithSecrets", 0))
	set(k.SetStringValue("SomethingElse", "of somebody else"))
	if got, want := fromKey(registry.CURRENT_USER, path), (Rules{App: true, AppID: app, AppTenant: tenant, Updates: Tell, ClipboardSeconds: 60, NoFiles: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// Windows does not tell capitals from small letters in a name. A number
	// can have 64 bits, and a text can be one in which Windows fills something in.
	set(k.DeleteValue("AppID"))
	set(k.DeleteValue("AppTenant"))
	set(k.DeleteValue("Updates"))
	set(k.SetExpandStringValue("UPDATES", "off"))
	set(k.SetQWordValue("ClipboardSeconds", 120))
	set(k.SetQWordValue("FilesWithSecrets", 1))
	if got, want := fromKey(registry.CURRENT_USER, path), (Rules{Updates: Off, ClipboardSeconds: 120}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// Values of the wrong kind are there, and say nothing.
	set(k.SetBinaryValue("AppID", []byte(app)))
	set(k.SetStringsValue("AppTenant", []string{tenant}))
	set(k.SetDWordValue("Updates", 0))
	set(k.SetStringValue("ClipboardSeconds", "60"))
	set(k.SetQWordValue("FilesWithSecrets", 1<<63))
	got := told(t, fromKey(registry.CURRENT_USER, path), "AppID", "AppTenant", "Updates", "ClipboardSeconds", "FilesWithSecrets")
	if got != strictest {
		t.Errorf("got %+v, want %+v", got, strictest)
	}
}

// Only a key that is not there means that there are no rules. One that is not
// opened for another reason may be there, so it counts as rules that cannot be
// read.
func TestAKeyThatCannotBeOpened(t *testing.T) {
	// No key has a name with a NUL in it, and nothing asks Windows for one.
	const path = "Software\\Strongroom-test\x00"
	if _, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE); err == nil || errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("opening it: %v, so this test would say nothing", err)
	}
	got := fromKey(registry.CURRENT_USER, path)
	if got.Unclear == "" {
		t.Error("says nothing about it")
	}
	if got.Unclear = ""; got != strictest {
		t.Errorf("got %+v, want %+v", got, strictest)
	}
}
