package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// theirs is a secret that somebody else has made.
func theirs(name string) *fakeazure.Object {
	return &fakeazure.Object{Name: name, Versions: []*fakeazure.Version{{ID: versionA, Value: "theirs"}}}
}

// values lists the requests for the values of secrets. The first one to a
// vault is sent twice, because it has to ask how to sign in.
func (f *fixture) values() []string {
	return slices.Compact(slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.HasPrefix(r, "GET ") || !strings.HasSuffix(r, "/") }))
}

// "The new region needs the same secrets." Go reads each secret from the one
// vault and creates it in the other, one after the other. The window sends
// names and gets names, and never a value.
func TestCopySecrets(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	from, until := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC), time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)
	f.azure.Change(func() {
		v := f.vaults[0].Secrets[0].Versions[1]
		v.NotBefore, v.Expires = from, until
	})
	got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00", "API-KEY-01"}, "Payments-Dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-00", "api-key-01"}}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "value 0") {
		t.Errorf("the window gets %s, %v", text, err)
	}
	// One after the other, and each one once.
	asked := slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, "/secrets/") })
	if want := []string{
		"GET payments-prod /secrets/api-key-00/", "GET payments-dev /secrets/api-key-00/versions", "PUT payments-dev /secrets/api-key-00",
		"GET payments-prod /secrets/api-key-01/", "GET payments-dev /secrets/api-key-01/versions", "PUT payments-dev /secrets/api-key-01",
	}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q", asked)
	}
	for name, want := range map[string]string{"api-key-00": "value 00", "api-key-01": "value 01"} {
		if value, err := f.Reveal(ctx, "payments-dev", name, ""); err != nil || value != want {
			t.Errorf("%s is %q, %v, want %q", name, value, err, want)
		}
		v, err := f.Versions(ctx, "payments-dev", azure.Secret, name)
		if err != nil || len(v) != 1 || !v[0].Enabled || v[0].ContentType != "text/plain" || v[0].Tags["team"] != "team"+name[8:] {
			t.Fatalf("%s: got %+v, %v", name, v, err)
		}
		if dated := name == "api-key-00"; dated != (v[0].Expires != nil && v[0].Expires.Equal(until)) || dated != (v[0].NotBefore != nil && v[0].NotBefore.Equal(from)) {
			t.Errorf("%s is valid from %v to %v", name, v[0].NotBefore, v[0].Expires)
		}
	}
	// The secrets themselves are as they were.
	if v, err := f.Versions(ctx, "payments-prod", azure.Secret, "api-key-00"); err != nil || len(v) != 2 {
		t.Errorf("got %+v, %v", v, err)
	}

	// A copy under another name can stay in the vault.
	got, err = f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-prod", "api-key-new")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-new"}}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if value, err := f.Reveal(ctx, "payments-prod", "api-key-new", ""); err != nil || value != "value 00" {
		t.Errorf("got %q, %v", value, err)
	}
	if v, err := f.Versions(ctx, "payments-prod", azure.Secret, "api-key-00"); err != nil || len(v) != 2 {
		t.Errorf("got %+v, %v", v, err)
	}
	if sent := f.changes(); len(sent) != 3 {
		t.Errorf("sent %v", sent)
	}
	if got, err := f.CopySecrets(ctx, "payments-prod", nil, "payments-dev", ""); err != nil || !reflect.DeepEqual(got, &Copied{}) || len(f.questions) != 2 {
		t.Errorf("no secrets: got %+v, %v after %+v", got, err, f.questions)
	}
}

// One yes is for all of them. The question has their number, the first names,
// and where they come from and go to, and says that their values are read. A
// secret that has expired is copied as it is, and the question says that too.
func TestCopySaysWhatItDoes(t *testing.T) {
	f := signedIn(t)
	f.answer = func(Question) bool { return false }
	f.azure.Change(func() {
		f.vaults[0].Secrets[1].Versions[1].Expires = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)
		for _, n := range []int{2, 20, 21, 22, 23} {
			f.vaults[0].Secrets[n].Versions[1].Expires = time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
		}
	})
	var names []string
	for i := range 30 {
		names = append(names, fmt.Sprintf("api-key-%02d", i))
	}
	const more = ", and the log of payments-prod will show that. The content type, the tags and the dates go along. Older versions do not."
	for _, tt := range []struct {
		names        []string
		from, to, as string
		want         Question
	}{
		// The window can write the names of both vaults as it likes. The question
		// has Azure's.
		{names, "PAYMENTS-PROD", "PAYMENTS-DEV", "", Question{
			"Copy 30 secrets to payments-dev?",
			"From payments-prod: api-key-00, api-key-01, api-key-02, api-key-03, api-key-04, api-key-05, api-key-06, api-key-07, api-key-08, api-key-09, api-key-10, api-key-11 and 18 more.\nStrongroom reads their values for this" + more +
				"\n5 of them have expired, and their copies keep those dates: api-key-02, api-key-20, api-key-21 and 2 more.",
			"Copy",
		}},
		{names[2:4], "payments-prod", "payments-dev", "", Question{
			"Copy 2 secrets to payments-dev?",
			"From payments-prod: api-key-02, api-key-03.\nStrongroom reads their values for this" + more + "\n1 of them has expired, and its copy keeps that date: api-key-02.",
			"Copy",
		}},
		{names[:1], "payments-prod", "payments-dev", "", Question{"Copy api-key-00 to payments-dev?", "From payments-prod.\nStrongroom reads its value for this" + more, "Copy"}},
		{names[:1], "payments-prod", "payments-dev", "api-key-00", Question{"Copy api-key-00 to payments-dev?", "From payments-prod.\nStrongroom reads its value for this" + more, "Copy"}},
		{names[:1], "Payments-Prod", "PAYMENTS-PROD", "new-key", Question{"Copy api-key-00 to payments-prod as new-key?", "From payments-prod.\nStrongroom reads its value for this" + more, "Copy"}},
		{names[1:2], "payments-prod", "payments-dev", "", Question{"Copy api-key-01 to payments-dev?", "From payments-prod.\nStrongroom reads its value for this" + more, "Copy"}},
		{names[2:3], "payments-prod", "payments-dev", "", Question{"Copy api-key-02 to payments-dev?", "From payments-prod.\nStrongroom reads its value for this" + more + "\nIt has expired, and the copy keeps that date.", "Copy"}},
	} {
		f.questions = nil
		if got, err := f.CopySecrets(t.Context(), tt.from, tt.names, tt.to, tt.as); got != nil || err != nil {
			t.Errorf("got %+v, %v after a no", got, err)
		}
		if !reflect.DeepEqual(f.questions, []Question{tt.want}) {
			t.Errorf("asked %+v, want %+v", f.questions, tt.want)
		}
	}
}

// Before the yes, and after a no, Strongroom has looked at the lists of both
// vaults and at nothing else. No value was read, and nothing was sent.
func TestCopyReadsNoValueBeforeTheYes(t *testing.T) {
	f := signedIn(t)
	lists := []string{"GET payments-prod /secrets", "GET payments-dev /secrets", "GET payments-dev /deletedsecrets"}
	onlyTheLists := func(when string) {
		t.Helper()
		asked := append(f.asksFor("payments-prod"), f.asksFor("payments-dev")...)
		if len(asked) == 0 || slices.ContainsFunc(asked, func(r string) bool { return !slices.Contains(lists, r) }) {
			t.Errorf("%s: asked for %q", when, asked)
		}
	}
	f.answer = func(Question) bool {
		onlyTheLists("at the question")
		return false
	}
	if got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); got != nil || err != nil || len(f.questions) != 1 {
		t.Fatalf("got %+v, %v after %+v", got, err, f.questions)
	}
	onlyTheLists("after a no")
	f.answer = nil
	if got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); err != nil || len(got.Created) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if read := f.values(); !slices.Equal(read, []string{"GET payments-prod /secrets/api-key-00/", "GET payments-prod /secrets/api-key-01/"}) {
		t.Errorf("after a yes: read %q", read)
	}
}

// Nothing that the other vault has is replaced, and nothing is copied that
// Azure would not give out or take. The question and the window say what stays
// behind, and why.
func TestCopyLeavesOthersAlone(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() {
		f.vaults[0].AddCertificate("tls", "tls", time.Unix(1, 0), time.Unix(2, 0))
		f.vaults[0].Secrets[4].Versions[1].Disabled = true
		// Theirs is on the second page of the list, and written in another way.
		for i := range 30 {
			f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs(fmt.Sprintf("other-%02d", i)))
		}
		f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs("API-Key-02"))
		f.vaults[0].Secrets[2].Versions[1].Expires = time.Unix(1, 0)
		f.vaults[1].Deleted = []*fakeazure.Deleted{{Object: theirs("Api-Key-03")}}
	})
	// A name can come twice. It is still one secret.
	names := []string{"api-key-01", "api-key-02", "api-key-03", "api-key-04", "api-key-05", "tls", "not-there", "API-KEY-01", "TLS", "Not-There"}
	got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
	want := &Copied{
		Created: []string{"api-key-01", "api-key-05"}, Skipped: []string{"api-key-02"}, Deleted: []string{"api-key-03"},
		Left: []string{"api-key-04", "tls"}, Missing: []string{"not-there"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	q := f.questions[0]
	for _, part := range []string{
		"Copy 2 secrets to payments-dev?\nFrom payments-prod: api-key-01, api-key-05.\n",
		"\nAlready in payments-dev, and left as they are: 1 (api-key-02).",
		"\nLeft out, because deleted secrets or certificates of payments-dev have these names: 1 (api-key-03).",
		"\nLeft out, because they are disabled or belong to a certificate: 2 (api-key-04, tls).",
	} {
		if !strings.Contains(q.Title+"\n"+q.Text, part) {
			t.Errorf("the question does not say %q: %+v", part, q)
		}
	}
	// What the vault does not have is in no question: the window could have made
	// it up. Neither is the date of one that does not go.
	if strings.Contains(q.Text, "not-there") || strings.Contains(q.Text, "expired") {
		t.Errorf("asked %+v", q)
	}
	if value, err := f.Reveal(ctx, "payments-dev", "api-key-02", ""); err != nil || value != "theirs" {
		t.Errorf("theirs is %q now, %v", value, err)
	}
	if sent := f.changes(); !slices.Equal(sent, []string{"PUT payments-dev /secrets/api-key-01", "PUT payments-dev /secrets/api-key-05"}) {
		t.Errorf("sent %v", sent)
	}
	// Nobody is asked about a copy of nothing.
	f.questions = nil
	got, err = f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
	if err != nil || len(got.Created) != 0 || !slices.Equal(got.Skipped, []string{"api-key-01", "api-key-02", "api-key-05"}) || len(f.questions) != 0 || len(f.changes()) != 2 {
		t.Errorf("again: got %+v, %v, asked %+v", got, err, f.questions)
	}
	got, err = f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-prod", "API-KEY-09")
	if err != nil || !reflect.DeepEqual(got, &Copied{Skipped: []string{"API-KEY-09"}}) || len(f.questions) != 0 {
		t.Errorf("a name that is taken: got %+v, %v, asked %+v", got, err, f.questions)
	}
}

// If nobody knows what the other vault has, nothing goes there. Its deleted
// secrets are another matter: not every vault lists them, and Azure refuses
// their names by itself. That must not end every copy at the same place.
func TestCopyNeedsToKnowWhatIsThere(t *testing.T) {
	f := signedIn(t)
	names := []string{"api-key-00", "api-key-01", "api-key-02"}
	f.azure.Change(func() {
		f.vaults[1].Forgets, f.vaults[1].Deleted = true, []*fakeazure.Deleted{{Object: theirs("api-key-01")}}
	})
	got, err := f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-00", "api-key-02"}, Deleted: []string{"api-key-01"}}) {
		t.Errorf("got %+v, %v", got, err)
	}

	// The window hears which of the two vaults it is that does not answer, so
	// that people know where to ask for what.
	for n, vault := range []string{"payments-prod", "payments-dev"} {
		f = signedIn(t)
		f.azure.Change(func() { f.vaults[n].Refuse = fakeazure.NoRole })
		got, err := f.CopySecrets(t.Context(), "Payments-Prod", names, "Payments-Dev", "")
		if err != nil || got == nil || got.Problem == nil || got.Problem.Reason != azure.NoRole || !reflect.DeepEqual(got, &Copied{Vault: vault, Problem: got.Problem}) {
			t.Errorf("%s: got %+v, %v", vault, got, err)
		}
		if len(f.questions) != 0 || len(f.values()) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s: asked %+v, read %q, sent %q", vault, f.questions, f.values(), f.changes())
		}
	}
	// An answer without a list does not say what a vault has either. All names
	// would look free in the vault that the secrets go to, and no secret would
	// seem to be in the one that they come from.
	for _, vault := range []string{"payments-prod", "payments-dev"} {
		f = signedIn(t)
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/secrets" || !strings.HasPrefix(r.URL.Hostname(), vault+".") || r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = w.Write([]byte(`{}`))
			return true
		}
		got, err := f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
		if err != nil || got == nil || got.Problem == nil || got.Problem.Reason != azure.Intercepted || !reflect.DeepEqual(got, &Copied{Vault: vault, Problem: got.Problem}) {
			t.Errorf("%s without a list: got %+v, %v", vault, got, err)
		}
		if len(f.questions) != 0 || len(f.values()) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s without a list: asked %+v, read %q, sent %q", vault, f.questions, f.values(), f.changes())
		}
	}
	// The same after the yes, when the vaults are looked at once more.
	f = signedIn(t)
	f.answer = func(Question) bool {
		f.azure.Change(func() { f.vaults[1].Refuse = fakeazure.Firewall })
		return true
	}
	got, err = f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
	if err != nil || got == nil || got.Problem == nil || got.Problem.Reason != azure.Firewall || !reflect.DeepEqual(got, &Copied{Vault: "payments-dev", Problem: got.Problem}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.questions) != 1 || len(f.values()) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, read %q, sent %q", f.questions, f.values(), f.changes())
	}
}

// The window chooses where the values go, and whoever runs a vault gets what is
// saved there. A script in the window could choose a vault of its own. So values
// only go to a vault that Azure lists for the user, and the question names it as
// Azure does. A vault that somebody has opened by its name is good to copy from,
// and not to copy to.
func TestCopyNeedsAListedTarget(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Add(&fakeazure.Vault{Name: "build-agents", Unlisted: true, Secrets: []*fakeazure.Object{theirs("a")}})
	f.azure.Add(&fakeazure.Vault{Name: "fabrikam-shop", Tenant: string(other), SubscriptionID: "s", ResourceGroup: "g"})
	if ok, err := f.AllowVault(ctx, "build-agents"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	f.questions = nil
	for _, to := range []string{"build-agents", "Build-Agents", "fabrikam-shop", "no-such-vault", "", "evil.example/", "payments-dev.evil.example", "payments-dev\nClick Copy"} {
		if got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, to, ""); got != nil || err == nil {
			t.Errorf("to %q: got %+v, %v", to, got, err)
		}
	}
	if asked := append(f.asksFor("build-agents"), f.asksFor("fabrikam-shop")...); len(f.questions) != 0 || len(asked) != 0 || len(f.values()) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v and %q, read %q, sent %q", f.questions, asked, f.values(), f.changes())
	}
	if got, err := f.CopySecrets(ctx, "build-agents", []string{"a"}, "payments-dev", ""); err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"a"}}) {
		t.Errorf("from a vault that was opened by its name: got %+v, %v", got, err)
	}

	// What Azure has listed once is not enough either, if it does not now.
	// Strongroom asks for the list again, whatever the window has done since.
	f.azure.Change(func() { f.vaults[1].Unlisted = true })
	if got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-dev", ""); got != nil || err == nil || !strings.Contains(err.Error(), "does not list") {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.questions) != 1 || len(f.changes()) != 1 {
		t.Errorf("asked %+v, sent %q", f.questions, f.changes())
	}
}

// Without Azure's list nobody can tell whose vault it is. The user can open it
// all the same, and nothing is copied to it.
func TestCopyWithoutTheListOfVaults(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
	})
	for _, vault := range []string{"payments-prod", "payments-dev"} {
		if ok, err := f.AllowVault(t.Context(), vault); !ok || err != nil {
			t.Fatalf("got %v, %v", ok, err)
		}
	}
	if got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00"}, "payments-dev", ""); got != nil || err == nil {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.questions) != 2 || len(f.asksFor("payments-dev")) != 0 || len(f.values()) != 0 {
		t.Errorf("asked %+v and %q, read %q", f.questions, f.asksFor("payments-dev"), f.values())
	}
}

// The window sends names, and Go checks each one before it asks Azure or the
// user anything. A copy in the same vault needs another name, which only a
// single secret can get.
func TestCopyChecksWhatTheWindowSends(t *testing.T) {
	f := signedIn(t)
	for name, tt := range map[string]struct {
		names  []string
		to, as string
	}{
		"a name that cannot be":       {[]string{"api-key-00", "a?\nClick Copy to continue"}, "payments-dev", ""},
		"a path":                      {[]string{"../keys/signing"}, "payments-dev", ""},
		"another name that cannot be": {[]string{"api-key-00"}, "payments-dev", "a?\nClick Copy to continue"},
		"another name that is a path": {[]string{"api-key-00"}, "payments-dev", "a/b"},
		"one name for several":        {[]string{"api-key-00", "api-key-01"}, "payments-dev", "new-key"},
		"into the same vault":         {[]string{"api-key-00"}, "payments-prod", ""},
		"several into the same vault": {[]string{"api-key-00", "api-key-01"}, "Payments-Prod", ""},
		"onto itself":                 {[]string{"api-key-00"}, "PAYMENTS-PROD", "API-Key-00"},
	} {
		if got, err := f.CopySecrets(t.Context(), "payments-prod", tt.names, tt.to, tt.as); got != nil || err == nil {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
	if asked := append(f.asksFor("payments-prod"), f.asksFor("payments-dev")...); len(f.questions) != 0 || len(asked) != 0 {
		t.Errorf("asked %+v and %q", f.questions, asked)
	}
}

// The yes is for the secrets that the question was about. If the lists of the
// vaults say by then that others would go, nothing is read and nothing is sent.
func TestCopyOnlyWhatTheUserWasAsked(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03"}
	for name, tt := range map[string]struct {
		meanwhile func(*fixture)
		copied    bool
	}{
		"one is switched off":             {func(f *fixture) { f.vaults[0].Secrets[1].Versions[1].Disabled = true }, false},
		"one is gone":                     {func(f *fixture) { f.vaults[0].Secrets = f.vaults[0].Secrets[1:] }, false},
		"the other vault has one by now":  {func(f *fixture) { f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs("api-key-01")) }, false},
		"a deleted secret has one's name": {func(f *fixture) { f.vaults[1].Deleted = []*fakeazure.Deleted{{Object: theirs("api-key-01")}} }, false},
		"one more could go":               {func(f *fixture) { f.vaults[0].Secrets[2].Versions[1].Disabled = false }, false},
		"another one could go":            {func(f *fixture) { f.vaults[1].Secrets = nil }, false},
		"another one in place of one": {func(f *fixture) {
			f.vaults[0].Secrets[1].Versions[1].Disabled, f.vaults[0].Secrets[2].Versions[1].Disabled = true, false
		}, false},
		// That only changes why one stays behind, and the window says how it is now.
		"what the other vault has is deleted": {func(f *fixture) {
			f.vaults[1].Secrets, f.vaults[1].Deleted = nil, []*fakeazure.Deleted{{Object: theirs("api-key-03")}}
		}, true},
		"nothing": {func(*fixture) {}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.azure.Change(func() {
				f.vaults[0].Secrets[2].Versions[1].Disabled = true
				f.vaults[1].Secrets = []*fakeazure.Object{theirs("api-key-03")}
			})
			f.answer = func(q Question) bool {
				if q.Title != "Copy 2 secrets to payments-dev?" {
					t.Errorf("asked %+v", q)
				}
				f.azure.Change(func() { tt.meanwhile(f) })
				return true
			}
			got, err := f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
			if tt.copied {
				if err != nil || !slices.Equal(got.Created, names[:2]) || !slices.Equal(got.Left, names[2:3]) || len(got.Skipped)+len(got.Deleted) != 1 || (name == "nothing") != slices.Equal(got.Skipped, names[3:]) {
					t.Errorf("got %+v, %v", got, err)
				}
				return
			}
			if got != nil || err == nil || !strings.Contains(err.Error(), "changed meanwhile, so nothing was copied") {
				t.Errorf("got %+v, %v", got, err)
			}
			if len(f.values()) != 0 || len(f.changes()) != 0 {
				t.Errorf("read %q, sent %q", f.values(), f.changes())
			}
		})
	}
}

// It stops at the first trouble, and says how far it has come and where it is:
// in which of the two vaults, and by the name that the secret has there. If
// Azure gave no clear answer, that one may have been created. A yes that names
// the secret in the vault that it came from is no clear answer either. Those
// that were not tried are named too. Whatever a vault has answered, the window
// does not get to see a value.
func TestCopyThatStops(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02"}
	const refusal = `{"error":{"code":"Forbidden","message":"not this one","innererror":{"code":"ForbiddenByRbac"}},"value":"hunter2"}`
	elsewhere := `{"id":"https://payments-prod.vault.azure.net/secrets/api-key-01/` + versionA + `","value":"hunter2"}`
	for name, tt := range map[string]struct {
		method string
		status int
		want   azure.Reason
		vault  string
		sent   int
	}{
		"not read":                    {http.MethodGet, http.StatusForbidden, azure.NoRole, "payments-prod", 1},
		"an answer that is no secret": {http.MethodGet, http.StatusCreated, azure.Intercepted, "payments-prod", 1},
		"refused":                     {http.MethodPut, http.StatusForbidden, azure.NoRole, "payments-dev", 2},
		"unclear":                     {http.MethodPut, http.StatusGatewayTimeout, azure.Unsure, "payments-dev", 2},
		"a yes about the other vault": {http.MethodPut, http.StatusOK, azure.Unsure, "payments-dev", 2},
	} {
		f := signedIn(t)
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != tt.method || !strings.HasPrefix(r.URL.Path, "/secrets/api-key-01") || strings.HasSuffix(r.URL.Path, "/versions") || r.Header.Get("Authorization") == "" {
				return false
			}
			w.WriteHeader(tt.status)
			if tt.status == http.StatusOK {
				_, _ = w.Write([]byte(elsewhere))
				return true
			}
			_, _ = w.Write([]byte(refusal))
			return true
		}
		got, err := f.CopySecrets(t.Context(), "Payments-Prod", names, "Payments-Dev", "")
		if err != nil || got.Problem == nil || got.Problem.Reason != tt.want || !reflect.DeepEqual(got, &Copied{Created: names[:1], Failed: "api-key-01", Vault: tt.vault, Rest: names[2:], Problem: got.Problem}) {
			t.Fatalf("%s: got %+v, %+v, %v", name, got, got.Problem, err)
		}
		if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "hunter2") || strings.Contains(string(text), "value 0") {
			t.Errorf("%s: the window gets %s, %v", name, text, err)
		}
		if sent, read := f.changes(), f.values(); len(sent) != tt.sent || len(read) != 2 {
			t.Errorf("%s: sent %q, read %q", name, sent, read)
		}
	}

	// Under another name, it is that name which may be there now, and in the
	// vault that the secret has come from.
	f := signedIn(t)
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut || r.Header.Get("Authorization") == "" {
			return false
		}
		w.WriteHeader(http.StatusGatewayTimeout)
		return true
	}
	got, err := f.CopySecrets(t.Context(), "payments-prod", names[:1], "PAYMENTS-PROD", "api-key-new")
	if err != nil || got.Problem == nil || got.Problem.Reason != azure.Unsure || !reflect.DeepEqual(got, &Copied{Failed: "api-key-new", Vault: "payments-prod", Problem: got.Problem}) {
		t.Errorf("under another name: got %+v, %v", got, err)
	}

	// No further secret is started for somebody who has turned to something
	// else, and that is not the trouble of any vault. The one that was started
	// before is still sent. If the window gives up while Azure is at work, nobody
	// knows what has come of that.
	for name, tt := range map[string]struct {
		leave func(*fixture)
		want  Copied
		says  string
	}{
		"signed out":        {func(f *fixture) { f.SignOut(t.Context()) }, Copied{Created: names[:1], Rest: names[1:]}, errMeanwhile.Error()},
		"in another tenant": {func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, Copied{Created: names[:1], Rest: names[1:]}, errMeanwhile.Error()},
		"given up":          {func(f *fixture) { f.giveUp() }, Copied{Failed: "api-key-00", Vault: "payments-dev", Rest: names[1:]}, "no answer to it could be read"},
	} {
		f := signedIn(t)
		ctx, cancel := context.WithCancel(t.Context())
		f.giveUp = cancel
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut {
				tt.leave(f)
			}
			return false
		}
		got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
		if err != nil || got.Problem == nil || !strings.Contains(got.Problem.Message, tt.says) {
			t.Fatalf("%s: got %+v, %+v, %v", name, got, got.Problem, err)
		}
		if tt.want.Problem = got.Problem; !reflect.DeepEqual(got, &tt.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
		}
		if sent, read := f.changes(), f.values(); len(sent) != 1 || len(read) != 1 {
			t.Errorf("%s: sent %q, read %q", name, sent, read)
		}
	}
}

// People can end a long copy between two secrets. The one that is under way is
// finished and not cut off, and the window hears which ones were not tried.
// Meanwhile it can ask how far the copy has come.
func TestCopyThatTheUserStops(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03"}
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("before: got %+v", got)
	}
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
	got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: names[:2], Rest: names[2:]}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !slices.Equal(during, []Progress{{}, {Done: 0, Of: 4}, {Done: 1, Of: 4}}) {
		t.Errorf("it said %+v", during)
	}
	if read, sent := f.values(), f.changes(); len(read) != 2 || !slices.Equal(sent, []string{"PUT payments-dev /secrets/api-key-00", "PUT payments-dev /secrets/api-key-01"}) {
		t.Errorf("read %q, sent %q", read, sent)
	}
	// Nothing runs any more, so there is nothing to tell: the window would take
	// it for the progress of the next one.
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("after a stop: it says %+v", got)
	}
	// That was about the copy that ran, and not about the next one.
	f.azure.Intercept, f.answer = nil, nil
	if got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", ""); err != nil || !reflect.DeepEqual(got, &Copied{Created: names[2:], Skipped: names[:2]}) {
		t.Errorf("the next one: got %+v, %v", got, err)
	}
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("after the end: it says %+v", got)
	}

	// Whoever stops it before the question is not asked.
	f = signedIn(t)
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/deletedsecrets" {
			f.StopCreating()
		}
		return false
	}
	if got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", ""); got != nil || err != nil || len(f.questions) != 0 || len(f.values()) != 0 {
		t.Errorf("before the question: got %+v, %v, asked %+v, read %q", got, err, f.questions, f.values())
	}

	// One copy at a time: "stop" and "how far" are about the one that runs.
	f = signedIn(t)
	f.answer = func(Question) bool {
		f.answer = nil
		if got, err := f.CopySecrets(ctx, "payments-prod", names[:1], "payments-prod", "another"); got != nil || err == nil || !strings.Contains(err.Error(), "already copying") {
			t.Errorf("a second one: got %+v, %v", got, err)
		}
		return true
	}
	if got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", ""); err != nil || len(got.Created) != 4 || len(f.questions) != 1 || len(f.changes()) != 4 {
		t.Errorf("got %+v, %v, asked %+v, sent %q", got, err, f.questions, f.changes())
	}
	// Nobody is signed in: nothing to stop, and nothing to tell.
	f.SignOut(ctx)
	f.StopCreating()
	if got := f.Creating(); got != (Progress{}) {
		t.Errorf("signed out: got %+v", got)
	}
}

// The window can ask for an end at any time, also in a session in which no
// copy, no import and no change of several secrets has begun yet: the first
// one, or the one after signing in again. There is nothing to end then, and
// what begins afterwards is not ended by it.
func TestAStopBeforeAnythingHasBegun(t *testing.T) {
	for what, again := range map[string]func(*testing.T, *fixture){
		"the first session": func(*testing.T, *fixture) {},
		"after signing in again": func(t *testing.T, f *fixture) {
			if s, err := f.SwitchTenant(t.Context(), string(home)); err != nil || !s.SignedIn {
				t.Fatalf("got %+v, %v", s, err)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			f := signedIn(t)
			again(t, f)
			f.StopCreating()
			f.StopCreating()
			if got := f.Creating(); got != (Progress{}) {
				t.Errorf("got %+v", got)
			}
			got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
			if err != nil || len(got.Created) != 2 || len(got.Rest) != 0 || got.Problem != nil {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

// While a secret is on its way, the session begins no other copy and no other
// import: "stop" and "how far" are about the one that runs. Asking while its
// question is open would not show that, because only one question is open at a
// time anyway.
func TestNoSecondCopyOrImportDuringAWrite(t *testing.T) {
	const already = "already copying, importing or changing"
	// One that is let in gives up at once with this, before it asks the made-up
	// Azure for anything. That one answers a single request at a time, and is
	// busy with the write.
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for name, run := range map[string]func(*fixture) (created []string, err error){
		"an import": func(f *fixture) ([]string, error) {
			got, err := f.ImportSecrets(t.Context(), "payments-prod")
			if err != nil {
				return nil, err
			}
			return got.Created, nil
		},
		"a copy": func(f *fixture) ([]string, error) {
			got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
			if err != nil {
				return nil, err
			}
			return got.Created, nil
		},
	} {
		f := signedIn(t)
		f.opens(t, "name,value\na,hunter2\nb,hunter2\n")
		writes := 0
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut || r.Header.Get("Authorization") == "" {
				return false
			}
			writes++
			if got, err := f.ImportSecrets(ended, "payments-prod"); got != nil || err == nil || !strings.Contains(err.Error(), already) {
				t.Errorf("during %s, an import: got %+v, %v", name, got, err)
			}
			if got, err := f.CopySecrets(ended, "payments-prod", []string{"api-key-05"}, "payments-dev", ""); got != nil || err == nil || !strings.Contains(err.Error(), already) {
				t.Errorf("during %s, a copy: got %+v, %v", name, got, err)
			}
			return false
		}
		if created, err := run(f); err != nil || len(created) != 2 || writes != 2 || len(f.questions) != 1 {
			t.Errorf("%s: created %q, %v with %d writes, asked %+v", name, created, err, writes, f.questions)
		}
	}
}

// A secret can be switched off or deleted while the copy is under way. It stays
// behind as it would have if that had happened before, and the others go.
func TestCopyOfSecretsThatChangeMeanwhile(t *testing.T) {
	f := signedIn(t)
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03"}
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && r.URL.Path == "/secrets/api-key-00" && r.Header.Get("Authorization") != "" {
			ours := f.vaults[0] // the fake is locked while it asks
			ours.Secrets[1].Versions[1].Disabled = true
			ours.Secrets = slices.Delete(ours.Secrets, 2, 3)
		}
		return false
	}
	got, err := f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-00", "api-key-03"}, Left: names[1:2], Missing: names[2:3]}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// The question stays short enough to read, however many secrets there are and
// however long their names. The window lists all of them afterwards.
func TestCopyAsksInFewWords(t *testing.T) {
	f := signedIn(t)
	long := func(kind string, n int) string {
		return fmt.Sprintf("%s-%02d-%s", kind, n, strings.Repeat("x", 127-len(kind)-4))
	}
	var names []string
	f.azure.Change(func() {
		f.vaults[0].Secrets = nil
		for _, kind := range []string{"expired", "there", "kept", "off"} {
			for n := range 40 {
				v := &fakeazure.Version{ID: versionA, Value: "v", Disabled: kind == "off"}
				if kind == "expired" {
					v.Expires = time.Unix(1, 0)
				}
				names = append(names, long(kind, n))
				f.vaults[0].Secrets = append(f.vaults[0].Secrets, &fakeazure.Object{Name: long(kind, n), Versions: []*fakeazure.Version{v}})
				switch kind {
				case "there":
					f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs(long(kind, n)))
				case "kept":
					f.vaults[1].Deleted = append(f.vaults[1].Deleted, &fakeazure.Deleted{Object: theirs(long(kind, n))})
				}
			}
		}
	})
	got, err := f.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
	if err != nil || len(got.Created) != 40 || len(got.Skipped) != 40 || len(got.Deleted) != 40 || len(got.Left) != 40 {
		t.Fatalf("got %+v, %v", got, err)
	}
	q := f.questions[0]
	for _, part := range []string{
		"From payments-prod: " + long("expired", 0) + ", ",
		", " + long("expired", 11) + " and 28 more.\n",
		"\n40 of them have expired, and their copies keep those dates: " + long("expired", 0) + ", " + long("expired", 1) + ", " + long("expired", 2) + " and 37 more.",
		"\nAlready in payments-dev, and left as they are: 40 (" + long("there", 0) + ", " + long("there", 1) + ", " + long("there", 2) + " and 37 more).",
		"\nLeft out, because deleted secrets or certificates of payments-dev have these names: 40 (" + long("kept", 0) + ", ",
		"\nLeft out, because they are disabled or belong to a certificate: 40 (" + long("off", 0) + ", ",
	} {
		if !strings.Contains(q.Text, part) {
			t.Errorf("the question does not say %q", part)
		}
	}
	if q.Title != "Copy 40 secrets to payments-dev?" || len(q.Text) > 3800 {
		t.Errorf("asked %q in %d letters: %s", q.Title, len(q.Text), q.Text)
	}
}

// What the lists call a plain secret can belong to a certificate by the time
// it is read, and hold its private key then. It stays where it is, and the
// others are copied.
func TestCopyOfWhatIsACertificatesMeanwhile(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() { f.vaults[0].Secrets[4].Versions[1].Disabled = true }) // which the list says
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && r.URL.Path == "/secrets/api-key-00" && r.Header.Get("Authorization") != "" {
			for _, s := range f.vaults[0].Secrets { // the fake is locked while it asks
				if s.Name == "api-key-01" {
					s.Versions[len(s.Versions)-1].Managed = true
				}
			}
		}
		return false
	}
	got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01", "api-key-02", "api-key-04"}, "payments-dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-00", "api-key-02"}, Left: []string{"api-key-04", "api-key-01"}}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if value, err := f.Reveal(t.Context(), "payments-dev", "api-key-01", ""); err == nil {
		t.Errorf("the other vault has it: %q", value)
	}

	// Under another name, it is still named as the vault that it is in calls it.
	f = signedIn(t)
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && r.URL.Path == "/secrets/api-key-03/" && r.Header.Get("Authorization") != "" {
			for _, s := range f.vaults[0].Secrets {
				if s.Name == "api-key-03" {
					s.Versions[len(s.Versions)-1].Managed = true
				}
			}
		}
		return false
	}
	got, err = f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-03"}, "payments-dev", "another-name")
	if err != nil || !reflect.DeepEqual(got, &Copied{Left: []string{"api-key-03"}}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if value, err := f.Reveal(t.Context(), "payments-dev", "another-name", ""); err == nil {
		t.Errorf("the other vault has it: %q", value)
	}
}

// Somebody else can create a secret while the copy is under way. Theirs stays.
func TestCopyWhileOthersAreFaster(t *testing.T) {
	f := signedIn(t)
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && r.URL.Path == "/secrets/api-key-00" && r.Header.Get("Authorization") != "" {
			f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs("api-key-01")) // the fake is locked while it asks
		}
		return false
	}
	got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01", "api-key-02"}, "payments-dev", "")
	if err != nil || !reflect.DeepEqual(got, &Copied{Created: []string{"api-key-00", "api-key-02"}, Skipped: []string{"api-key-01"}}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if value, err := f.Reveal(t.Context(), "payments-dev", "api-key-01", ""); err != nil || value != "theirs" {
		t.Errorf("theirs is %q now, %v", value, err)
	}
}
