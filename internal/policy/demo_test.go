//go:build demo

package policy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheDemoMakesUpRules(t *testing.T) {
	t.Setenv("STRONGROOM_DEMO_RULES", "")
	if got := Demo(); got != (Rules{}) {
		t.Errorf("without the variable: %+v", got)
	}

	// As the file in /etc on Linux, and it need not be root's.
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte(`{"AppID": "`+app+`", "AppTenant": "`+tenant+`", "Updates": "tell", "ClipboardSeconds": 60, "FilesWithSecrets": false}`), 0o666); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STRONGROOM_DEMO_RULES", path)
	if got, want := Demo(), (Rules{App: true, AppID: app, AppTenant: tenant, Updates: Tell, ClipboardSeconds: 60, NoFiles: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	if err := os.WriteFile(path, []byte(`{"Updates": "sometimes"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := told(t, Demo(), "Updates"); got != (Rules{Updates: Off}) {
		t.Errorf("what is not understood: %+v", got)
	}

	// A demo of rules that is not there would show a Strongroom without any.
	t.Setenv("STRONGROOM_DEMO_RULES", filepath.Join(t.TempDir(), "none.json"))
	if got := Demo(); got.Unclear == "" {
		t.Error("a file that is not there: nothing said")
	} else if got.Unclear = ""; got != strictest {
		t.Errorf("a file that is not there: %+v", got)
	}
}
