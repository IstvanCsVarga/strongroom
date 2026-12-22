package policy

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// preferences writes a property list into a folder of the test's own, and
// returns the name under which macOS reads it as the preferences of an app:
// the path of the file. Nothing is written where macOS keeps preferences.
func preferences(t *testing.T, dict string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.plist")
	list := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` + dict + `</dict></plist>`
	if err := os.WriteFile(path, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const profile = `<key>AppID</key><string>` + app + `</string><key>AppTenant</key><string>` + tenant + `</string>
	<key>Updates</key><string>tell</string><key>ClipboardSeconds</key><integer>60</integer><key>FilesWithSecrets</key><false/>
	<key>PayloadUUID</key><string>5E0A2C1B-0000-4000-8000-000000000000</string>`

// What macOS hands out for a preference is of one of its kinds, and each
// becomes what the rules are understood from.
func TestKindsOfPreferences(t *testing.T) {
	at := preferences(t, profile+`<key>Yes</key><true/><key>Real</key><real>45</real><key>Half</key><real>30.5</real><key>Large</key><integer>9007199254740993</integer>
		<key>Words</key><string>pässwörd 🔑</string><key>Empty</key><string></string>
		<key>List</key><array><string>off</string></array><key>Day</key><date>2026-01-01T00:00:00Z</date><key>Bytes</key><data>b2Zm</data><key>More</key><dict/>`)
	for name, want := range map[string]any{
		"AppID": app, "Updates": "tell", "ClipboardSeconds": int64(60), "FilesWithSecrets": false, "Yes": true, "Real": float64(45), "Half": 30.5,
		"Large": int64(9007199254740993), "Words": "pässwörd 🔑", "Empty": "", "List": nil, "Day": nil, "Bytes": nil, "More": nil,
	} {
		if got, there, _ := preference(at, name); !there || got != want {
			t.Errorf("%s: got %#v, there: %t, want %#v", name, got, there, want)
		}
	}
	if got, there, forced := preference(at, "NotThere"); got != nil || there || forced {
		t.Errorf("what is not there: got %#v, there: %t, forced: %t", got, there, forced)
	}
}

// Anybody can write preferences for Strongroom with "defaults write". Only
// what a profile has set is a rule, and macOS says which that is.
func TestWhatTheUserSetsIsNoRule(t *testing.T) {
	at := preferences(t, profile)
	for _, name := range names {
		if _, there, forced := preference(at, name); !there || forced {
			t.Fatalf("%s: there: %t, forced: %t, so this test would say nothing", name, there, forced)
		}
	}
	if got := fromPreferences(at); got != (Rules{}) {
		t.Errorf("got %+v from what no profile has set", got)
	}
}

// Without a profile, a test has one way to something that macOS calls forced:
// it says that of a file which is named without its ending. Apple does not
// write that down anywhere, so where it is not so, nothing is tried here.
func TestWhatIsForcedIsARule(t *testing.T) {
	at := preferences(t, profile)
	at = at[:len(at)-len(".plist")]
	if _, there, forced := preference(at, "Updates"); !there || !forced {
		t.Skipf("this macOS does not take the file for something that a profile has set (there: %t, forced: %t)", there, forced)
	}
	if got, want := fromPreferences(at), (Rules{App: true, AppID: app, AppTenant: tenant, Updates: Tell, ClipboardSeconds: 60, NoFiles: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// A value of the wrong kind is forced as well, and understood as on every system.
	at = preferences(t, `<key>Updates</key><array/><key>ClipboardSeconds</key><string>60</string><key>FilesWithSecrets</key><integer>2</integer><key>AppID</key><data>b2Zm</data>`)
	got := told(t, fromPreferences(at[:len(at)-len(".plist")]), "AppID", "AppTenant", "Updates", "ClipboardSeconds", "FilesWithSecrets")
	if got != strictest {
		t.Errorf("got %+v, want %+v", got, strictest)
	}
}

// A profile sets preferences for an app by its bundle ID.
func TestTheRulesAreForThisApp(t *testing.T) {
	list, err := os.ReadFile("../../build/darwin/Info.plist")
	if err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`).FindSubmatch(list)
	if id == nil || string(id[1]) != bundle {
		t.Errorf("rules are read for %q, and the app is %q", bundle, id)
	}
}
