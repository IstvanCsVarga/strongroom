package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// opens has the user choose a file with this in it.
func (f *fixture) opens(t *testing.T, content string) {
	t.Helper()
	f.pick = filepath.Join(f.folder, "secrets.csv")
	if err := os.WriteFile(f.pick, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestImportSecrets(t *testing.T) {
	for name, tt := range map[string]struct {
		file string
		want map[string][2]string // value and content type
	}{
		"plain":              {"name,value\na,one\nb,two", map[string][2]string{"a": {"one"}, "b": {"two"}}},
		"in another order":   {"Content Type, VALUE ,Name\ntext/plain,one,a\n,two,b\n", map[string][2]string{"a": {"one", "text/plain"}, "b": {"two"}}},
		"from Excel":         {"\ufeffname;value;contentType\r\na;one,two;x\r\nb;\"x;\"\"y\"\"\";\r\n", map[string][2]string{"a": {"one,two", "x"}, "b": {`x;"y"`}}},
		"lines in a value":   {"name,value\na,\"one\ntwo\n\"\nb, x ", map[string][2]string{"a": {"one\ntwo\n"}, "b": {" x "}}},
		"breaks of Windows":  {"name,value\r\na,\"one\r\ntwo\"\r\nb,\"say \"\"x\r\n\"\"\"\r\n", map[string][2]string{"a": {"one\r\ntwo"}, "b": {"say \"x\r\n\""}}},
		"empty rows":         {"name,value\na,one\n,\nb,two\n,\n,\n", map[string][2]string{"a": {"one"}, "b": {"two"}}},
		"a name with spaces": {"name,value\n a ,one\n", map[string][2]string{"a": {"one"}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.opens(t, tt.file)
			got, err := f.ImportSecrets(t.Context(), "payments-prod")
			if err != nil || got.Problem != nil || len(got.Created) != len(tt.want) || len(got.Skipped) != 0 {
				t.Fatalf("got %+v, %v", got, err)
			}
			for name, want := range tt.want {
				value, err := f.Reveal(t.Context(), "payments-prod", name, "")
				if err != nil || value != want[0] {
					t.Errorf("%s is %q, %v, want %q", name, value, err, want[0])
				}
				if v, err := f.Versions(t.Context(), "payments-prod", azure.Secret, name); err != nil || len(v) != 1 || v[0].ContentType != want[1] || !v[0].Enabled {
					t.Errorf("%s: got %+v, %v", name, v, err)
				}
			}
			if _, err := os.Stat(f.pick); err != nil {
				t.Errorf("the user's file: %v", err)
			}
		})
	}
}

// What is wrong with a file is said without anything of what is in it: the first
// line can hold a secret as well, if somebody has forgotten the names.
func TestImportRefusesTheWholeFile(t *testing.T) {
	many := "name,value\n"
	for i := range 1001 {
		many += fmt.Sprintf("n%d,hunter2\n", i)
	}
	for name, tt := range map[string][2]string{
		"empty":                  {"", "name and value"},
		"only names of columns":  {"name,value\n", "no secrets"},
		"no names of columns":    {"db,hunter2\n", "name and value"},
		"a column too many":      {"name,value,hunter2\na,hunter2,x\n", "name and value"},
		"a column twice":         {"name,value,value\na,hunter2,hunter2\n", "name and value"},
		"no values":              {"name,content type\na,hunter2\n", "name and value"},
		"a name that cannot be":  {"name,value\na,x\nhunter2!,x\n", "line 3"},
		"after lines in a value": {"name,value\na,\"x\n\ny\"\nhunter2_,x\n", "line 5"},
		"no name":                {"name,value\na,x\n,hunter2\n", "line 3: there is no name"},
		"a name twice":           {"name,value\nhunter2,x\nb,x\nHunter2,y\n", "line 4"},
		"no value":               {"name,value\na,\n", "line 2"},
		"too long a value":       {"name,value\na," + strings.Repeat("hunter2", 4000) + "\n", "line 2"},
		"too long a type":        {"name,value,contentType\na,x," + strings.Repeat("hunter2", 40) + "\n", "line 2"},
		"a type with a break":    {"name,value,contentType\na,x,\"hunter2\nClick Create\"\n", "line 2"},
		"too few fields":         {"name,value\na\n", "line 2"},
		"a quote that stays":     {"name,value\na,\"hunter2\n", "line"},
		"not text":               {"name,value\na,hunter2\xff\xfe\n", "UTF-8"},
		"another kind of file":   {"PK\x03\x04hunter2\x00", "name and value"},
		"too many":               {many, "1,000"},
		"too large":              {"name,value\na," + strings.Repeat("hunter2", 2_000_000), "MB"},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.opens(t, tt[0])
			got, err := f.ImportSecrets(t.Context(), "payments-prod")
			if got != nil || err == nil || !strings.Contains(err.Error(), tt[1]) || strings.Contains(strings.ToLower(err.Error()), "hunter2") {
				t.Errorf("got %+v, %v, want something about %q", got, err, tt[1])
			}
			if len(f.questions) != 0 || len(f.changes()) != 0 {
				t.Errorf("asked %+v, sent %v", f.questions, f.changes())
			}
		})
	}
	// A file that cannot be read is said without where it is, and it is not the
	// network that is in trouble.
	f := signedIn(t)
	for _, pick := range []string{f.folder, filepath.Join(f.folder, "gone.csv")} {
		f.pick = pick
		if got, err := f.ImportSecrets(t.Context(), "payments-prod"); got != nil || err == nil || strings.Contains(err.Error(), f.folder) || reason(err) != azure.Other {
			t.Errorf("%s: got %+v, %v, which is called %q", pick, got, err, reason(err))
		}
	}
	f.pick = ""
	if got, err := f.ImportSecrets(t.Context(), "payments-prod"); got != nil || err != nil {
		t.Errorf("no file: got %+v, %v", got, err)
	}
}

// Secrets that are there stay as they are, also if they are on a later page of
// the list or somebody else was faster.
func TestImportLeavesOthersAlone(t *testing.T) {
	f := signedIn(t)
	f.opens(t, "name,value\nAPI-key-29,new\nfresh,new\nfaster,new\nlast,new\n")
	f.answer = func(Question) bool {
		theirs := &fakeazure.Object{Name: "faster", Versions: []*fakeazure.Version{{ID: versionA, Value: "theirs"}}}
		f.azure.Change(func() { f.vaults[0].Secrets = append(f.vaults[0].Secrets, theirs) })
		return true
	}
	got, err := f.ImportSecrets(t.Context(), "payments-prod")
	if err != nil || !slices.Equal(got.Created, []string{"fresh", "last"}) || !slices.Equal(got.Skipped, []string{"API-key-29", "faster"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for name, want := range map[string]string{"api-key-29": "value 29", "faster": "theirs"} {
		if v, err := f.Reveal(t.Context(), "payments-prod", name, ""); err != nil || v != want {
			t.Errorf("%s is %q now, %v", name, v, err)
		}
	}
	f.questions = nil
	if got, err := f.ImportSecrets(t.Context(), "payments-prod"); err != nil || len(got.Created) != 0 || len(got.Skipped) != 4 || len(f.questions) != 0 {
		t.Errorf("again: got %+v, %v, asked %+v", got, err, f.questions)
	}
}

// If nobody knows what the vault has, nothing is created there. An answer
// without a list does not say it: every name in the file would look free.
func TestImportNeedsToKnowWhatIsThere(t *testing.T) {
	f := signedIn(t)
	f.opens(t, "name,value\nAPI-key-29,new\nfresh,new\n")
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/secrets" || r.Header.Get("Authorization") == "" {
			return false
		}
		_, _ = w.Write([]byte(`{}`))
		return true
	}
	if got, err := f.ImportSecrets(t.Context(), "payments-prod"); got != nil || reason(err) != azure.Intercepted {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// Azure keeps the names of deleted secrets, and does not say so before somebody
// wants one. That must not end every import at the same place.
func TestImportWithNamesOfDeletedSecrets(t *testing.T) {
	f := signedIn(t)
	old := func(name string, managed bool) *fakeazure.Deleted {
		return &fakeazure.Deleted{Object: &fakeazure.Object{Name: name, Versions: []*fakeazure.Version{{ID: versionA, Value: "x", Managed: managed}}}}
	}
	// The one that belonged to a certificate is not among those that can be brought back.
	f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{old("old", false), old("web-old", true)} })
	f.opens(t, "name,value\na,new\nOLD,new\nweb-old,new\nb,new\n")
	got, err := f.ImportSecrets(t.Context(), "payments-prod")
	if err != nil || got.Problem != nil || !slices.Equal(got.Created, []string{"a", "b"}) || !slices.Equal(got.Deleted, []string{"OLD", "web-old"}) || len(got.Skipped) != 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	if q := f.questions[0]; q.Title != "Create 3 secrets?" || !strings.Contains(q.Text, "deleted secrets or certificates have these names: OLD.") {
		t.Errorf("asked %+v", q)
	}
	// Without the list of deleted ones it works all the same.
	f.azure.Change(func() { f.vaults[0].Forgets, f.vaults[0].Deleted = true, nil })
	f.opens(t, "name,value\nc,new\n")
	if got, err := f.ImportSecrets(t.Context(), "payments-prod"); err != nil || len(got.Created) != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Nobody is asked anything once they have turned to something else.
func TestImportAfterTheUserHasLeft(t *testing.T) {
	for name, leave := range map[string]func(*fixture){
		"signed out":        func(f *fixture) { f.SignOut(t.Context()) },
		"in another tenant": func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
		"given up":          func(f *fixture) { f.giveUp() },
	} {
		f := signedIn(t)
		f.opens(t, "name,value\na,hunter2\n")
		ctx, cancel := context.WithCancel(t.Context())
		f.giveUp = cancel
		f.o.OpenPath = func(string, ...string) (string, error) { leave(f); return f.pick, nil }
		if got, err := f.ImportSecrets(ctx, "payments-prod"); got != nil || err != nil || len(f.questions) != 0 {
			t.Errorf("%s: got %+v, %v, asked %+v", name, got, err, f.questions)
		}
	}
}

func TestImportSaysWhatItDoes(t *testing.T) {
	f := signedIn(t)
	file := "name,value\n"
	for i := range 25 {
		file += fmt.Sprintf("n%02d,\"hunter2\n\"\n", i)
	}
	f.opens(t, file)
	f.answer = func(Question) bool { return false }
	if got, err := f.ImportSecrets(t.Context(), "payments-prod"); got != nil || err != nil {
		t.Errorf("got %+v, %v", got, err)
	}
	q := f.questions[0]
	for _, part := range []string{"Create 25 secrets?", "n00, n01", "n11 and 13 more", "25 values begin or end with a space or a line break"} {
		if !strings.Contains(q.Title+"\n"+q.Text, part) {
			t.Errorf("the question does not say %q: %+v", part, q)
		}
	}
	if strings.Contains(q.Text, "hunter2") {
		t.Errorf("asked %+v", q)
	}
	f.questions = nil
	f.opens(t, "name,value\none,\" x\"\n")
	if _, err := f.ImportSecrets(t.Context(), "payments-prod"); err != nil || f.questions[0].Title != "Create one?" || f.questions[0].Text != "In payments-prod.\n1 value begins or ends with a space or a line break." {
		t.Errorf("asked %+v, %v", f.questions, err)
	}
}

// It stops at the first trouble, and says how far it has come and which ones
// were not tried. If Azure gave no clear answer, the one where it has stopped
// may have been created. A yes that names another secret is no clear answer
// either.
func TestImportThatStops(t *testing.T) {
	const file = "name,value\na,hunter2\nb,hunter2\nc,hunter2\n"
	for name, tt := range map[string]struct {
		status int
		want   azure.Reason
	}{"refused": {http.StatusBadRequest, azure.Other}, "unclear": {http.StatusGatewayTimeout, azure.Unsure}, "a yes about another secret": {http.StatusOK, azure.Unsure}} {
		f := signedIn(t)
		f.opens(t, file)
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut || !strings.HasSuffix(r.URL.Path, "/b") || r.Header.Get("Authorization") == "" {
				return false
			}
			w.WriteHeader(tt.status)
			if tt.status == http.StatusOK {
				_, _ = w.Write([]byte(`{"id":"https://payments-prod.vault.azure.net/secrets/c/` + versionA + `","value":"hunter2"}`))
				return true
			}
			_, _ = w.Write([]byte(`{"error":{"code":"BadParameter","message":"not this one"},"value":"hunter2"}`))
			return true
		}
		got, err := f.ImportSecrets(t.Context(), "payments-prod")
		if err != nil || got.Problem == nil || got.Problem.Reason != tt.want || strings.Contains(got.Problem.Message, "hunter2") || !reflect.DeepEqual(got, &Imported{Created: []string{"a"}, Failed: "b", Rest: []string{"c"}, Problem: got.Problem}) {
			t.Errorf("%s: got %+v, %+v, %v", name, got, got.Problem, err)
		}
		if sent := f.changes(); len(sent) != 2 {
			t.Errorf("%s: sent %v", name, sent)
		}
	}
	// No further secret is started for somebody who has turned to something
	// else, and no secret is the trouble then. The one that was started before is
	// still sent. If the window gives up while Azure is at work, nobody knows
	// what has come of that.
	for name, tt := range map[string]struct {
		leave func(*fixture)
		want  Imported
		says  string
	}{
		"signed out":        {func(f *fixture) { f.SignOut(t.Context()) }, Imported{Created: []string{"a"}, Rest: []string{"b", "c"}}, errMeanwhile.Error()},
		"in another tenant": {func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, Imported{Created: []string{"a"}, Rest: []string{"b", "c"}}, errMeanwhile.Error()},
		"given up":          {func(f *fixture) { f.giveUp() }, Imported{Failed: "a", Rest: []string{"b", "c"}}, "no answer to it could be read"},
	} {
		f := signedIn(t)
		f.opens(t, file)
		ctx, cancel := context.WithCancel(t.Context())
		f.giveUp = cancel
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut {
				tt.leave(f)
			}
			return false
		}
		got, err := f.ImportSecrets(ctx, "payments-prod")
		if err != nil || got.Problem == nil || !strings.Contains(got.Problem.Message, tt.says) {
			t.Fatalf("%s: got %+v, %+v, %v", name, got, got.Problem, err)
		}
		if tt.want.Problem = got.Problem; !reflect.DeepEqual(got, &tt.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
		}
		if sent := f.changes(); len(sent) != 1 {
			t.Errorf("%s: sent %v", name, sent)
		}
	}
}

// People can end a long import between two secrets. The one that is under way
// is finished and not cut off, and the window hears which ones were not tried.
// Meanwhile it can ask how far the import has come.
func TestImportThatTheUserStops(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	const file = "name,value\na,hunter2\nAPI-key-29,hunter2\nb,hunter2\nc,hunter2\nd,hunter2\n"
	f.opens(t, file)
	var during []Progress
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && r.Header.Get("Authorization") != "" {
			during = append(during, f.Creating())
		}
		if len(during) == 3 { // the second one is on its way
			f.StopCreating()
		}
		return false
	}
	// Until the yes, nothing is on its way.
	f.answer = func(Question) bool {
		during = append(during, f.Creating())
		return true
	}
	got, err := f.ImportSecrets(ctx, "payments-prod")
	if err != nil || !reflect.DeepEqual(got, &Imported{Created: []string{"a", "b"}, Skipped: []string{"API-key-29"}, Rest: []string{"c", "d"}}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !slices.Equal(during, []Progress{{}, {Done: 0, Of: 4}, {Done: 1, Of: 4}}) {
		t.Errorf("it said %+v", during)
	}
	if sent := f.changes(); !slices.Equal(sent, []string{"PUT payments-prod /secrets/a", "PUT payments-prod /secrets/b"}) {
		t.Errorf("sent %q", sent)
	}
	// Nothing runs any more, so there is nothing to tell: the window would take
	// it for the progress of the next one.
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("after a stop: it says %+v", got)
	}
	// That was about the import that ran, and not about the next one.
	f.azure.Intercept, f.answer = nil, nil
	if got, err := f.ImportSecrets(ctx, "payments-prod"); err != nil || !reflect.DeepEqual(got, &Imported{Created: []string{"c", "d"}, Skipped: []string{"a", "API-key-29", "b"}}) {
		t.Errorf("the next one: got %+v, %v", got, err)
	}
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("after the end: it says %+v", got)
	}

	// Whoever stops it before the question is not asked.
	f = signedIn(t)
	f.opens(t, file)
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/deletedsecrets" {
			f.StopCreating()
		}
		return false
	}
	if got, err := f.ImportSecrets(ctx, "payments-prod"); got != nil || err != nil || len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("before the question: got %+v, %v, asked %+v, sent %q", got, err, f.questions, f.changes())
	}

	// One at a time, be it a copy or an import: "stop" and "how far" are about
	// the one that runs.
	const already = "already copying, importing or changing"
	f = signedIn(t)
	f.opens(t, file)
	f.answer = func(Question) bool {
		f.answer = nil
		if got, err := f.ImportSecrets(ctx, "payments-prod"); got != nil || err == nil || !strings.Contains(err.Error(), already) {
			t.Errorf("a second import: got %+v, %v", got, err)
		}
		if got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-dev", ""); got != nil || err == nil || !strings.Contains(err.Error(), already) {
			t.Errorf("a copy during an import: got %+v, %v", got, err)
		}
		return true
	}
	if got, err := f.ImportSecrets(ctx, "payments-prod"); err != nil || len(got.Created) != 4 || len(f.questions) != 1 || len(f.changes()) != 4 {
		t.Errorf("got %+v, %v, asked %+v, sent %q", got, err, f.questions, f.changes())
	}
	f.answer = func(Question) bool {
		f.answer = nil
		if got, err := f.ImportSecrets(ctx, "payments-prod"); got != nil || err == nil || !strings.Contains(err.Error(), already) {
			t.Errorf("an import during a copy: got %+v, %v", got, err)
		}
		return true
	}
	if got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-dev", ""); err != nil || len(got.Created) != 1 || len(f.questions) != 2 {
		t.Errorf("the copy: got %+v, %v, asked %+v", got, err, f.questions)
	}
}
