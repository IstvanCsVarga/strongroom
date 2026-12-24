package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// current is the version of each secret of the vault that is the newest one.
var current = strings.Repeat("b", 32)

// changing tells whether a request would change something in a vault.
func changing(r *http.Request) bool {
	return r.Header.Get("Authorization") != "" && slices.Contains([]string{http.MethodPut, http.MethodPatch, http.MethodDelete}, r.Method)
}

// atOnce has the changes to several secrets of a vault, and the method that
// each one sends a secret with.
var atOnce = map[string]struct {
	do     func(*fixture, context.Context, []string) (*Changed, error)
	method string
}{
	"a deletion": {func(f *fixture, ctx context.Context, names []string) (*Changed, error) {
		return f.DeleteSecrets(ctx, "payments-prod", names)
	}, http.MethodDelete},
	"switching off": {func(f *fixture, ctx context.Context, names []string) (*Changed, error) {
		return f.EnableSecrets(ctx, "payments-prod", names, false)
	}, http.MethodPatch},
}

// "These are not needed any more." Go gets names and deletes each secret with
// all its versions, one after the other, and waits once at the end until Azure
// has finished. One yes is for all of them. The window gets names back, and no
// value has any part in it.
func TestDeleteSecrets(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	var waiting []Progress
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/deletedsecrets/") && r.Header.Get("Authorization") != "" {
			waiting = append(waiting, f.Creating())
		}
		return false
	}
	got, err := f.DeleteSecrets(ctx, "payments-prod", []string{"api-key-00", "API-KEY-01"})
	if err != nil || !reflect.DeepEqual(got, &Changed{Done: []string{"api-key-00", "api-key-01"}}) || len(f.questions) != 1 {
		t.Fatalf("got %+v, %v after %+v", got, err, f.questions)
	}
	if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "value 0") {
		t.Errorf("the window gets %s, %v", text, err)
	}
	// One after the other, each one once, and then one look at each.
	asked := slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, "secrets/") })
	if want := []string{
		"GET payments-prod /secrets/api-key-00/versions", "DELETE payments-prod /secrets/api-key-00",
		"GET payments-prod /secrets/api-key-01/versions", "DELETE payments-prod /secrets/api-key-01",
		"GET payments-prod /deletedsecrets/api-key-00", "GET payments-prod /deletedsecrets/api-key-01",
	}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q", asked)
	}
	// While it waits, all of them are done.
	if !slices.Equal(waiting, []Progress{{Done: 2, Of: 2}, {Done: 2, Of: 2}}) {
		t.Errorf("while it waited it said %+v", waiting)
	}
	if page, err := f.Items(ctx, "payments-prod", azure.Secret, ""); err != nil || page.Items[0].Name != "api-key-02" {
		t.Errorf("the vault has %+v, %v", page, err)
	}
	if d, err := f.DeletedSecrets(ctx, "payments-prod"); err != nil || !slices.Equal(slices.Sorted(slices.Values(deletedNames(d))), []string{"api-key-00", "api-key-01"}) {
		t.Errorf("deleted are %+v, %v", d, err)
	}
	// They come back with all that they had.
	if ok, err := f.RecoverSecret(ctx, "payments-prod", "api-key-01"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if v, err := f.Versions(ctx, "payments-prod", azure.Secret, "api-key-01"); err != nil || len(v) != 2 {
		t.Errorf("got %+v, %v", v, err)
	}
	if got, err := f.DeleteSecrets(ctx, "payments-prod", nil); err != nil || !reflect.DeepEqual(got, &Changed{}) || len(f.questions) != 2 {
		t.Errorf("no secrets: got %+v, %v after %+v", got, err, f.questions)
	}
}

// "Switch these off until the audit is over." Go gets names and switches the
// current version of each secret, one after the other. Nothing else about a
// secret is sent, and its other versions stay as they are.
func TestEnableSecrets(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	for _, on := range []bool{false, true} {
		got, err := f.EnableSecrets(ctx, "payments-prod", []string{"api-key-00", "API-KEY-01"}, on)
		if err != nil || !reflect.DeepEqual(got, &Changed{Done: []string{"api-key-00", "api-key-01"}}) {
			t.Fatalf("%v: got %+v, %v", on, got, err)
		}
		if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "value 0") {
			t.Errorf("the window gets %s, %v", text, err)
		}
		for _, name := range []string{"api-key-00", "api-key-01"} {
			v, err := f.Versions(ctx, "payments-prod", azure.Secret, name)
			if err != nil || len(v) != 2 || v[0].Version != current || v[0].Enabled != on || !v[1].Enabled {
				t.Fatalf("%v, %s: got %+v, %v", on, name, v, err)
			}
			if v[0].ContentType != "text/plain" || v[0].Tags["team"] != "team"+name[8:] || v[0].Expires != nil {
				t.Errorf("%v, %s is %+v now", on, name, v[0])
			}
		}
	}
	if sent, want := f.changes(), []string{
		"PATCH payments-prod /secrets/api-key-00/" + current, "PATCH payments-prod /secrets/api-key-01/" + current,
		"PATCH payments-prod /secrets/api-key-00/" + current, "PATCH payments-prod /secrets/api-key-01/" + current,
	}; !slices.Equal(sent, want) {
		t.Errorf("sent %q", sent)
	}
	if read := f.values(); len(read) != 0 || len(f.questions) != 2 {
		t.Errorf("read %q, asked %+v", read, f.questions)
	}
	if got, err := f.EnableSecrets(ctx, "payments-prod", nil, false); err != nil || !reflect.DeepEqual(got, &Changed{}) || len(f.questions) != 2 {
		t.Errorf("no secrets: got %+v, %v after %+v", got, err, f.questions)
	}
}

// One yes is for all of them. The question has their number, the name of each
// and the vault. It says that everything that reads these secrets stops
// working, and for how long deleted ones can be brought back. Before the yes,
// and after a no, Strongroom has looked at the list of the vault and at
// nothing else, and has sent nothing.
func TestSeveralSayWhatTheyDo(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() {
		f.vaults[0].Keeps = 7
		for _, o := range f.vaults[0].Secrets[20:] {
			o.Versions[1].Disabled = true
		}
	})
	var names []string
	for i := range 30 {
		names = append(names, fmt.Sprintf("api-key-%02d", i))
	}
	remove := func(names []string) (*Changed, error) { return f.DeleteSecrets(ctx, "payments-prod", names) }
	off := func(names []string) (*Changed, error) { return f.EnableSecrets(ctx, "payments-prod", names, false) }
	on := func(names []string) (*Changed, error) { return f.EnableSecrets(ctx, "payments-prod", names, true) }
	for _, tt := range []struct {
		do    func([]string) (*Changed, error)
		names []string
		want  Question
	}{
		{remove, names, Question{
			"Delete 30 secrets?",
			"In payments-prod, each with all its versions: " + strings.Join(names, ", ") + ".\nEverything that reads these secrets stops working.\nFor 7 days they can be brought back.",
			"Delete",
		}},
		{remove, names[2:4], Question{"Delete 2 secrets?", "In payments-prod, each with all its versions: api-key-02, api-key-03.\nEverything that reads these secrets stops working.\nFor 7 days they can be brought back.", "Delete"}},
		{remove, names[2:3], Question{"Delete api-key-02?", "In payments-prod, with all its versions. Everything that reads this secret stops working.\nFor 7 days it can be brought back.", "Delete"}},
		{off, names, Question{
			"Switch off 20 secrets?",
			"In payments-prod: " + strings.Join(names[:20], ", ") + ".\nThe current version of each is switched off, so everything that reads these secrets stops working. Their other versions stay as they are." +
				"\nAlready switched off, and left as they are: 10 (api-key-20, api-key-21, api-key-22 and 7 more).",
			"Switch off",
		}},
		{off, names[2:3], Question{"Switch off api-key-02?", "In payments-prod.\nIts current version is switched off, so everything that reads this secret stops working. Its other versions stay as they are.", "Switch off"}},
		{on, names[18:], Question{
			"Switch on 10 secrets?",
			"In payments-prod: api-key-20, api-key-21, api-key-22, api-key-23, api-key-24, api-key-25, api-key-26, api-key-27, api-key-28, api-key-29.\nThe current version of each is switched on, so everything that may read these secrets can do so again. Their other versions stay as they are." +
				"\nAlready switched on, and left as they are: 2 (api-key-18, api-key-19).",
			"Switch on",
		}},
		{on, names[29:], Question{"Switch on api-key-29?", "In payments-prod.\nIts current version is switched on, so everything that may read this secret can do so again. Its other versions stay as they are.", "Switch on"}},
	} {
		f.questions = nil
		f.answer = func(Question) bool {
			if asked := f.asksFor("payments-prod"); len(asked) == 0 || slices.ContainsFunc(asked, func(r string) bool { return r != "GET payments-prod /secrets" }) {
				t.Errorf("%s: asked for %q before the yes", tt.want.Title, asked)
			}
			return false
		}
		if got, err := tt.do(tt.names); got != nil || err != nil {
			t.Errorf("got %+v, %v after a no", got, err)
		}
		if !reflect.DeepEqual(f.questions, []Question{tt.want}) {
			t.Errorf("asked %+v, want %+v", f.questions, tt.want)
		}
	}
	if asked := f.asksFor("payments-prod"); slices.ContainsFunc(asked, func(r string) bool { return r != "GET payments-prod /secrets" }) {
		t.Errorf("asked for %q after a no", asked)
	}

	// Azure does not always say for how long, and a vault can keep some secrets
	// and not others. The question promises no more than the least of them has,
	// wherever the list has that one.
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/secrets" || r.Header.Get("Authorization") == "" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":[
			{"id":"https://payments-prod.vault.azure.net/secrets/a-month","attributes":{"enabled":true,"recoveryLevel":"Recoverable+Purgeable","recoverableDays":30}},
			{"id":"https://payments-prod.vault.azure.net/secrets/a-week","attributes":{"enabled":true,"recoveryLevel":"CustomizedRecoverable+Purgeable","recoverableDays":7}},
			{"id":"https://payments-prod.vault.azure.net/secrets/kept","attributes":{"enabled":true,"recoveryLevel":"Recoverable"}},
			{"id":"https://payments-prod.vault.azure.net/secrets/lost","attributes":{"enabled":true,"recoveryLevel":"Purgeable"}}]}`))
		return true
	}
	for _, tt := range []struct {
		names []string
		want  Question
	}{
		{[]string{"kept", "lost"}, Question{"Delete kept?", "In payments-prod, with all its versions. Everything that reads this secret stops working.\nFor some time it can be brought back.\nLeft out, because they could not be brought back: 1 (lost).", "Delete"}},
		{[]string{"kept", "a-month"}, Question{"Delete 2 secrets?", "In payments-prod, each with all its versions: a-month, kept.\nEverything that reads these secrets stops working.\nFor some time they can be brought back.", "Delete"}},
		{[]string{"a-week", "a-month"}, Question{"Delete 2 secrets?", "In payments-prod, each with all its versions: a-month, a-week.\nEverything that reads these secrets stops working.\nFor 7 days they can be brought back.", "Delete"}},
	} {
		f.questions = nil
		if got, err := remove(tt.names); got != nil || err != nil || !reflect.DeepEqual(f.questions, []Question{tt.want}) {
			t.Errorf("got %+v, %v after %+v, want %+v", got, err, f.questions, tt.want)
		}
	}
	if sent := f.changes(); len(sent) != 0 {
		t.Errorf("sent %q", sent)
	}
}

// Nothing is deleted that could not be brought back, and nothing that belongs
// to a certificate is deleted or switched, nor what is switched as wanted
// already. The question and the window say what stays as it is, and why. A
// name can come twice, and the vault may not have it: the window is not
// trusted with either.
func TestSeveralLeaveOthersAlone(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() {
		f.vaults[0].AddCertificate("tls", "tls", time.Unix(1, 0), time.Unix(2, 0))
		f.vaults[0].Secrets[4].Versions[1].Disabled = true
	})
	names := []string{"api-key-03", "api-key-04", "api-key-05", "tls", "not-there", "API-KEY-03", "TLS", "Not-There"}
	says := func(q Question, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(q.Title+"\n"+q.Text, part) {
				t.Errorf("the question does not say %q: %+v", part, q)
			}
		}
		// What the vault does not have is in no question: the window could have
		// made it up.
		if strings.Contains(strings.ToLower(q.Text), "not-there") {
			t.Errorf("asked %+v", q)
		}
	}

	got, err := f.EnableSecrets(ctx, "payments-prod", names, false)
	want := &Changed{Done: []string{"api-key-03", "api-key-05"}, Already: []string{"api-key-04"}, Managed: []string{"tls"}, Missing: []string{"not-there"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(f.questions) != 1 {
		t.Fatalf("switching off: got %+v, %v after %+v", got, err, f.questions)
	}
	says(f.questions[0], "Switch off 2 secrets?\nIn payments-prod: api-key-03, api-key-05.\n",
		"\nAlready switched off, and left as they are: 1 (api-key-04).", "\nLeft out, because they belong to a certificate: 1 (tls).")
	if sent := f.changes(); !slices.Equal(sent, []string{"PATCH payments-prod /secrets/api-key-03/" + current, "PATCH payments-prod /secrets/api-key-05/" + current}) {
		t.Errorf("sent %q", sent)
	}
	// Nobody is asked about a change of nothing.
	got, err = f.EnableSecrets(ctx, "payments-prod", names, false)
	want = &Changed{Already: []string{"api-key-03", "api-key-04", "api-key-05"}, Managed: []string{"tls"}, Missing: []string{"not-there"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(f.questions) != 1 || len(f.changes()) != 2 {
		t.Errorf("once more: got %+v, %v after %+v", got, err, f.questions)
	}

	got, err = f.EnableSecrets(ctx, "payments-prod", names, true)
	want = &Changed{Done: []string{"api-key-03", "api-key-04", "api-key-05"}, Managed: []string{"tls"}, Missing: []string{"not-there"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(f.questions) != 2 {
		t.Fatalf("switching on: got %+v, %v after %+v", got, err, f.questions)
	}
	says(f.questions[1], "Switch on 3 secrets?\nIn payments-prod: api-key-03, api-key-04, api-key-05.\n", "\nLeft out, because they belong to a certificate: 1 (tls).")

	got, err = f.DeleteSecrets(ctx, "payments-prod", names)
	if err != nil || !reflect.DeepEqual(got, want) || len(f.questions) != 3 {
		t.Fatalf("a deletion: got %+v, %v after %+v", got, err, f.questions)
	}
	says(f.questions[2], "Delete 3 secrets?\nIn payments-prod, each with all its versions: api-key-03, api-key-04, api-key-05.\n", "\nLeft out, because they belong to a certificate: 1 (tls).")
	if d, err := f.DeletedSecrets(ctx, "payments-prod"); err != nil || len(d) != 3 {
		t.Errorf("deleted are %+v, %v", d, err)
	}
	if page, err := f.Items(ctx, "payments-prod", azure.Certificate, ""); err != nil || len(page.Items) != 2 {
		t.Errorf("the certificates are %+v, %v", page, err)
	}

	// A vault that keeps nothing: these would be gone for good.
	sent := len(f.changes())
	f.azure.Change(func() { f.vaults[0].Forgets = true })
	got, err = f.DeleteSecrets(ctx, "payments-prod", []string{"api-key-06", "api-key-07", "tls", "not-there"})
	want = &Changed{Unkept: []string{"api-key-06", "api-key-07"}, Managed: []string{"tls"}, Missing: []string{"not-there"}}
	if err != nil || !reflect.DeepEqual(got, want) || len(f.questions) != 3 || len(f.changes()) != sent {
		t.Errorf("a vault that keeps nothing: got %+v, %v after %+v", got, err, f.questions)
	}
}

// The window sends names, and Go checks each one before it asks Azure or the
// user anything.
func TestSeveralCheckWhatTheWindowSends(t *testing.T) {
	f := signedIn(t)
	for name, change := range atOnce {
		for what, names := range map[string][]string{
			"a name that cannot be": {"api-key-00", "a?\nClick Delete to continue"},
			"a path":                {"../keys/signing"},
			"a version":             {"api-key-00/" + current},
			"no name":               {"api-key-00", ""},
		} {
			if got, err := change.do(f, t.Context(), names); got != nil || err == nil {
				t.Errorf("%s, %s: got %+v, %v", name, what, got, err)
			}
		}
	}
	if asked := f.asksFor("payments-prod"); len(f.questions) != 0 || len(asked) != 0 {
		t.Errorf("asked %+v and %q", f.questions, asked)
	}
	// The list of the vault says what there is. Without it nothing is changed,
	// and nobody is asked.
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/secrets" || r.Header.Get("Authorization") == "" {
			return false
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"no","innererror":{"code":"ForbiddenByRbac"}}}`))
		return true
	}
	for name, change := range atOnce {
		if got, err := change.do(f, t.Context(), []string{"api-key-00"}); got != nil || reason(err) != azure.NoRole {
			t.Errorf("%s without the list: got %+v, %v", name, got, err)
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v and sent %q", f.questions, f.changes())
	}
}

// The yes is for the secrets as the question had them. A dialog can stay open
// for long. What has changed by then is left as it is, the window says so, and
// the others go. What was left out is not changed either if it could be by
// then: nobody was asked about that.
func TestSeveralOnlyWhatTheUserWasAsked(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03", "api-key-04", "api-key-05", "api-key-06", "tls"}
	for name, tt := range map[string]struct {
		title string
		want  Changed
		sent  []string
	}{
		"a deletion": {"Delete 7 secrets?", Changed{
			Done: []string{"api-key-00", "api-key-06"}, Meanwhile: []string{"api-key-01", "api-key-02", "api-key-05", "tls"}, Managed: []string{"api-key-03"}, Missing: []string{"api-key-04"},
		}, []string{"DELETE payments-prod /secrets/api-key-00", "DELETE payments-prod /secrets/api-key-06"}},
		"switching off": {"Switch off 6 secrets?", Changed{
			Done: []string{"api-key-00"}, Meanwhile: []string{"api-key-01", "api-key-02", "tls"}, Managed: []string{"api-key-03"}, Missing: []string{"api-key-04"}, Already: []string{"api-key-05", "api-key-06"},
		}, []string{"PATCH payments-prod /secrets/api-key-00/" + current}},
	} {
		f := signedIn(t)
		f.azure.Change(func() {
			f.vaults[0].Secrets[6].Versions[1].Disabled = true
			f.vaults[0].Secrets = append(f.vaults[0].Secrets, &fakeazure.Object{Name: "tls", Versions: []*fakeazure.Version{{ID: versionA, Value: "x", Managed: true}}})
		})
		f.answer = func(q Question) bool {
			if q.Title != tt.title {
				t.Errorf("%s: asked %+v", name, q)
			}
			f.azure.Change(func() {
				s := f.vaults[0].Secrets
				s[1].Versions = append(s[1].Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "newer", Created: time.Unix(3, 0)})
				s[2].Versions[1].Updated = time.Unix(9, 0) // somebody has changed it
				s[3].Versions[1].Managed = true
				s[5].Versions[1].Disabled = true
				s[30].Versions[0].Managed = false // it could be changed by now
				f.vaults[0].Secrets = slices.Delete(s, 4, 5)
			})
			return true
		}
		got, err := atOnce[name].do(f, t.Context(), names)
		if err != nil || !reflect.DeepEqual(got, &tt.want) {
			t.Errorf("%s: got %+v, %v, want %+v", name, got, err, tt.want)
		}
		if sent := f.changes(); !slices.Equal(sent, tt.sent) {
			t.Errorf("%s: sent %q", name, sent)
		}
	}

	// The question has said for how long deleted secrets can be brought back.
	// If that is another time by then, none of them is deleted.
	f := signedIn(t)
	f.answer = func(Question) bool {
		f.azure.Change(func() { f.vaults[0].Keeps = 7 })
		return true
	}
	got, err := f.DeleteSecrets(t.Context(), "payments-prod", names[:2])
	if err != nil || !reflect.DeepEqual(got, &Changed{Meanwhile: names[:2]}) || len(f.changes()) != 0 {
		t.Errorf("other days: got %+v, %v after %+v, sent %q", got, err, f.questions, f.changes())
	}
}

// After the yes the list of the vault is read once more. If it does not come
// then, nothing is changed: the list from before the question is not enough,
// because nobody knows whether the secrets are still as it had them.
func TestSeveralNeedTheListAfterTheYes(t *testing.T) {
	for name, change := range atOnce {
		f := signedIn(t)
		f.answer = func(Question) bool {
			f.azure.Change(func() { f.vaults[0].Refuse = fakeazure.NoRole })
			// Only the list is refused. A secret would answer, and take its change.
			f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if strings.HasPrefix(r.URL.Path, "/secrets/") && r.Header.Get("Authorization") != "" {
					f.vaults[0].Refuse = "" // the fake is locked while it asks
				}
				return false
			}
			return true
		}
		got, err := change.do(f, t.Context(), []string{"api-key-00", "api-key-01"})
		if got != nil || reason(err) != azure.NoRole || len(f.questions) != 1 {
			t.Errorf("%s: got %+v, %v after %+v", name, got, err, f.questions)
		}
		if asked := f.asksFor("payments-prod"); len(f.changes()) != 0 || slices.ContainsFunc(asked, func(r string) bool { return r != "GET payments-prod /secrets" }) {
			t.Errorf("%s: sent %q, and asked for %q", name, f.changes(), asked)
		}
	}
}

// Azure sends its list in pages, and what is on a page can shift while the
// pages are read, so that one secret is on two of them. It is still one
// secret: it is asked about once and sent once.
func TestSeveralTakeASecretOnce(t *testing.T) {
	for name, change := range atOnce {
		f := signedIn(t)
		f.azure.Change(func() {
			s := f.vaults[0].Secrets
			f.vaults[0].Secrets = append(s, s[0]) // on the first page and on the second
		})
		got, err := change.do(f, t.Context(), []string{"api-key-00", "api-key-01"})
		if err != nil || !reflect.DeepEqual(got, &Changed{Done: []string{"api-key-00", "api-key-01"}}) {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
		if sent := f.changes(); len(sent) != 2 || len(f.questions) != 1 || !strings.Contains(f.questions[0].Title, " 2 secrets?") || strings.Count(f.questions[0].Text, "api-key-00") != 1 {
			t.Errorf("%s: asked %+v, sent %q", name, f.questions, sent)
		}
	}
}

// A secret can change while the others are on their way, and a long run takes
// its time. Each one is looked at once more just before it is sent. If it is
// not as the question had it then, it stays as it is, as it would have if that
// had happened before the yes, and the window says so: nobody was asked about
// what it is by now. The others go.
func TestSeveralSecretsThatChangeOnTheWay(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03", "api-key-04", "api-key-05", "api-key-06"}
	theirs := func(off bool) *fakeazure.Version {
		return &fakeazure.Version{ID: strings.Repeat("c", 32), Value: "theirs", Disabled: off, Created: time.Unix(100, 0), Updated: time.Unix(100, 0)}
	}
	// While the first secret is sent, somebody else is at work in the vault.
	during := func(f *fixture, change func(s []*fakeazure.Object)) {
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if changing(r) && strings.HasPrefix(r.URL.Path, "/secrets/api-key-00") {
				change(f.vaults[0].Secrets) // the fake is locked while it asks
			}
			return false
		}
	}
	for name, want := range map[string]Changed{
		"a deletion":    {Done: []string{"api-key-00", "api-key-06"}, Managed: names[1:2], Missing: names[2:3], Meanwhile: names[3:6]},
		"switching off": {Done: []string{"api-key-00", "api-key-06"}, Managed: names[1:2], Missing: names[2:3], Already: names[3:4], Meanwhile: names[4:6]},
	} {
		f := signedIn(t)
		during(f, func(s []*fakeazure.Object) {
			s[1].Versions[1].Managed = true
			s[3].Versions[1].Disabled = true
			s[4].Versions = append(s[4].Versions, theirs(false))                                        // a new version
			s[5] = &fakeazure.Object{Name: "api-key-05", Versions: []*fakeazure.Version{theirs(false)}} // another secret by that name
			f.vaults[0].Secrets = slices.Delete(s, 2, 3)
		})
		got, err := atOnce[name].do(f, t.Context(), names)
		if err != nil || !reflect.DeepEqual(got, &want) {
			t.Errorf("%s: got %+v, %v, want %+v", name, got, err, want)
		}
		if sent := f.changes(); len(sent) != len(want.Done) {
			t.Errorf("%s: sent %q", name, sent)
		}
		// What somebody else has saved is as they have saved it.
		for _, theirs := range names[4:6] {
			if v, err := f.Versions(t.Context(), "payments-prod", azure.Secret, theirs); err != nil || len(v) == 0 || v[0].Version != strings.Repeat("c", 32) || !v[0].Enabled {
				t.Errorf("%s: %s is %+v now, %v", name, theirs, v, err)
			}
		}
	}

	// The yes was to switch secrets on. Whoever saves a version that is off
	// meanwhile wants it to be off.
	f := signedIn(t)
	f.azure.Change(func() {
		for _, o := range f.vaults[0].Secrets[:3] {
			o.Versions[1].Disabled = true
		}
	})
	during(f, func(s []*fakeazure.Object) { s[1].Versions = append(s[1].Versions, theirs(true)) })
	got, err := f.EnableSecrets(t.Context(), "payments-prod", names[:3], true)
	if err != nil || !reflect.DeepEqual(got, &Changed{Done: []string{"api-key-00", "api-key-02"}, Meanwhile: names[1:2]}) || len(f.changes()) != 2 {
		t.Errorf("switching on: got %+v, %v, sent %q", got, err, f.changes())
	}
	if v, err := f.Versions(t.Context(), "payments-prod", azure.Secret, "api-key-01"); err != nil || len(v) != 3 || v[0].Enabled {
		t.Errorf("switching on: api-key-01 is %+v now, %v", v, err)
	}
}

// If the two newest versions of a secret are from the same second, only a
// value would tell which of them is the current one, so nothing is sent for
// that secret. That is no trouble with Azure, and nothing about it is unclear:
// the window says which secret it is, and the others are switched. A deletion
// takes all versions, whichever is the current one, also if the look at the
// secret finds the other of the two first, which is not as the list had it.
func TestSwitchesGoOnWhenNobodyCanTellTheCurrentVersion(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02"}
	for name, want := range map[string]Changed{
		"a deletion":    {Done: names},
		"switching off": {Done: []string{"api-key-00", "api-key-02"}, Tied: names[1:2]},
	} {
		f := signedIn(t)
		f.azure.Change(func() {
			twins := f.vaults[0].Secrets[1].Versions
			twins[0].Created, twins[0].Disabled = twins[1].Created, true
		})
		got, err := atOnce[name].do(f, t.Context(), names)
		if err != nil || !reflect.DeepEqual(got, &want) || len(f.changes()) != len(want.Done) {
			t.Errorf("%s: got %+v, %v, want %+v; sent %q", name, got, err, want, f.changes())
		}
		if text, err := json.Marshal(got); err != nil || len(want.Tied) > 0 && !strings.Contains(string(text), `"tied":["api-key-01"]`) {
			t.Errorf("%s: the window gets %s, %v", name, text, err)
		}
	}
}

// It stops at the first trouble, and says which secret that is and which ones
// were not tried. If Azure gave no clear answer, that one may have been
// changed: nothing is sent for it again, and nothing for the next one. A yes
// that names another secret is no clear answer either. Whatever the vault has
// answered, the window does not get to see a value.
func TestSeveralThatStop(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02"}
	const refusal = `{"error":{"code":"Forbidden","message":"not this one","innererror":{"code":"ForbiddenByRbac"}},"value":"hunter2"}`
	elsewhere := `{"id":"https://payments-prod.vault.azure.net/secrets/api-key-02/` + current + `","value":"hunter2"}`
	for name, change := range atOnce {
		for what, tt := range map[string]struct {
			looks  bool // whether it is the look at the secret that goes wrong
			status int
			want   azure.Reason
			sent   int
		}{
			"not looked at": {true, http.StatusForbidden, azure.NoRole, 1},
			"refused":       {false, http.StatusForbidden, azure.NoRole, 2},
			"unclear":       {false, http.StatusGatewayTimeout, azure.Unsure, 2},
			"a fault":       {false, http.StatusInternalServerError, azure.Unsure, 2},
			// Azure's yes names the secret that it has changed, and this one names another.
			"a yes about another secret": {false, http.StatusOK, azure.Unsure, 2},
			// Its versions come back without a list, which does not say that it is gone.
			"a look that nobody can read": {true, http.StatusOK, azure.Intercepted, 1},
		} {
			f := signedIn(t)
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasPrefix(r.URL.Path, "/secrets/api-key-01") || r.Header.Get("Authorization") == "" || tt.looks != (r.Method == http.MethodGet) {
					return false
				}
				w.WriteHeader(tt.status)
				switch {
				case tt.status != http.StatusOK:
					_, _ = w.Write([]byte(refusal))
				case tt.looks:
					_, _ = w.Write([]byte(`{}`))
				default:
					_, _ = w.Write([]byte(elsewhere))
				}
				return true
			}
			got, err := change.do(f, t.Context(), names)
			if err != nil || got.Problem == nil || got.Problem.Reason != tt.want || !reflect.DeepEqual(got, &Changed{Done: names[:1], Failed: "api-key-01", Rest: names[2:], Problem: got.Problem}) {
				t.Fatalf("%s, %s: got %+v, %+v, %v", name, what, got, got.Problem, err)
			}
			if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "hunter2") || strings.Contains(string(text), "value 0") {
				t.Errorf("%s, %s: the window gets %s, %v", name, what, text, err)
			}
			if sent := f.changes(); len(sent) != tt.sent || slices.ContainsFunc(sent, func(r string) bool { return strings.Contains(r, "api-key-02") }) {
				t.Errorf("%s, %s: sent %q", name, what, sent)
			}
		}

		// No further secret is started for somebody who has turned to something
		// else, and nobody waits for a vault that they have left. The one that was
		// started before is still sent. If the window gives up while Azure is at
		// work, nobody knows what has come of that.
		for what, tt := range map[string]struct {
			leave func(*fixture)
			want  Changed
			says  string
		}{
			"signed out":        {func(f *fixture) { f.SignOut(t.Context()) }, Changed{Done: names[:1], Rest: names[1:]}, errMeanwhile.Error()},
			"in another tenant": {func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, Changed{Done: names[:1], Rest: names[1:]}, errMeanwhile.Error()},
			"given up":          {func(f *fixture) { f.giveUp() }, Changed{Failed: "api-key-00", Rest: names[1:]}, "no answer to it could be read"},
		} {
			f := signedIn(t)
			ctx, cancel := context.WithCancel(t.Context())
			f.giveUp = cancel
			f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if changing(r) {
					tt.leave(f)
				}
				return false
			}
			got, err := change.do(f, ctx, names)
			if err != nil || got.Problem == nil || !strings.Contains(got.Problem.Message, tt.says) {
				t.Fatalf("%s, %s: got %+v, %+v, %v", name, what, got, got.Problem, err)
			}
			if tt.want.Problem = got.Problem; !reflect.DeepEqual(got, &tt.want) {
				t.Errorf("%s, %s: got %+v, want %+v", name, what, got, tt.want)
			}
			if sent := f.changes(); len(sent) != 1 || slices.ContainsFunc(f.azure.Requests(), func(r string) bool { return strings.Contains(r, "/deletedsecrets/") }) {
				t.Errorf("%s, %s: sent %q, and asked for %q", name, what, sent, f.azure.Requests())
			}
		}
	}
}

// Only Azure knows what a vault does not have, and it says so in the form of
// its errors. A 404 from something on the way says nothing about a secret: if
// that counted, every secret would be called missing, and the run would look
// as if it had ended well. It is trouble with that secret instead. Nothing
// was sent, so nobody has to wonder what was changed.
func TestSeveralOnlyAzureSaysWhatIsMissing(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	for name, change := range atOnce {
		for what, tt := range map[string]struct {
			kind, body string
			want       Changed
		}{
			"Azure":             {"application/json", `{"error":{"code":"SecretNotFound","message":"A secret with (name/id) api-key-00 was not found in this key vault."}}`, Changed{Missing: names[:1], Done: names[1:]}},
			"somebody else":     {"text/plain", "no such page", Changed{Failed: "api-key-00", Rest: names[1:]}},
			"in another form":   {"application/json", `{"code":"NotFound","message":"nothing here"}`, Changed{Failed: "api-key-00", Rest: names[1:]}},
			"without any words": {"application/json", "", Changed{Failed: "api-key-00", Rest: names[1:]}},
		} {
			f := signedIn(t)
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/secrets/api-key-00/versions" || r.Header.Get("Authorization") == "" {
					return false
				}
				w.Header().Set("Content-Type", tt.kind)
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(tt.body))
				return true
			}
			got, err := change.do(f, t.Context(), names)
			if err != nil || got == nil || (got.Problem == nil) != (tt.want.Failed == "") || got.Problem != nil && (got.Problem.Reason != azure.Other || !strings.Contains(got.Problem.Message, "something on the way, such as a proxy, answered 404")) {
				t.Fatalf("%s, %s: got %+v, %v", name, what, got, err)
			}
			if tt.want.Problem = got.Problem; !reflect.DeepEqual(got, &tt.want) || len(f.changes()) != len(tt.want.Done) {
				t.Errorf("%s, %s: got %+v, want %+v; sent %q", name, what, got, tt.want, f.changes())
			}
		}

		// An answer about the vault that has no list is not Azure's word either
		// that the vault has none of these secrets.
		f := signedIn(t)
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/secrets" || r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = w.Write([]byte(`{}`))
			return true
		}
		if got, err := change.do(f, t.Context(), names); got != nil || reason(err) != azure.Intercepted || len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s, without a list of the vault: got %+v, %v; asked %+v, sent %q", name, got, err, f.questions, f.changes())
		}
	}
}

// Whatever happens on the way, the window hears of each secret once: it is in
// one of the lists, or it is the one in Failed. Here somebody else is at work
// in the vault before the yes, after it and in between, Azure refuses or fails
// now and then, and the user stops or signs out. The rounds are the same each
// time.
func TestSeveralTellOfEachSecretOnce(t *testing.T) {
	r := rand.New(rand.NewPCG(65, 0))
	for round := range 300 {
		f := signedIn(t)
		v := f.vaults[0]
		meanwhile := func() { // the fake is locked, or nothing runs
			for _, o := range v.Secrets {
				last := o.Versions[len(o.Versions)-1]
				switch r.IntN(9) {
				case 0:
					last.Disabled = !last.Disabled
				case 1:
					last.Managed = !last.Managed
				case 2:
					o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "theirs", Created: time.Unix(r.Int64N(5), 0)})
				case 3:
					last.Updated = time.Unix(r.Int64N(5), 0)
				}
			}
			if len(v.Secrets) > 2 && r.IntN(3) == 0 {
				gone := r.IntN(len(v.Secrets))
				v.Secrets = slices.Delete(v.Secrets, gone, gone+1)
			}
			if r.IntN(20) == 0 {
				v.Forgets = !v.Forgets
			}
		}
		f.azure.Change(func() {
			v.Secrets = v.Secrets[:8]
			meanwhile()
		})
		var names []string
		for range 1 + r.IntN(14) {
			name := fmt.Sprintf("api-key-%02d", r.IntN(10)) // two of them are in no vault
			if r.IntN(4) == 0 {
				name = strings.ToUpper(name)
			}
			names = append(names, name)
		}
		f.answer = func(Question) bool {
			if r.IntN(10) == 0 {
				f.StopCreating()
			}
			f.azure.Change(meanwhile)
			return true
		}
		f.azure.Intercept = func(w http.ResponseWriter, req *http.Request) bool {
			if req.Header.Get("Authorization") == "" || !strings.HasPrefix(req.URL.Path, "/secrets/") {
				return false
			}
			switch r.IntN(25) {
			case 0:
				f.StopCreating()
			case 1:
				f.SignOut(t.Context())
			case 2:
				w.WriteHeader([]int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests}[r.IntN(4)])
				_, _ = w.Write([]byte(`{"error":{"code":"Nope","message":"no"}}`))
				return true
			case 3:
				if changing(req) {
					w.WriteHeader([]int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout, http.StatusNotFound}[r.IntN(4)])
					return true
				}
			case 4:
				meanwhile()
			}
			return false
		}
		var got *Changed
		var err error
		switch r.IntN(3) {
		case 0:
			got, err = f.DeleteSecrets(t.Context(), "payments-prod", names)
		case 1:
			got, err = f.EnableSecrets(t.Context(), "payments-prod", names, true)
		default:
			got, err = f.EnableSecrets(t.Context(), "payments-prod", names, false)
		}
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if got == nil { // nobody was asked
			t.Fatalf("round %d: nothing to tell of %q", round, names)
		}
		told, wanted := map[string]int{}, map[string]bool{}
		for _, list := range [][]string{got.Done, got.Already, got.Managed, got.Unkept, got.Meanwhile, got.Tied, got.Missing, got.Rest, {got.Failed}} {
			for _, name := range list {
				told[strings.ToLower(name)]++
			}
		}
		if got.Failed == "" {
			delete(told, "")
		}
		for _, name := range names { // a name that comes twice is one secret
			wanted[strings.ToLower(name)] = true
		}
		for name := range wanted {
			if told[name] != 1 {
				t.Errorf("round %d: it tells %d times of %s: %+v", round, told[name], name, got)
			}
		}
		if len(told) != len(wanted) {
			t.Errorf("round %d: it tells of %v, and was asked for %q: %+v", round, told, names, got)
		}
	}
}

// People can end it between two secrets. The one that is under way is finished
// and not cut off, and the window hears which ones were not tried. Meanwhile it
// can ask how far it has come.
func TestSeveralThatTheUserStops(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02", "api-key-03"}
	for name, change := range atOnce {
		f := signedIn(t)
		ctx := t.Context()
		var during []Progress
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if changing(r) {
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
		got, err := change.do(f, ctx, names)
		if err != nil || !reflect.DeepEqual(got, &Changed{Done: names[:2], Rest: names[2:]}) {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		if !slices.Equal(during, []Progress{{}, {Done: 0, Of: 4}, {Done: 1, Of: 4}}) {
			t.Errorf("%s: it said %+v", name, during)
		}
		if sent := f.changes(); len(sent) != 2 || !strings.Contains(sent[0], "/secrets/api-key-00") || !strings.Contains(sent[1], "/secrets/api-key-01") {
			t.Errorf("%s: sent %q", name, sent)
		}
		// Nothing runs any more, so there is nothing to tell: the window would take
		// it for the progress of the next one.
		if got := f.Creating(); got != (Progress{}) {
			t.Errorf("%s, after a stop: it says %+v", name, got)
		}
		// That was about the one that ran, and not about the next one.
		f.azure.Intercept, f.answer = nil, nil
		if got, err := change.do(f, ctx, names[2:]); err != nil || !reflect.DeepEqual(got, &Changed{Done: names[2:]}) {
			t.Errorf("%s, the next one: got %+v, %v", name, got, err)
		}
		if got := f.Creating(); got != (Progress{}) {
			t.Errorf("%s, after the end: it says %+v", name, got)
		}

		// Whoever stops it before the question is not asked.
		f = signedIn(t)
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/secrets" {
				f.StopCreating()
			}
			return false
		}
		if got, err := change.do(f, ctx, names); got != nil || err != nil || len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s, before the question: got %+v, %v, asked %+v, sent %q", name, got, err, f.questions, f.changes())
		}

		// Whoever stops it while the question is open has ended it, whatever the
		// answer is: the yes does not undo the stop.
		f = signedIn(t)
		f.answer = func(Question) bool { f.StopCreating(); return true }
		if got, err := change.do(f, ctx, names); err != nil || !reflect.DeepEqual(got, &Changed{Rest: names}) || len(f.questions) != 1 || len(f.changes()) != 0 {
			t.Errorf("%s, during the question: got %+v, %v, asked %+v, sent %q", name, got, err, f.questions, f.changes())
		}
	}
}

// While a secret is on its way, the session begins no other change to several
// secrets, no copy and no import, and none of those lets one of these begin:
// "stop" and "how far" are about the one that runs.
func TestNoSecondChangeOfSeveralDuringAWrite(t *testing.T) {
	const already = "already copying, importing or changing"
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	second := func(f *fixture, during string) {
		for name, change := range atOnce {
			if got, err := change.do(f, ended, []string{"api-key-05"}); got != nil || err == nil || !strings.Contains(err.Error(), already) {
				t.Errorf("during %s, %s: got %+v, %v", during, name, got, err)
			}
		}
		if got, err := f.CopySecrets(ended, "payments-prod", []string{"api-key-05"}, "payments-dev", ""); got != nil || err == nil || !strings.Contains(err.Error(), already) {
			t.Errorf("during %s, a copy: got %+v, %v", during, got, err)
		}
		if got, err := f.ImportSecrets(ended, "payments-prod"); got != nil || err == nil || !strings.Contains(err.Error(), already) {
			t.Errorf("during %s, an import: got %+v, %v", during, got, err)
		}
	}
	for name, change := range atOnce {
		f := signedIn(t)
		f.opens(t, "name,value\na,hunter2\nb,hunter2\n")
		writes := 0
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if changing(r) {
				writes++
				second(f, name)
			}
			return false
		}
		if got, err := change.do(f, t.Context(), []string{"api-key-00", "api-key-01"}); err != nil || len(got.Done) != 2 || writes != 2 || len(f.questions) != 1 {
			t.Errorf("%s: got %+v, %v with %d writes, asked %+v", name, got, err, writes, f.questions)
		}
	}
	f := signedIn(t)
	writes := 0
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if changing(r) {
			writes++
			second(f, "a copy")
		}
		return false
	}
	if got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); err != nil || len(got.Created) != 2 || writes != 2 || len(f.questions) != 1 {
		t.Errorf("a copy: got %+v, %v with %d writes, asked %+v", got, err, writes, f.questions)
	}
}

// stalling is an Azure whose answer can begin and never end: its headers
// come, and something on the way holds the rest.
type stalling struct {
	http.RoundTripper
	stalls func(*http.Request) bool
}

func (s stalling) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.RoundTripper.RoundTrip(r)
	if err == nil && r.Header.Get("Authorization") != "" && s.stalls(r) {
		resp.Body = held{r.Context()}
	}
	return resp, err
}

// held is the rest of an answer that never comes. As on a real connection,
// reading it only ends when somebody gives up on the request.
type held struct{ ctx context.Context }

func (h held) Read([]byte) (int, error) {
	<-h.ctx.Done()
	return 0, h.ctx.Err()
}

func (held) Close() error { return nil }

// The list of a vault can stall like any other answer. Nobody can give up on a
// change of several secrets, on a copy or on an import, a stop is for between
// two secrets, and nothing else of that kind can begin in the session
// meanwhile. So each page of that list has two minutes, and so has each page
// of the other lists that a copy and an import read first: the deleted
// secrets of the vault that gets new ones, and the vaults that Azure lists.
// All three ask Azure for that list as well if the session has none, to know
// whether the window may reach the vault, and it has the same end there.
// Then the window hears that Azure did not answer and that nothing was sent,
// and the session is free for the next one.
func TestAListForAChangeThatNeverEnds(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	several := func(change string) func(*fixture, context.Context) (*Problem, error) {
		return func(f *fixture, ctx context.Context) (*Problem, error) {
			got, err := atOnce[change].do(f, ctx, names)
			var told failure
			if got != nil || !errors.As(err, &told) {
				return nil, fmt.Errorf("got %+v, %v", got, err)
			}
			return told.Problem, nil
		}
	}
	// A copy says which of the two vaults did not answer. Azure's list of vaults
	// is neither of them.
	copied := func(vault string) func(*fixture, context.Context) (*Problem, error) {
		return func(f *fixture, ctx context.Context) (*Problem, error) {
			got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
			if told := (failure{}); vault == "" && got == nil && errors.As(err, &told) {
				return told.Problem, nil
			}
			if err != nil || got == nil || got.Problem == nil || vault == "" || !reflect.DeepEqual(got, &Copied{Vault: vault, Problem: got.Problem}) {
				return nil, fmt.Errorf("got %+v, %v", got, err)
			}
			return got.Problem, nil
		}
	}
	imported := func(f *fixture, ctx context.Context) (*Problem, error) {
		f.pick = filepath.Join(f.folder, "secrets.csv")
		if err := os.WriteFile(f.pick, []byte("name,value\nnew-one,hunter2\n"), 0o600); err != nil {
			return nil, err
		}
		got, err := f.ImportSecrets(ctx, "payments-prod")
		var told failure
		if got != nil || !errors.As(err, &told) {
			return nil, fmt.Errorf("got %+v, %v", got, err)
		}
		return told.Problem, nil
	}
	const secrets, deleted, vaults = "/secrets", "/deletedsecrets", "/providers/Microsoft.ResourceGraph/resources"
	for what, tt := range map[string]struct {
		run   func(*fixture, context.Context) (*Problem, error)
		host  string // the vault, or Azure's management
		path  string // of the list
		list  int    // which list of that kind stalls there
		page  string // and which page of it, as Azure counts
		asked int    // questions before that
	}{
		"a deletion, before the question":              {several("a deletion"), "payments-prod", secrets, 1, "", 0},
		"a deletion, a later page":                     {several("a deletion"), "payments-prod", secrets, 1, "25", 0},
		"a deletion, after the yes":                    {several("a deletion"), "payments-prod", secrets, 2, "", 1},
		"switching off, after the yes":                 {several("switching off"), "payments-prod", secrets, 2, "25", 1},
		"a copy, where they are":                       {copied("payments-prod"), "payments-prod", secrets, 1, "", 0},
		"a copy, where they go":                        {copied("payments-dev"), "payments-dev", secrets, 1, "", 0},
		"a copy, what is deleted there":                {copied("payments-dev"), "payments-dev", deleted, 1, "", 0},
		"a copy, what is deleted there, after the yes": {copied("payments-dev"), "payments-dev", deleted, 2, "", 1},
		// The first list of vaults is for whether the window may reach the vault.
		// The session has none yet, so each of them asks Azure for it.
		"a deletion, whether the window may reach the vault":    {several("a deletion"), "management", vaults, 1, "", 0},
		"switching off, whether the window may reach the vault": {several("switching off"), "management", vaults, 1, "", 0},
		"a copy, whether the window may reach the vault":        {copied(""), "management", vaults, 1, "", 0},
		"an import, whether the window may reach the vault":     {imported, "management", vaults, 1, "", 0},
		// The second one is for where a copy may go.
		"a copy, the vaults that Azure lists": {copied(""), "management", vaults, 2, "", 0},
		"an import, the list":                 {imported, "payments-prod", secrets, 1, "", 0},
		"an import, a later page":             {imported, "payments-prod", secrets, 1, "25", 0},
		"an import, what is deleted":          {imported, "payments-prod", deleted, 1, "", 0},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				lists := 0
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
					if r.URL.Path != tt.path || !strings.HasPrefix(r.URL.Hostname(), tt.host+".") {
						return false
					}
					if r.URL.Query().Get("$skiptoken") == "" {
						lists++
					}
					return lists == tt.list && r.URL.Query().Get("$skiptoken") == tt.page
				}})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				from, ended := time.Now(), make(chan struct{})
				var p *Problem
				var err error
				go func() {
					p, err = tt.run(f, ctx)
					close(ended)
				}()
				select {
				case <-ended:
					if err != nil || p.Reason != azure.Unreachable || !strings.Contains(p.Message, "did not answer in time") {
						t.Errorf("got %+v, %v, want that Azure did not answer", p, err)
					}
					if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("it has not ended after a day")
					giveUp()
					<-ended
				}
				if len(f.questions) != tt.asked || len(f.changes()) != 0 {
					t.Errorf("asked %+v and sent %q", f.questions, f.changes())
				}
				// The next one can begin, and the list is read as ever.
				if got, err := f.EnableSecrets(t.Context(), "payments-prod", names, false); err != nil || !reflect.DeepEqual(got, &Changed{Done: names}) {
					t.Errorf("the next one: got %+v, %v", got, err)
				}
			})
		})
	}
}

// A list of vaults whose pages come in time and never end would keep a change
// as well. The list has an end for that: after more pages than any tenant has
// vaults for, the change ends, says that the list did not end, asks nobody and
// sends nothing.
func TestAChangeAfterAListOfVaultsThatDoesNotEnd(t *testing.T) {
	f := signedIn(t)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	pages := 0
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			if pages++; pages > 5000 {
				giveUp() // or the test would not end either
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"totalRecords":1,"count":0,"data":[],"$skipToken":"more"}`))
			return true
		}
	})
	got, err := f.DeleteSecrets(ctx, "payments-prod", []string{"api-key-00"})
	if told := (failure{}); got != nil || !errors.As(err, &told) || told.Reason != azure.Other || told.Message != "Azure's list of your vaults did not end, so the change was not sent" {
		t.Errorf("got %+v and %v after %d pages", got, err, pages)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// The window shows its stop from the moment it asks for a copy, an import or a
// change of several secrets, and the session may have to ask Azure for its
// list of vaults first. Whoever stops it meanwhile is asked nothing
// afterwards: no question comes, no file is to be chosen, and nothing is sent.
// That stop was for this one, and the next one is asked as ever.
func TestAStopWhileTheFirstListOfVaultsIsRead(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	for what, run := range map[string]func(*fixture, context.Context) (nothing bool, err error){
		"a deletion": func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.DeleteSecrets(ctx, "payments-prod", names)
			return got == nil, err
		},
		"switching off": func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.EnableSecrets(ctx, "payments-prod", names, false)
			return got == nil, err
		},
		"a copy": func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.CopySecrets(ctx, "payments-prod", names, "payments-dev", "")
			return got == nil, err
		},
		"an import": func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.ImportSecrets(ctx, "payments-prod")
			return got == nil, err
		},
	} {
		t.Run(what, func(t *testing.T) {
			f := start(t, "")
			f.opens(t, "name,value\nnew-one,hunter2\n")
			files := 0
			f.o.OpenPath = func(string, ...string) (string, error) { files++; return f.pick, nil }
			asked, let := make(chan struct{}), make(chan struct{})
			f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
			if s := f.Start(t.Context()); !s.SignedIn {
				t.Fatalf("not signed in: %+v", s)
			}
			f.answer = func(Question) bool { return false }
			var nothing bool
			var err error
			ended := make(chan struct{})
			go func() {
				nothing, err = run(f, t.Context())
				close(ended)
			}()
			<-asked
			f.StopCreating()
			// The stop ends the wait. The read is the session's and goes on.
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Error("the stop has not ended the wait for Azure's list of vaults")
			}
			close(let)
			<-ended
			if !nothing || err != nil || len(f.questions) != 0 || files != 0 || len(f.changes()) != 0 {
				t.Errorf("stopped: got nothing %v, %v, asked %+v and for %d files, sent %q", nothing, err, f.questions, files, f.changes())
			}
			f.questions, files = nil, 0
			if nothing, err := run(f, t.Context()); !nothing || err != nil || len(f.questions) != 1 || files != map[bool]int{true: 1}[what == "an import"] || len(f.changes()) != 0 {
				t.Errorf("the next one: got nothing %v, %v, asked %+v and for %d files, sent %q", nothing, err, f.questions, files, f.changes())
			}
		})
	}
}

// The list of what is deleted in a vault has an end as well. A copy and an
// import go on without that list where a vault has none for the user, because
// Azure refuses a name that is taken there anyway. A list that goes on and on
// is another matter, as one that does not come in time is: it ends them before
// anybody is asked, and a bring-back or a purge with them.
func TestAChangeAfterAListOfDeletedSecretsThatDoesNotEnd(t *testing.T) {
	const noEnd = "the list of the deleted secrets of %s did not end, so nothing was changed"
	for what, tt := range map[string]struct {
		vault string
		run   func(*fixture, context.Context) (*Problem, error)
	}{
		"a copy": {"payments-dev", func(f *fixture, ctx context.Context) (*Problem, error) {
			got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00"}, "payments-dev", "")
			if err != nil || got == nil || got.Problem == nil || !reflect.DeepEqual(got, &Copied{Vault: "payments-dev", Problem: got.Problem}) {
				return nil, fmt.Errorf("got %+v, %v", got, err)
			}
			return got.Problem, nil
		}},
		"an import": {"payments-prod", func(f *fixture, ctx context.Context) (*Problem, error) {
			f.opens(t, "name,value\nnew-one,hunter2\n")
			got, err := f.ImportSecrets(ctx, "payments-prod")
			if told := (failure{}); got == nil && errors.As(err, &told) {
				return told.Problem, nil
			}
			return nil, fmt.Errorf("got %+v, %v", got, err)
		}},
		"a bring-back": {"payments-prod", func(f *fixture, ctx context.Context) (*Problem, error) {
			done, err := f.RecoverSecret(ctx, "payments-prod", "old-key")
			if told := (failure{}); !done && errors.As(err, &told) {
				return told.Problem, nil
			}
			return nil, fmt.Errorf("got %v, %v", done, err)
		}},
		"a purge": {"payments-prod", func(f *fixture, ctx context.Context) (*Problem, error) {
			done, err := f.PurgeSecret(ctx, "payments-prod", "old-key")
			if told := (failure{}); !done && errors.As(err, &told) {
				return told.Problem, nil
			}
			return nil, fmt.Errorf("got %v, %v", done, err)
		}},
	} {
		t.Run(what, func(t *testing.T) {
			f := signedIn(t)
			ctx, giveUp := context.WithCancel(t.Context())
			defer giveUp()
			pages := 0
			f.azure.Change(func() {
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path != "/deletedsecrets" || r.Header.Get("Authorization") == "" {
						return false
					}
					if pages++; pages > 45000 {
						giveUp() // or the test would not end either
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://` + r.Host + `/deletedsecrets?api-version=7.5&$skiptoken=1"}`))
					return true
				}
			})
			p, err := tt.run(f, ctx)
			if err != nil || p.Reason != azure.Other || p.Message != fmt.Sprintf(noEnd, tt.vault) {
				t.Errorf("got %+v, %v after %d pages", p, err, pages)
			}
			if len(f.questions) != 0 || len(f.changes()) != 0 {
				t.Errorf("asked %+v, sent %v", f.questions, f.changes())
			}
		})
	}
}

// A copy and an import read several lists before they ask, one after the
// other, and a copy reads them once more after the yes. A stop is looked at
// between two of them: whoever has asked for an end waits for the page that
// is on its way, and for no other list. Before the question that ends it without
// one, and after the yes no secret was tried: the window hears then which
// ones were to be copied, and of the others why they stay behind, as the
// question has said it.
func TestAStopBetweenTwoLists(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	// With these, a copy has one of each kind that stays behind: api-key-02 is
	// in the other vault, api-key-03 is deleted there, api-key-04 is disabled,
	// and the last one is in neither.
	all := append(slices.Clone(names), "api-key-02", "api-key-03", "api-key-04", "not-there")
	untried := &Copied{Skipped: all[2:3], Deleted: all[3:4], Left: all[4:5], Missing: all[5:], Rest: names}
	nothing := func(got any, err error) error {
		if !reflect.ValueOf(got).IsNil() || err != nil {
			return fmt.Errorf("got %+v, %v", got, err)
		}
		return nil
	}
	copied := func(f *fixture, ctx context.Context) (*Copied, error) {
		return f.CopySecrets(ctx, "payments-prod", all, "payments-dev", "")
	}
	const vaults, prod, dev = "management /providers/Microsoft.ResourceGraph/resources", "payments-prod /secrets", "payments-dev /secrets"
	for what, tt := range map[string]struct {
		run   func(*fixture, context.Context) error
		at    string // the list during which the stop comes
		nth   int    // and which time it is read
		asked int    // questions before that
	}{
		"a copy, whether the window may reach the vault": {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, vaults, 1, 0},
		"a copy, the vaults that Azure lists":            {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, vaults, 2, 0},
		"a copy, where they are":                         {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, prod, 1, 0},
		"a copy, where they go":                          {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, dev, 1, 0},
		"a copy after the yes, where they are": {func(f *fixture, ctx context.Context) error {
			if got, err := copied(f, ctx); err != nil || !reflect.DeepEqual(got, untried) {
				return fmt.Errorf("got %+v, %v", got, err)
			}
			return nil
		}, prod, 2, 1},
		"a copy after the yes, where they go": {func(f *fixture, ctx context.Context) error {
			if got, err := copied(f, ctx); err != nil || !reflect.DeepEqual(got, untried) {
				return fmt.Errorf("got %+v, %v", got, err)
			}
			return nil
		}, dev, 2, 1},
		"an import, the list": {func(f *fixture, ctx context.Context) error {
			return nothing(f.ImportSecrets(ctx, "payments-prod"))
		}, prod, 1, 0},
		"a deletion, whether the window may reach the vault": {func(f *fixture, ctx context.Context) error {
			return nothing(f.DeleteSecrets(ctx, "payments-prod", names))
		}, vaults, 1, 0},
	} {
		t.Run(what, func(t *testing.T) {
			f := signedIn(t)
			f.opens(t, "name,value\nnew-one,hunter2\n")
			times, stopped := 0, false
			var after []string // what was asked of Azure once the stop had come
			f.azure.Change(func() {
				f.vaults[1].Secrets = append(f.vaults[1].Secrets, theirs("api-key-02"))
				f.vaults[1].Deleted = []*fakeazure.Deleted{{Object: theirs("api-key-03")}}
				f.vaults[0].Secrets[4].Versions[1].Disabled = true
				f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
					if r.Header.Get("Authorization") == "" {
						return false
					}
					list := strings.SplitN(r.Host, ".", 2)[0] + " " + r.URL.Path
					first := r.URL.Query().Get("$skiptoken") == "" && r.URL.Query().Get("$skipToken") == ""
					switch {
					case list == tt.at && !first && !stopped: // the next page of a list that is read
					case list == tt.at && !first:
						after = append(after, list+", its next page")
					case list != tt.at && stopped:
						after = append(after, list)
					case list != tt.at:
					case times+1 == tt.nth:
						times, stopped = times+1, true
						f.StopCreating() // which ends a wait for the list of vaults at once
					case stopped:
						after = append(after, list+", once more")
					default:
						times++
					}
					return false
				}
			})
			if err := tt.run(f, t.Context()); err != nil {
				t.Error(err)
			}
			if !stopped || len(after) != 0 {
				t.Errorf("the stop came %t, and Azure was still asked for %q", stopped, after)
			}
			if len(f.questions) != tt.asked || len(f.changes()) != 0 {
				t.Errorf("asked %+v, sent %v", f.questions, f.changes())
			}
		})
	}
}

// A list can have many pages, and one that goes on and on has forty thousand
// of them. So a stop is looked at between two pages as well, wherever a copy,
// an import or a change of several secrets reads a list: the page that is on
// its way is read, and no other one. Before the question that ends it without
// one. After the yes nothing is sent for the secret whose look was stopped:
// the window hears that it was not tried, nor the ones after it.
func TestAStopBetweenTwoPages(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	nothing := func(got any, err error) error {
		if !reflect.ValueOf(got).IsNil() || err != nil {
			return fmt.Errorf("got %+v, %v", got, err)
		}
		return nil
	}
	untried := func(got, want any, err error) error {
		if err != nil || !reflect.DeepEqual(got, want) {
			return fmt.Errorf("got %+v, %v", got, err)
		}
		return nil
	}
	deleted := func(f *fixture, ctx context.Context) (*Changed, error) {
		return f.DeleteSecrets(ctx, "payments-prod", names)
	}
	switched := func(f *fixture, ctx context.Context) (*Changed, error) {
		return f.EnableSecrets(ctx, "payments-prod", names, false)
	}
	// A deleted secret of the other vault has the last name, so that one
	// stays behind, as the question says.
	copied := func(f *fixture, ctx context.Context) (*Copied, error) {
		return f.CopySecrets(ctx, "payments-prod", append(slices.Clone(names), "api-key-03"), "payments-dev", "")
	}
	behind := &Copied{Deleted: []string{"api-key-03"}, Rest: names}
	imported := func(f *fixture, ctx context.Context) (*Imported, error) {
		return f.ImportSecrets(ctx, "payments-prod")
	}
	const prod, dev = "payments-prod /secrets", "payments-dev /secrets"
	for what, tt := range map[string]struct {
		run   func(*fixture, context.Context) error
		at    string // the list whose pages keep coming
		asked int    // questions before it is read so
	}{
		"a deletion, the secrets of the vault":    {func(f *fixture, ctx context.Context) error { return nothing(deleted(f, ctx)) }, prod, 0},
		"switching off, the secrets of the vault": {func(f *fixture, ctx context.Context) error { return nothing(switched(f, ctx)) }, prod, 0},
		"a copy, where they are":                  {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, prod, 0},
		"a copy, where they go":                   {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, dev, 0},
		"a copy, what is deleted where they go":   {func(f *fixture, ctx context.Context) error { return nothing(copied(f, ctx)) }, "payments-dev /deletedsecrets", 0},
		"an import, the secrets of the vault":     {func(f *fixture, ctx context.Context) error { return nothing(imported(f, ctx)) }, prod, 0},
		"an import, what is deleted in the vault": {func(f *fixture, ctx context.Context) error { return nothing(imported(f, ctx)) }, "payments-prod /deletedsecrets", 0},
		"a deletion after the yes, the secrets of the vault": {func(f *fixture, ctx context.Context) error {
			got, err := deleted(f, ctx)
			return untried(got, &Changed{Rest: names}, err)
		}, prod, 1},
		"a deletion after the yes, the versions of a secret": {func(f *fixture, ctx context.Context) error {
			got, err := deleted(f, ctx)
			return untried(got, &Changed{Rest: names}, err)
		}, prod + "/api-key-00/versions", 1},
		"switching off after the yes, the versions of a secret": {func(f *fixture, ctx context.Context) error {
			got, err := switched(f, ctx)
			return untried(got, &Changed{Rest: names}, err)
		}, prod + "/api-key-00/versions", 1},
		"a copy after the yes, where they are": {func(f *fixture, ctx context.Context) error {
			got, err := copied(f, ctx)
			return untried(got, behind, err)
		}, prod, 1},
		"a copy after the yes, what is deleted where they go": {func(f *fixture, ctx context.Context) error {
			got, err := copied(f, ctx)
			return untried(got, behind, err)
		}, "payments-dev /deletedsecrets", 1},
		"a copy after the yes, whether the name is free": {func(f *fixture, ctx context.Context) error {
			got, err := copied(f, ctx)
			return untried(got, behind, err)
		}, dev + "/api-key-00/versions", 1},
		"an import after the yes, whether the name is free": {func(f *fixture, ctx context.Context) error {
			got, err := imported(f, ctx)
			return untried(got, &Imported{Rest: []string{"new-one"}}, err)
		}, prod + "/new-one/versions", 1},
	} {
		t.Run(what, func(t *testing.T) {
			f := signedIn(t)
			f.opens(t, "name,value\nnew-one,hunter2\n")
			const stopAt, enough = 3, 50
			pages := 0
			f.azure.Change(func() {
				f.vaults[1].Deleted = []*fakeazure.Deleted{{Object: theirs("api-key-03")}}
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Header.Get("Authorization") == "" || strings.SplitN(r.Host, ".", 2)[0]+" "+r.URL.Path != tt.at || len(f.questions) < tt.asked {
						return false
					}
					if pages++; pages == stopAt {
						f.StopCreating()
					}
					w.Header().Set("Content-Type", "application/json")
					next := fmt.Sprintf(`"https://%s%s?api-version=7.5&$skiptoken=%d"`, r.Host, r.URL.Path, pages)
					if pages == stopAt+enough { // a list that nobody stops ends here, or the test would not end either
						next = "null"
					}
					_, _ = w.Write([]byte(`{"value":[],"nextLink":` + next + `}`))
					return true
				}
			})
			if err := tt.run(f, t.Context()); err != nil {
				t.Error(err)
			}
			if pages != stopAt {
				t.Errorf("the stop came with page %d, and Azure was asked for %d pages of that list", stopAt, pages)
			}
			if len(f.questions) != tt.asked || len(f.changes()) != 0 {
				t.Errorf("asked %+v, sent %v", f.questions, f.changes())
			}
		})
	}
}

// The session asks Azure for its list of vaults once at a time, and a call
// that needs the list meanwhile waits for that. A call that the window gives
// up on while it waits ends then, and not when Azure answers. The read goes
// on, and whoever comes after it finds what it has brought.
func TestACallThatIsGivenUpWaitsForNoOtherCallsVaults(t *testing.T) {
	f := start(t, "")
	asked, let := make(chan struct{}), make(chan struct{})
	f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	type list struct {
		vaults []azure.Vault
		err    error
	}
	first := make(chan list, 1)
	go func() {
		vaults, err := f.Vaults(t.Context())
		first <- list{vaults, err}
	}()
	<-asked

	ctx, giveUp := context.WithCancel(t.Context())
	second := make(chan error, 1)
	go func() {
		_, err := f.Items(ctx, "payments-prod", azure.Secret, "")
		second <- err
	}()
	giveUp()
	select {
	case err := <-second:
		if err == nil {
			t.Error("a call that was given up has read a vault")
		}
		second = nil
	case <-time.After(5 * time.Second):
		t.Error("a call that was given up still waits for the list of vaults that another call waits for")
	}

	close(let)
	if second != nil {
		<-second
	}
	if got := <-first; got.err != nil || len(got.vaults) != 2 {
		t.Errorf("the call that read the list: got %v, %v", got.vaults, got.err)
	}
	if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
		t.Errorf("the next call: got %+v, %v", page, err)
	}
	// Only the first call has asked Azure for the list.
	if asked := slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, "ResourceGraph") }); len(asked) != 1 {
		t.Errorf("Azure was asked for its list of vaults %d times: %v", len(asked), asked)
	}
}

// Whatever changes something can wait for a list of vaults that another call
// has asked for as well: a copy, an import and a change of several secrets,
// and every change of one thing. The window does not give up on all of them,
// and that answer can stall, as can the answer to the read after it. So such
// a call waits two minutes at most, whatever becomes of those reads. Then the
// window hears that Azure did not answer and that nothing was sent. The other
// call hears that Azure did not answer when the two minutes of its page are
// over, and the session reads its list again for the next one.
func TestAChangeWaitsTwoMinutesForAnotherCallsVaults(t *testing.T) {
	names := []string{"api-key-00", "api-key-01"}
	// nothing is the error of a call that has nothing else to tell.
	nothing := func(got any, err error) error {
		if !reflect.ValueOf(got).IsNil() {
			return fmt.Errorf("got %+v, %v", got, err)
		}
		return err
	}
	// Whoever has opened a vault before needs no list to reach it.
	const opened = `{"signIn":"cli","opened":["payments-prod"]}`
	type change struct {
		saved string
		run   func(*fixture, context.Context) error
	}
	all := map[string]change{
		"a deletion": {"", func(f *fixture, ctx context.Context) error {
			return nothing(f.DeleteSecrets(ctx, "payments-prod", names))
		}},
		"switching off": {"", func(f *fixture, ctx context.Context) error {
			return nothing(f.EnableSecrets(ctx, "payments-prod", names, false))
		}},
		"an import": {"", func(f *fixture, ctx context.Context) error {
			return nothing(f.ImportSecrets(ctx, "payments-prod"))
		}},
		"a copy, whether the window may reach the vault": {"", func(f *fixture, ctx context.Context) error {
			return nothing(f.CopySecrets(ctx, "payments-prod", names, "payments-dev", ""))
		}},
		"a copy, the vaults that Azure lists": {opened, func(f *fixture, ctx context.Context) error {
			return nothing(f.CopySecrets(ctx, "payments-prod", names, "payments-dev", ""))
		}},
	}
	for what, run := range single {
		all["of one thing: "+what] = change{"", run}
	}
	for what, tt := range all {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, tt.saved)
				asked, lists := make(chan struct{}), 0
				var answers atomic.Bool // whether Azure answers by now
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
					if !strings.Contains(r.URL.Path, "ResourceGraph") {
						return false
					}
					if lists++; lists == 1 {
						close(asked)
					}
					return !answers.Load()
				}})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				window, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				var vaults []azure.Vault
				var other error
				first := make(chan struct{})
				go func() {
					vaults, other = f.Vaults(window)
					close(first)
				}()
				<-asked
				time.Sleep(time.Second) // so that the change comes while that read is on its way

				from, ended := time.Now(), make(chan struct{})
				var err error
				go func() {
					err = tt.run(f, t.Context())
					close(ended)
				}()
				select {
				case <-ended:
					answers.Store(true)
					if told := (failure{}); !errors.As(err, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time, so the change was not sent" {
						t.Errorf("got %v, want that Azure did not answer", err)
					}
					if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("it has not ended after a day")
					f.SignOut(t.Context()) // or the test would not end either
					<-ended
				}
				if len(f.questions) != 0 || len(f.changes()) != 0 {
					t.Errorf("asked %+v and sent %q", f.questions, f.changes())
				}
				// The other call has ended as well, and not with words about a change.
				select {
				case <-first:
					if told := (failure{}); vaults != nil || !errors.As(other, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time" {
						t.Errorf("the other call: got %v, %v", vaults, other)
					}
				case <-time.After(24 * time.Hour):
					t.Error("the other call has not ended after a day")
					giveUp()
					<-first
					return
				}
				// The next one can begin, and finds the list.
				if got, err := f.EnableSecrets(t.Context(), "payments-prod", names, false); err != nil || !reflect.DeepEqual(got, &Changed{Done: names}) {
					t.Errorf("the next one: got %+v, %v", got, err)
				}
				time.Sleep(2 * time.Minute) // the read that the change has left behind has ended then
			})
		})
	}
}

// givenUp is the context of a call that is given up while it waits. Whoever
// asks first finds it over. Whoever asks again waits: no context is like
// that, and it stands here for the moment between the end of a call and the
// end of the read that the call has waited for.
type givenUp struct {
	context.Context
	asked atomic.Bool
}

func (g *givenUp) Done() <-chan struct{} {
	if g.asked.Swap(true) {
		return nil
	}
	over := make(chan struct{})
	close(over)
	return over
}

func (*givenUp) Err() error { return context.Canceled }

// A call can end while the read that it waits for is on its way, and that
// read began before the call came. The call looks at no list after that: the
// read that is on its way is still the one from before it, and what that
// brings a moment later is no answer to the call. Here it brings a whole list
// without the vault, and the call does not take that for Azure's no.
func TestACallThatHasEndedLooksAtNoList(t *testing.T) {
	f := start(t, "")
	asked, let := make(chan struct{}), make(chan struct{})
	f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	f.lists(func(_ int, w http.ResponseWriter) { listOf(w, "payments-dev") })
	go func() { _, _ = f.Vaults(t.Context()) }()
	<-asked
	type answer struct {
		listed bool
		err    error
	}
	got := make(chan answer, 1)
	go func() {
		listed, err := f.conn.lists(&givenUp{Context: t.Context()}, "payments-prod")
		got <- answer{listed, err}
	}()
	select {
	case a := <-got:
		if a.listed || a.err == nil {
			t.Errorf("got %v, %v", a.listed, a.err)
		}
		close(let)
	case <-time.After(5 * time.Second):
		close(let)
		a := <-got
		t.Errorf("a call that has ended has waited for the list from before it, and got %v, %v", a.listed, a.err)
	}
}

// The two minutes of a change are for all of its waiting, and not for each
// read that it waits for. Here the list that is on its way comes after a
// minute and a half and does not have the vault, and the read after it
// stalls. A change to something in a vault waits to hear whether the window
// may reach the vault. A change to a vault itself, which the user has opened
// before, waits to hear where Azure has it.
func TestTheTwoMinutesOfAChangeAreForAllOfItsWaiting(t *testing.T) {
	for what, tt := range map[string]struct {
		saved  string
		change func(*fixture, context.Context) error
	}{
		"a secret": {"", func(f *fixture, ctx context.Context) error {
			return errorOf(f.DeleteSecret(ctx, "payments-prod", "api-key-00"))
		}},
		"the vault itself": {`{"opened":["payments-prod"]}`, func(f *fixture, ctx context.Context) error {
			return errorOf(f.GrantAccess(ctx, "payments-prod"))
		}},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, tt.saved)
				lists := 0
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
					if !strings.Contains(r.URL.Path, "ResourceGraph") {
						return false
					}
					lists++
					return lists == 2
				}})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.azure.Change(func() { f.azure.Delay = 90 * time.Second })
				f.lists(func(_ int, w http.ResponseWriter) { listOf(w, "payments-dev") })
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(time.Second)
				from := time.Now()
				err := tt.change(f, t.Context())
				if told := (failure{}); !errors.As(err, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time, so the change was not sent" {
					t.Errorf("got %v, want that Azure did not answer", err)
				}
				if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
					t.Errorf("it ended after %v, want 2 minutes", took)
				}
				if len(f.questions) != 0 || len(f.changes()) != 0 {
					t.Errorf("asked %+v and sent %q", f.questions, f.changes())
				}
				time.Sleep(5 * time.Minute) // the read that the change has left behind has ended then
			})
		})
	}
}

// A read of Azure's list of vaults ends with its session: Azure is asked for
// nothing more, and nothing is taken for a list, not an empty one either. A
// call that still has that session can hear of its end from the session or
// from the read, whichever it sees first, and both say the same: that the
// session is over, and not that Azure lists nothing. What the session had is
// as it was.
func TestAReadForASessionThatIsOverBringsNothing(t *testing.T) {
	for how, leave := range leaves {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := signedIn(t)
				if vaults, err := f.Vaults(t.Context()); err != nil || len(vaults) != 2 {
					t.Fatalf("got %v, %v", vaults, err)
				}
				old, err := f.current()
				if err != nil {
					t.Fatal(err)
				}
				leave(f)
				before := len(f.azure.Requests())
				for range 100 {
					if vaults, err := old.listVaults(context.Background()); vaults != nil || err != errOver {
						t.Fatalf("got %v, %v, want that the session is over", vaults, err)
					}
					synctest.Wait() // the read has ended then
					if v, ok := old.listed("payments-prod"); !ok || v.Name != "payments-prod" {
						t.Fatalf("the session has %v, %t of the vault that it had", v, ok)
					}
				}
				if asked := f.azure.Requests()[before:]; len(asked) != 0 || len(f.questions) != 0 {
					t.Errorf("Azure was asked for %q, and the user %+v", asked, f.questions)
				}
			})
		})
	}
}

// slowly is an Azure that takes so long for each list of its vaults, and no
// time for anything else.
type slowly struct {
	http.RoundTripper
	takes time.Duration
}

func (s slowly) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "ResourceGraph") {
		select {
		case <-time.After(s.takes):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return s.RoundTripper.RoundTrip(r)
}

// A copy waits for Azure's list of vaults twice: to hear whether the window
// may reach the vault that the secrets are in, and to hear which vaults Azure
// lists now. Its two minutes are for both waits together. Here a list is on
// its way that does not have the vault, so the copy waits for that one, for
// the one after it, which has the vault, and then for a third.
func TestTheTwoMinutesOfACopyAreForBothOfItsWaits(t *testing.T) {
	for what, tt := range map[string]struct {
		takes time.Duration // each list
		asks  int
		after time.Duration
	}{
		// 29 seconds, 30 and 30.
		"lists that come in time": {30 * time.Second, 1, 89 * time.Second},
		// 49 seconds and 50, and the third list would come 29 seconds late.
		"lists that take too long together": {50 * time.Second, 0, 2 * time.Minute},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.o.HTTP = egress.New(slowly{f.azure, tt.takes})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.lists(func(n int, w http.ResponseWriter) {
					if n == 1 {
						listOf(w, "payments-dev")
						return
					}
					listOf(w, "payments-dev", "payments-prod")
				})
				f.answer = func(Question) bool { return false }
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(time.Second)
				from := time.Now()
				got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00"}, "payments-dev", "")
				if tt.asks == 0 {
					if told := (failure{}); got != nil || !errors.As(err, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time, so the change was not sent" {
						t.Errorf("got %+v, %v, want that Azure did not answer", got, err)
					}
				} else if err != nil {
					t.Errorf("got %+v, %v", got, err)
				}
				if took := time.Since(from); took != tt.after || len(f.questions) != tt.asks || len(f.changes()) != 0 {
					t.Errorf("it ended after %v, asked %+v and sent %q", took, f.questions, f.changes())
				}
				time.Sleep(5 * time.Minute) // the read that the copy has left behind has ended then
			})
		})
	}
}

// Those two minutes are for the waits, and for nothing else of the copy. Its
// question can stay open for longer: whoever says yes after three minutes
// still gets the copy.
func TestTheTwoMinutesOfACopyAreOnlyForItsWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		f.answer = func(Question) bool { time.Sleep(3 * time.Minute); return true }
		got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
		if err != nil || got == nil || len(got.Created) != 2 || got.Problem != nil {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}

// The session reads Azure's list of vaults, and no call does. So the call
// that asked for it first can be given up as well: it ends then, the read goes
// on, and the session keeps what it brings for whoever comes next.
func TestACallThatIsGivenUpDoesNotEndTheListOfVaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, "")
		var lists atomic.Int32
		asked, let := make(chan struct{}), make(chan struct{})
		first := sync.OnceFunc(func() { close(asked) })
		f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", func() { lists.Add(1); first() }, let})
		if s := f.Start(t.Context()); !s.SignedIn {
			t.Fatalf("not signed in: %+v", s)
		}
		ctx, giveUp := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() {
			_, err := f.Vaults(ctx)
			ended <- err
		}()
		<-asked
		giveUp()
		synctest.Wait()
		select {
		case err := <-ended:
			if err == nil {
				t.Error("a call that was given up has got a list")
			}
		default:
			t.Error("a call that was given up still waits for Azure's list of vaults")
		}

		close(let)
		if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
			t.Errorf("the next call: got %+v, %v", page, err)
		}
		if found := f.FindVaults("payments"); len(found) != 2 {
			t.Errorf("the session keeps %v", found)
		}
		if n := lists.Load(); n != 1 {
			t.Errorf("Azure was asked for its list of vaults %d times", n)
		}
	})
}

// Whoever asks for the list of vaults gets one that Azure was asked for after
// that, and not the one that is on its way: that one can be older than the
// question, and a copy goes by what Azure lists now. All who ask while Azure
// answers wait for the same next list.
func TestAListOfVaultsIsAskedForAfterItsCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, "")
		asked, let := make(chan struct{}), make(chan struct{})
		f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
		if s := f.Start(t.Context()); !s.SignedIn {
			t.Fatalf("not signed in: %+v", s)
		}
		// Each list that Azure sends has one vault, named after how many lists
		// it has sent.
		lists := 0
		f.azure.Change(func() {
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.Contains(r.URL.Path, "ResourceGraph") {
					return false
				}
				lists++
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"totalRecords":1,"count":1,"data":[{"name":"list-%d"}]}`, lists)
				return true
			}
		})
		ask := func() chan []azure.Vault {
			got := make(chan []azure.Vault, 1)
			go func() {
				vaults, err := f.Vaults(t.Context())
				if err != nil {
					t.Error(err)
				}
				got <- vaults
			}()
			return got
		}
		first := ask()
		<-asked
		second, third := ask(), ask()
		synctest.Wait()
		close(let)
		for n, got := range []chan []azure.Vault{first, second, third} {
			want := []string{"list-1", "list-2", "list-2"}[n]
			if vaults := <-got; len(vaults) != 1 || vaults[0].Name != want {
				t.Errorf("call %d: got %v, want %s", n+1, vaults, want)
			}
		}
		if lists != 2 {
			t.Errorf("Azure was asked for its list of vaults %d times", lists)
		}
	})
}

// A read of Azure's list of vaults that stalls is not the answer to a call
// that came while it was on its way: such a call gets the read after it. So
// asking again helps. It does not help at once, because the session reads
// once at a time and no call ends a read, but as soon as that read has ended,
// which the two minutes of its page see to. Here the window gives its first
// list up after five seconds, and what comes then has its answer when the
// rest of the two minutes is over. A change waits no longer for that than its
// own two minutes: see TestAChangeWaitsTwoMinutesForAnotherCallsVaults.
func TestACallThatComesWhileAReadStallsGetsTheReadAfterIt(t *testing.T) {
	for what, call := range map[string]func(*testing.T, *fixture){
		"the window's list": func(t *testing.T, f *fixture) {
			if vaults, err := f.Vaults(t.Context()); err != nil || len(vaults) != 2 {
				t.Errorf("got %v, %v", vaults, err)
			}
		},
		"a look into a vault": func(t *testing.T, f *fixture) {
			if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
				t.Errorf("got %+v, %v", page, err)
			}
		},
		"a change": func(t *testing.T, f *fixture) {
			if _, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00"); err != nil || len(f.questions) != 1 {
				t.Errorf("got %v, and asked %+v", err, f.questions)
			}
		},
		"whether the window may open a vault": func(t *testing.T, f *fixture) {
			if ok, err := f.AllowVault(t.Context(), "payments-prod"); !ok || err != nil || len(f.questions) != 0 {
				t.Errorf("got %v, %v, and asked %+v", ok, err, f.questions)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				lists := 0
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
					if !strings.Contains(r.URL.Path, "ResourceGraph") {
						return false
					}
					lists++
					return lists == 1 // only the first answer stalls
				}})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				ctx, giveUp := context.WithTimeout(t.Context(), 5*time.Second)
				defer giveUp()
				if _, err := f.Vaults(ctx); err == nil {
					t.Fatal("the first list has come")
				}
				from := time.Now()
				call(t, f)
				if took := time.Since(from).Truncate(time.Second); took != 115*time.Second || lists != 2 {
					t.Errorf("it ended after %v, and Azure was asked for %d lists", took, lists)
				}
			})
		})
	}
}

// What goes wrong with a read that began before a call came is not the
// answer to that call either. Azure refuses the list that is on its way, and
// sends the next one whole. So the user reads that Azure does not list a
// vault which that list does not have, and not that nobody could tell, and a
// vault that it has is open to the window.
func TestAReadThatFailsIsNoAnswerToACallThatCameAfterItBegan(t *testing.T) {
	const doesNotList = "Azure does not list this vault among yours. Open it only if you know it: whoever runs a vault can see who asks it for what."
	for what, call := range map[string]func(*testing.T, *fixture){
		"a vault that Azure does not list": func(t *testing.T, f *fixture) {
			if ok, err := f.AllowVault(t.Context(), "evil-vault"); ok || err != nil {
				t.Errorf("got %v, %v", ok, err)
			}
			if len(f.questions) != 1 || f.questions[0].Text != doesNotList {
				t.Errorf("asked %+v", f.questions)
			}
		},
		"a vault that the next list has": func(t *testing.T, f *fixture) {
			if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
				t.Errorf("got %+v, %v", page, err)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = 200 * time.Millisecond
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				asked := f.lists(func(n int, w http.ResponseWriter) {
					if n == 1 {
						noList(w)
						return
					}
					listOf(w, "payments-prod")
				})
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(50 * time.Millisecond)
				call(t, f)
				if n := asked(); n != 2 {
					t.Errorf("Azure was asked for its list of vaults %d times", n)
				}
			})
		})
	}
}

// The read of Azure's list of vaults ends with its session. Whoever signs
// out, goes to another tenant or signs in again has left it behind. The answer
// that is on its way counts for nothing then. Azure is asked for no more of
// the list, and for no list for those who waited. They end and hear why, a
// change also that it was not sent. Nobody is asked anything, and neither the
// session that is over nor the next one keeps anything of it. No read is left
// behind either: this test would not end.
func TestTheListOfVaultsEndsWithItsSession(t *testing.T) {
	for what, leave := range map[string]func(*fixture){
		"signed out":      func(f *fixture) { f.SignOut(t.Context()) },
		"another tenant":  func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
		"signed in again": func(f *fixture) { _, _ = f.SignIn(t.Context(), "") },
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.GraphPage = 1 // the list has two pages
				var lists atomic.Int32
				asked, let := make(chan struct{}), make(chan struct{})
				first := sync.OnceFunc(func() { close(asked) })
				f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", func() { lists.Add(1); first() }, let})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				old := f.conn
				f.answer = func(Question) bool { return false }
				ended := map[string]chan error{}
				call := func(who string, do func() error) {
					end := make(chan error, 1)
					ended[who] = end
					go func() { end <- do() }()
				}
				list := func() error {
					_, err := f.Vaults(t.Context())
					return err
				}
				call("the window's list", list)
				<-asked
				call("the list after that one", list)
				call("a change", func() error {
					_, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00")
					return err
				})
				opened := make(chan bool, 1)
				go func() {
					ok, _ := f.AllowVault(t.Context(), "payments-prod")
					opened <- ok
				}()
				synctest.Wait()

				leave(f)
				close(let)
				synctest.Wait()
				for who, end := range ended {
					want := errOver.Error()
					if who == "a change" {
						want = "Azure's list of your vaults did not come, so the change was not sent: " + want
					}
					select {
					case err := <-end:
						if err == nil || err.Error() != want {
							t.Errorf("%s: got %v", who, err)
						}
					default:
						t.Errorf("%s has not ended", who)
					}
				}
				select {
				case ok := <-opened:
					if ok || len(f.questions) != 0 {
						t.Errorf("whether the window may open a vault: got %v, asked %+v", ok, f.questions)
					}
				default:
					t.Error("whether the window may open a vault has not ended")
				}
				// A call that still has the session finds nothing to ask either,
				// and nothing asks for a token for it.
				f.login.mu.Lock()
				f.login.during = func() { t.Error("a token was asked for, for a session that is over") }
				f.login.mu.Unlock()
				if vaults, err := old.listVaults(t.Context()); vaults != nil || err != errOver {
					t.Errorf("a call that comes later: got %v, %v", vaults, err)
				}
				synctest.Wait()
				f.login.mu.Lock()
				f.login.during = nil
				f.login.mu.Unlock()
				if n := lists.Load(); n != 1 {
					t.Errorf("Azure was asked for the list %d times, want only the once before the session ended", n)
				}
				if old.vaults != nil || len(old.seen) != 0 {
					t.Errorf("the session that is over keeps %v and %v", old.vaults, old.seen)
				}
				if now := f.conn; now != nil && (now.vaults != nil || len(now.seen) != 0) {
					t.Errorf("the next session has %v and %v", now.vaults, now.seen)
				}
			})
		})
	}
}

// One yes is for at most 50 secrets, and the question names each of them:
// whoever says yes has had every name to read, and two sets of secrets are
// two questions. More than that is refused before anybody is asked and before
// anything is sent. What counts is what would be changed, not what the window
// sends: the list of the vault says what there is, so what the window makes up
// costs nothing, and secrets that stay as they are take none of the 50. Of
// those the question names the first.
func TestOneYesIsForSecretsThatTheQuestionNames(t *testing.T) {
	long := func(kind string, n int) string {
		return fmt.Sprintf("%s-%02d-%s", kind, n, strings.Repeat("x", 127-len(kind)-4))
	}
	for name, change := range atOnce {
		f := signedIn(t)
		var names, fresh []string
		holds := func(kind string, n int) {
			v := &fakeazure.Version{ID: versionA, Value: "v", Managed: kind == "tls"}
			names = append(names, long(kind, n))
			f.vaults[0].Secrets = append(f.vaults[0].Secrets, &fakeazure.Object{Name: long(kind, n), Versions: []*fakeazure.Version{v}})
		}
		f.azure.Change(func() {
			f.vaults[0].Secrets = nil
			for n := range 50 {
				holds("fresh", n)
				fresh = append(fresh, long("fresh", n))
			}
			for n := range 40 {
				holds("tls", n)
			}
		})
		for range 5000 { // what the window makes up costs nothing
			names = append(names, long("made-up", 0), long("fresh", 0))
		}
		got, err := change.do(f, t.Context(), names)
		if err != nil || !slices.Equal(got.Done, fresh) || len(got.Managed) != 40 || !slices.Equal(got.Missing, []string{long("made-up", 0)}) {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		q := f.questions[0]
		for _, part := range []string{" 50 secrets?", ": " + strings.Join(fresh, ", ") + ".\n", "\nLeft out, because they belong to a certificate: 40 (" + long("tls", 0) + ", " + long("tls", 1) + ", " + long("tls", 2) + " and 37 more)."} {
			if !strings.Contains(q.Title+q.Text, part) {
				t.Errorf("%s: the question does not say %q", name, part)
			}
		}
		if strings.Contains(q.Text, "made-up") || strings.Contains(q.Text, long("tls", 3)) {
			t.Errorf("%s: asked %q in %d letters: %s", name, q.Title, len(q.Text), q.Text)
		}

		// One more is too many, whatever else the window sends with it.
		f = signedIn(t)
		f.azure.Change(func() {
			f.vaults[0].Secrets = nil
			for n := range 51 {
				holds("fresh", n)
			}
			holds("tls", 0)
		})
		got, err = change.do(f, t.Context(), names)
		if got != nil || err == nil || reason(err) != azure.Other || !strings.Contains(err.Error(), " at most 50 secrets at a time, so that its question can name each of them") {
			t.Errorf("%s, 51 of them: got %+v, %v", name, got, err)
		}
		if len(f.questions) != 0 || len(f.changes()) != 0 || slices.ContainsFunc(f.asksFor("payments-prod"), func(r string) bool { return r != "GET payments-prod /secrets" }) {
			t.Errorf("%s, 51 of them: asked %+v, and Azure for %q", name, f.questions, f.asksFor("payments-prod"))
		}

		// Two sets of 14 secrets that differ in the last one are not the same question.
		f.answer = func(Question) bool { return false }
		for _, last := range []int{13, 14} {
			if got, err := change.do(f, t.Context(), append(slices.Clone(fresh[:13]), long("fresh", last))); got != nil || err != nil {
				t.Errorf("%s, 14 of them: got %+v, %v after a no", name, got, err)
			}
		}
		if len(f.questions) != 2 || f.questions[0] == f.questions[1] || !strings.Contains(f.questions[1].Text, long("fresh", 14)) || strings.Contains(f.questions[0].Text, long("fresh", 14)) {
			t.Errorf("%s, 14 of them: asked %+v", name, f.questions)
		}
	}
}

// Azure says yes to a deletion before it is done, and its lists show the
// secret until then. Twenty secrets that each wait for that would take twenty
// times as long, so Strongroom waits once, for all of them.
func TestSeveralDeletionsWaitOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		f.azure.Change(func() { f.azure.Settling = 10 * time.Second })
		var names []string
		for i := range 20 {
			names = append(names, fmt.Sprintf("api-key-%02d", i))
		}
		from := time.Now()
		got, err := f.DeleteSecrets(t.Context(), "payments-prod", names)
		if err != nil || !slices.Equal(got.Done, names) {
			t.Fatalf("got %+v, %v", got, err)
		}
		if took := time.Since(from); took < 10*time.Second || took > 15*time.Second {
			t.Errorf("it took %v", took)
		}
		if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 || page.Items[0].Name != "api-key-20" {
			t.Errorf("the vault has %+v, %v", page, err)
		}
	})
}

// That wait is for a run that has ended well, and for somebody who still
// wants it. After trouble the window is to hear of it at once. A stop ends the
// wait as it ends the run, and nobody waits for a vault that they have left,
// nor for a window that has given up. What was done is told in each case.
func TestSeveralDeletionsWaitOnlyWhileItIsWanted(t *testing.T) {
	names := []string{"api-key-00", "api-key-01", "api-key-02"}
	const refusal = `{"error":{"code":"Forbidden","message":"not this one","innererror":{"code":"ForbiddenByRbac"}}}`
	for what, tt := range map[string]struct {
		// on runs for each change that is sent, and may answer it. later runs
		// three seconds into the wait.
		on    func(*fixture, http.ResponseWriter, *http.Request) bool
		later func(*fixture)
		want  Changed
		sent  int
		took  time.Duration // at most
	}{
		// All of them were tried by then, also the one that was left as it is.
		"wanted": {func(f *fixture, _ http.ResponseWriter, r *http.Request) bool {
			if strings.HasPrefix(r.URL.Path, "/secrets/api-key-00") {
				f.vaults[0].Secrets[1].Versions[1].Managed = true // the fake is locked while it asks
			}
			return false
		}, nil, Changed{Done: []string{"api-key-00", "api-key-02"}, Managed: names[1:2]}, 2, 2 * time.Minute},
		"stopped on the way": {func(f *fixture, _ http.ResponseWriter, r *http.Request) bool {
			if strings.HasPrefix(r.URL.Path, "/secrets/api-key-01") {
				f.StopCreating()
			}
			return false
		}, nil, Changed{Done: names[:2], Rest: names[2:]}, 2, 0},
		"trouble": {func(_ *fixture, w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/secrets/api-key-01") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(refusal))
			return true
		}, nil, Changed{Done: names[:1], Failed: "api-key-01", Rest: names[2:]}, 2, 0},
		"stopped":           {nil, func(f *fixture) { f.StopCreating() }, Changed{Done: names}, 3, 4 * time.Second},
		"signed out":        {nil, func(f *fixture) { f.SignOut(t.Context()) }, Changed{Done: names}, 3, 4 * time.Second},
		"in another tenant": {nil, func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, Changed{Done: names}, 3, 4 * time.Second},
		"given up":          {nil, func(f *fixture) { f.giveUp() }, Changed{Done: names}, 3, 4 * time.Second},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := signedIn(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f.giveUp = cancel
				f.azure.Change(func() { f.azure.Settling = time.Hour })
				var during []Progress
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if strings.HasPrefix(r.URL.Path, "/deletedsecrets/") {
						during = append(during, f.Creating())
					}
					return tt.on != nil && changing(r) && tt.on(f, w, r)
				}
				if tt.later != nil {
					go func() {
						time.Sleep(3 * time.Second)
						tt.later(f)
					}()
				}
				from := time.Now()
				got, err := f.DeleteSecrets(ctx, "payments-prod", names)
				took := time.Since(from)
				if err != nil || got == nil || (got.Problem == nil) != (tt.want.Failed == "") {
					t.Fatalf("got %+v, %v", got, err)
				}
				if tt.want.Problem = got.Problem; !reflect.DeepEqual(got, &tt.want) || len(f.changes()) != tt.sent {
					t.Errorf("got %+v, want %+v; sent %q", got, tt.want, f.changes())
				}
				// Somebody who waits to the end waits as long as for one deletion.
				if took > tt.took || (tt.took == 0) != (len(during) == 0) || tt.took > time.Minute && took < 30*time.Second {
					t.Errorf("it took %v and looked %d times at what is deleted", took, len(during))
				}
				if slices.ContainsFunc(during, func(far Progress) bool { return far != Progress{3, 3} }) {
					t.Errorf("meanwhile it said %+v", during)
				}
			})
		})
	}
}
