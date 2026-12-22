package policy

import (
	"crypto/rand"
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
