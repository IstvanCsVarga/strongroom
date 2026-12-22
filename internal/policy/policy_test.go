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
		{"an app without its tenant", values{"AppID": app}, Rules{App: true}, []string{"AppTenant"}},
		{"a tenant without its app", values{"AppTenant": tenant}, Rules{App: true}, []string{"AppID"}},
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
	got := fromJSON([]byte(`{"AppID": "` + app + `", "AppTenant": "` + tenant + `", "Updates": "off", "ClipboardSeconds": 120, "FilesWithSecrets": false, "Comment": "from IT"}`))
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
