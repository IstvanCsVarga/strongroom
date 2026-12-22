package policy

import (
	"math"
	"strings"
	"testing"
)

const (
	app    = "abcdef01-2345-6789-abcd-ef0123456789"
	tenant = "22222222-2222-2222-2222-222222222222"
)

// strictest is what counts where a rule is there and says nothing that
// Strongroom understands.
var strictest = Rules{App: true, Updates: Off, ClipboardSeconds: Shortest, NoFiles: true}

// told takes the sentence away, and fails unless it names these and nothing else.
func told(t *testing.T, r Rules, names ...string) Rules {
	t.Helper()
	for _, name := range []string{"AppID", "AppTenant", "Updates", "ClipboardSeconds", "FilesWithSecrets"} {
		want := false
		for _, n := range names {
			want = want || n == name
		}
		if strings.Contains(r.Unclear, name) != want {
			t.Errorf("%q: names %s: %t, want %t", r.Unclear, name, !want, want)
		}
	}
	if len(names) == 0 && r.Unclear != "" {
		t.Errorf("says %q about rules that are clear", r.Unclear)
	}
	r.Unclear = ""
	return r
}

func TestUnderstand(t *testing.T) {
	for _, tt := range []struct {
		name   string
		values map[string]any
		want   Rules
	}{
		{"no rules", nil, Rules{}},
		{"all of them", map[string]any{"AppID": app, "AppTenant": tenant, "Updates": "tell", "ClipboardSeconds": int64(60), "FilesWithSecrets": false},
			Rules{App: true, AppID: app, AppTenant: tenant, Updates: Tell, ClipboardSeconds: 60, NoFiles: true}},
		{"names that Strongroom does not know", map[string]any{"PayloadUUID": "x", "appid": app, "Files": false, "": 1}, Rules{}},
		{"an app in capitals", map[string]any{"AppID": strings.ToUpper(app), "AppTenant": strings.ToUpper(tenant)}, Rules{App: true, AppID: app, AppTenant: tenant}},
		{"no updates", map[string]any{"Updates": "off"}, Rules{Updates: Off}},
		{"a time as JSON has it", map[string]any{"ClipboardSeconds": float64(45)}, Rules{ClipboardSeconds: 45}},
		{"the longest time", map[string]any{"ClipboardSeconds": int64(math.MaxInt32)}, Rules{ClipboardSeconds: math.MaxInt32}},
		{"no files, as a number", map[string]any{"FilesWithSecrets": int64(0)}, Rules{NoFiles: true}},
		{"no files, as JSON has a number", map[string]any{"FilesWithSecrets": float64(0)}, Rules{NoFiles: true}},
		// Whoever says that files are allowed takes nothing away.
		{"files in so many words", map[string]any{"FilesWithSecrets": true}, Rules{}},
		{"files, as a number", map[string]any{"FilesWithSecrets": int64(1)}, Rules{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := told(t, understand(tt.values)); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// A rule that is there was meant to take something away. If Strongroom cannot
// tell what, it takes away all that the rule could.
func TestWhatIsNotUnderstoodIsTheStrictest(t *testing.T) {
	type values = map[string]any
	for _, tt := range []struct {
		name    string
		values  values
		want    Rules
		unclear []string
	}{
		{"an app that is no GUID", values{"AppID": "strongroom", "AppTenant": tenant}, Rules{App: true}, []string{"AppID"}},
		{"a tenant that is none", values{"AppID": app, "AppTenant": "contoso.com"}, Rules{App: true}, []string{"AppTenant"}},
		{"an app without its tenant", values{"AppID": app}, Rules{App: true}, []string{"AppID", "AppTenant"}},
		{"a tenant without its app", values{"AppTenant": tenant}, Rules{App: true}, []string{"AppID", "AppTenant"}},
		{"an app that is empty", values{"AppID": "", "AppTenant": ""}, Rules{App: true}, []string{"AppID", "AppTenant"}},
		{"an app with a space", values{"AppID": app + " ", "AppTenant": tenant}, Rules{App: true}, []string{"AppID"}},
		{"an app in braces", values{"AppID": "{" + app + "}", "AppTenant": tenant}, Rules{App: true}, []string{"AppID"}},
		{"an app as a number", values{"AppID": int64(7), "AppTenant": tenant}, Rules{App: true}, []string{"AppID"}},
		{"an app of no kind", values{"AppID": nil, "AppTenant": nil}, Rules{App: true}, []string{"AppID", "AppTenant"}},

		{"updates that mean nothing", values{"Updates": "maybe"}, Rules{Updates: Off}, []string{"Updates"}},
		{"updates that allow everything", values{"Updates": "install"}, Rules{Updates: Off}, []string{"Updates"}},
		{"updates in capitals", values{"Updates": "Tell"}, Rules{Updates: Off}, []string{"Updates"}},
		{"updates that are empty", values{"Updates": ""}, Rules{Updates: Off}, []string{"Updates"}},
		{"updates as a switch", values{"Updates": false}, Rules{Updates: Off}, []string{"Updates"}},
		{"updates as a number", values{"Updates": int64(0)}, Rules{Updates: Off}, []string{"Updates"}},

		{"a time of nothing", values{"ClipboardSeconds": int64(0)}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time below nothing", values{"ClipboardSeconds": int64(-30)}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time below nothing in JSON", values{"ClipboardSeconds": float64(-30)}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"half a second", values{"ClipboardSeconds": 30.5}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time as text", values{"ClipboardSeconds": "60"}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time as a switch", values{"ClipboardSeconds": true}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time that no clock counts", values{"ClipboardSeconds": int64(math.MaxInt32) + 1}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time without an end", values{"ClipboardSeconds": math.Inf(1)}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},
		{"a time that is no number", values{"ClipboardSeconds": math.NaN()}, Rules{ClipboardSeconds: Shortest}, []string{"ClipboardSeconds"}},

		{"files as text", values{"FilesWithSecrets": "true"}, Rules{NoFiles: true}, []string{"FilesWithSecrets"}},
		{"files as a number that is no switch", values{"FilesWithSecrets": int64(2)}, Rules{NoFiles: true}, []string{"FilesWithSecrets"}},
		{"files as half a switch", values{"FilesWithSecrets": 0.5}, Rules{NoFiles: true}, []string{"FilesWithSecrets"}},
		{"files of no kind", values{"FilesWithSecrets": nil}, Rules{NoFiles: true}, []string{"FilesWithSecrets"}},
		{"files as a list", values{"FilesWithSecrets": []any{false}}, Rules{NoFiles: true}, []string{"FilesWithSecrets"}},

		{"one that is clear among others", values{"Updates": "tell", "ClipboardSeconds": "a minute", "FilesWithSecrets": map[string]any{}},
			Rules{Updates: Tell, ClipboardSeconds: Shortest, NoFiles: true}, []string{"ClipboardSeconds", "FilesWithSecrets"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := understand(tt.values)
			if got := told(t, r, tt.unclear...); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			// Somebody else may read the screen, and a value can be anything.
			for _, v := range tt.values {
				if text, ok := v.(string); ok && text != "" && strings.Contains(r.Unclear, text) {
					t.Errorf("%q repeats the value %q", r.Unclear, text)
				}
			}
		})
	}
}

// The two names of the app only count together. Where one of them is missing,
// the sentence says so, and not that the organization has set it.
func TestHalfAnApp(t *testing.T) {
	const (
		noTenant = "Your organization has set AppID without AppTenant, and the two only count together, so nobody can sign in with the browser."
		noApp    = "Your organization has set AppTenant without AppID, and the two only count together, so nobody can sign in with the browser."
	)
	for _, tt := range []struct {
		values map[string]any
		want   Rules
	}{
		{map[string]any{"AppID": app}, Rules{App: true, Unclear: noTenant}},
		{map[string]any{"AppTenant": tenant}, Rules{App: true, Unclear: noApp}},
		// What is there can be wrong as well, and that is told of it alone.
		{map[string]any{"AppID": "strongroom"}, Rules{App: true, Unclear: noTenant + " Your organization has set AppID in a way that Strongroom does not understand, so the strictest counts there."}},
		{map[string]any{"AppTenant": nil, "Updates": "maybe"}, Rules{App: true, Updates: Off, Unclear: noApp + " Your organization has set AppTenant and Updates in a way that Strongroom does not understand, so the strictest counts there."}},
	} {
		if got := understand(tt.values); got != tt.want {
			t.Errorf("%v: got %+v, want %+v", tt.values, got, tt.want)
		}
	}
	// Where both are there, nothing is missing.
	if got := understand(map[string]any{"AppID": app, "AppTenant": "contoso.com"}); strings.Contains(got.Unclear, "without") || !strings.Contains(got.Unclear, "has set AppTenant in a way") {
		t.Errorf("both, and one of them wrong: says %q", got.Unclear)
	}
}

// Rules that are there and that nobody can read count as all of them.
func TestRulesThatCannotBeRead(t *testing.T) {
	r := unreadable()
	if r.Unclear == "" {
		t.Error("says nothing about it")
	}
	if r.Unclear = ""; r != strictest {
		t.Errorf("got %+v, want %+v", r, strictest)
	}
}

func TestRulesInJSON(t *testing.T) {
	got := fromJSON([]byte(`{"AppID": "` + app + `", "AppTenant": "` + tenant + `", "Updates": "off", "ClipboardSeconds": 120, "FilesWithSecrets": false}`))
	if want := (Rules{App: true, AppID: app, AppTenant: tenant, Updates: Off, ClipboardSeconds: 120, NoFiles: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := fromJSON([]byte(`{}`)); got != (Rules{}) {
		t.Errorf("an empty object: got %+v", got)
	}
	if got := told(t, fromJSON([]byte(`{"Updates": null, "ClipboardSeconds": [60]}`)), "Updates", "ClipboardSeconds"); got != (Rules{Updates: Off, ClipboardSeconds: Shortest}) {
		t.Errorf("values of no kind: got %+v", got)
	}
	for _, broken := range []string{"", "null", "[]", `"off"`, `{"Updates": "off"`, `{"Updates": "off"} {}`, "Updates=off"} {
		r := fromJSON([]byte(broken))
		if r.Unclear == "" || strings.Contains(r.Unclear, "Updates") {
			t.Errorf("%q: says %q", broken, r.Unclear)
		}
		if r.Unclear = ""; r != strictest {
			t.Errorf("%q: got %+v, want %+v", broken, r, strictest)
		}
	}
}

// The registry of Windows does not tell capitals from small letters in a name,
// so a file does not either. Whoever writes "Update" believes that a rule is
// in force, and nothing is worse than a rule that is not. So a file's names
// that Strongroom does not know are told, and a name that is there twice
// counts as one that was not understood: nobody knows which was meant.
func TestNamesInJSON(t *testing.T) {
	got := fromJSON([]byte(`{"appid": "` + strings.ToUpper(app) + `", "APPTENANT": "` + tenant + `", "updates": "tell", "clipboardSECONDS": 60, "filesWithSecrets": false}`))
	if want := (Rules{App: true, AppID: app, AppTenant: tenant, Updates: Tell, ClipboardSeconds: 60, NoFiles: true}); got != want {
		t.Errorf("names in other capitals: got %+v, want %+v", got, want)
	}

	for _, tt := range []struct {
		file string
		want Rules
		says string
	}{
		{`{"Update": "off"}`, Rules{}, `Strongroom does not know the name "Update" in your organization's rules, so it changes nothing.`},
		{`{"Comment": "hunter2", "Updates ": "off", "": 1, "Comment": 2, "Files": false}`, Rules{},
			`Strongroom does not know the names "Comment", "Updates ", "" and "Files" in your organization's rules, so they change nothing.`},
		// A name can be anything, and it stays text in one line.
		{`{"a\"b\nc": 1, "updates": "off"}`, Rules{Updates: Off}, `Strongroom does not know the name "a\"b\nc" in your organization's rules, so it changes nothing.`},
		{`{"Updates": "sometimes", "Clipboard": 60}`, Rules{Updates: Off},
			`Your organization has set Updates in a way that Strongroom does not understand, so the strictest counts there. Strongroom does not know the name "Clipboard" in your organization's rules, so it changes nothing.`},
	} {
		got := fromJSON([]byte(tt.file))
		if got.Unclear != tt.says {
			t.Errorf("%s: says %q, want %q", tt.file, got.Unclear, tt.says)
		}
		if got.Unclear = ""; got != tt.want {
			t.Errorf("%s: got %+v, want %+v", tt.file, got, tt.want)
		}
	}

	for _, tt := range []struct {
		file    string
		want    Rules
		unclear string
	}{
		{`{"Updates": "tell", "Updates": "tell"}`, Rules{Updates: Off}, "Updates"},
		{`{"Updates": "off", "updates": "tell"}`, Rules{Updates: Off}, "Updates"},
		{`{"ClipboardSeconds": 600, "ClipboardSeconds": 60}`, Rules{ClipboardSeconds: Shortest}, "ClipboardSeconds"},
		{`{"FilesWithSecrets": false, "FILESWITHSECRETS": true}`, Rules{NoFiles: true}, "FilesWithSecrets"},
		{`{"FilesWithSecrets": null, "FilesWithSecrets": true}`, Rules{NoFiles: true}, "FilesWithSecrets"},
		{`{"AppID": "` + app + `", "AppTenant": "` + tenant + `", "appId": "` + app + `"}`, Rules{App: true}, "AppID"},
	} {
		if got := told(t, fromJSON([]byte(tt.file)), tt.unclear); got != tt.want {
			t.Errorf("%s: got %+v, want %+v", tt.file, got, tt.want)
		}
	}
}
