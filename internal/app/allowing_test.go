package app

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

const robot = "cccccccc-0000-0000-0000-000000000003"

// refusing makes payments-dev, which uses access policies, a vault that only
// lets in who its policies name. It has these to start with.
func (f *fixture) refusing(policies ...*fakeazure.Policy) *fakeazure.Vault {
	dev := f.vaults[1]
	f.azure.Change(func() {
		dev.Refuse, dev.Policies = fakeazure.NoPolicy, policies
		dev.Secrets = []*fakeazure.Object{{Name: "a", Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}}
	})
	return dev
}

func ticks(wants ...azure.Want) []azure.Want { return wants }

// opens is what the question adds where the entry will allow reading secrets.
const opens = "Reading secrets also opens the private key of each certificate that can be exported, because Key Vault keeps it as a secret.\n"

// The question says all that the policy will allow, kind by kind, and for
// whom. After each level it has the permissions that the level stands for, as
// Azure calls them and as the portal will show them. Somebody who has a policy
// also reads what of it is new. Words that Azure has for what Strongroom has no
// tick for come in quotes.
func TestAllowMeSaysWhatThePolicyAllows(t *testing.T) {
	f := signedIn(t)
	others := []*fakeazure.Policy{{ObjectID: robot, Permissions: map[string][]string{"secrets": {"all"}}}}
	dev := f.refusing(others...)
	if _, err := f.Items(t.Context(), "payments-dev", azure.Secret, ""); reason(err) != azure.NoPolicy {
		t.Fatalf("got %v", err)
	}

	got, err := f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Key, Level: azure.Read}, azure.Want{Kind: azure.Secret, Level: azure.Write}, azure.Want{Kind: azure.Secret, Level: azure.Read}))
	want := &PolicyChange{Changed: true, Message: "Your access policy on payments-dev is changed. The vault can take a few seconds until it goes by that."}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	first := Question{
		Title: "Give yourself an access policy on payments-dev?",
		Text: "ada@contoso.com gets an access policy on this vault. It allows:\n" +
			"Secrets: read (get, list), write (set).\nKeys: read (get, list).\n" + opens +
			"Whoever manages the vault can see the policy, and can change or remove it.",
		Action: "Add policy",
	}
	if len(f.questions) != 1 || f.questions[0] != first {
		t.Errorf("asked %+v", f.questions)
	}
	if _, err := f.Items(t.Context(), "payments-dev", azure.Secret, ""); err != nil {
		t.Errorf("the vault still says %v", err)
	}

	// Somebody else has given the user more meanwhile.
	f.azure.Change(func() {
		mine := dev.Policies[1].Permissions
		mine["secrets"], mine["storage"] = append(mine["secrets"], "Purge", "backup"), []string{"get"}
	})
	got, err = f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Certificate, Level: azure.Read}, azure.Want{Kind: azure.Secret, Level: azure.Delete}, azure.Want{Kind: azure.Secret, Level: azure.Read}))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	second := Question{
		Title: "Add to your access policy on payments-dev?",
		Text: "ada@contoso.com has an access policy on this vault. After the change it allows:\n" +
			"Secrets: read (get, list), write (set), delete (delete, recover), and what Azure calls \"Purge\", \"backup\".\n" +
			"Keys: read (get, list).\nCertificates: read (get, list).\nStorage accounts: what Azure calls \"get\".\n" +
			"New in it:\nSecrets: delete (delete, recover).\nCertificates: read (get, list).\n" + opens +
			"Whoever manages the vault can see the policy, and can change or remove it.",
		Action: "Change policy",
	}
	if len(f.questions) != 2 || f.questions[1] != second {
		t.Errorf("asked %+v", f.questions[1:])
	}
	// The others are as they were, and only the user's entry was sent, twice.
	if len(dev.Policies) != 2 || !reflect.DeepEqual(dev.Policies[0], others[0]) || len(f.changes()) != 1 || !strings.HasSuffix(f.changes()[0], "/vaults/payments-dev/accessPolicies/add") {
		now, _ := json.Marshal(dev.Policies)
		t.Errorf("now %s after %v", now, f.changes())
	}

	// Who has it all is asked nothing, and Azure neither.
	sent := len(f.azure.Requests())
	got, err = f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Secret, Level: azure.Read}, azure.Want{Kind: azure.Key, Level: azure.Read}))
	already := &PolicyChange{Message: "Your access policy on payments-dev allows all of that already. Nothing was changed."}
	if err != nil || !reflect.DeepEqual(got, already) || len(f.questions) != 2 {
		t.Errorf("got %+v, %v after asking %+v", got, err, f.questions[2:])
	}
	if now := f.azure.Requests()[sent:]; slices.ContainsFunc(now, func(r string) bool { return !strings.HasPrefix(r, "GET ") }) {
		t.Errorf("sent %v", now)
	}
}

// What the entry had is not called new. An entry that may delete secrets and
// not bring them back gets the rest of that level from a tick for deleting,
// and the question names that rest in Azure's word for it.
func TestAllowMeCallsNewOnlyWhatIsNew(t *testing.T) {
	f := signedIn(t)
	dev := f.refusing(&fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"secrets": {"get", "list", "delete"}}})
	got, err := f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Secret, Level: azure.Delete}))
	if err != nil || got == nil || !got.Changed {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := "ada@contoso.com has an access policy on this vault. After the change it allows:\n" +
		"Secrets: read (get, list), delete (delete, recover).\n" +
		"New in it:\nSecrets: what Azure calls \"recover\".\n" + opens +
		"Whoever manages the vault can see the policy, and can change or remove it."
	if len(f.questions) != 1 || f.questions[0].Text != want {
		t.Errorf("asked %+v", f.questions)
	}
	if now := dev.Policies[0].Permissions["secrets"]; !slices.Equal(now, []string{"get", "list", "delete", "recover"}) {
		t.Errorf("now %v", now)
	}
}

// Azure has a word for everything, "all". Who has it is asked about nothing
// that a tick could add. Nobody knows whether it is for purging as well, so
// the question says it in Azure's word and not as the levels that it may be.
func TestAllowMeSaysAllInAzuresWord(t *testing.T) {
	f := signedIn(t)
	f.refusing(&fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"secrets": {"All"}, "keys": {"get", "list", "all"}}})
	got, err := f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Certificate, Level: azure.Read}, azure.Want{Kind: azure.Secret, Level: azure.Write}))
	if err != nil || got == nil || !got.Changed {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := "ada@contoso.com has an access policy on this vault. After the change it allows:\n" +
		"Secrets: what Azure calls \"All\".\nKeys: read (get, list), and what Azure calls \"all\".\nCertificates: read (get, list).\n" +
		"New in it:\nCertificates: read (get, list).\n" + opens +
		"Whoever manages the vault can see the policy, and can change or remove it."
	if len(f.questions) != 1 || f.questions[0].Text != want {
		t.Errorf("asked %+v", f.questions)
	}
}

// Key Vault keeps the private key of a certificate as a secret. Whoever may get
// secrets may get that key, if the certificate lets it be exported. The
// question says so wherever the entry will allow getting secrets, by a tick or
// by what it has, and nowhere else.
func TestAllowMeSaysThatReadingSecretsOpensPrivateKeys(t *testing.T) {
	keys := ticks(azure.Want{Kind: azure.Key, Level: azure.Read})
	for name, tt := range map[string]struct {
		has   []string // what the user's entry has for secrets, if there is one
		wants []azure.Want
		says  bool
	}{
		"a tick for reading secrets":        {nil, ticks(azure.Want{Kind: azure.Secret, Level: azure.Read}), true},
		"a tick for reading keys":           {nil, keys, false},
		"a tick for reading certificates":   {nil, ticks(azure.Want{Kind: azure.Certificate, Level: azure.Read}), false},
		"an entry that gets secrets":        {[]string{"Get"}, keys, true},
		"an entry with all for secrets":     {[]string{"All"}, keys, true},
		"an entry that only lists secrets":  {[]string{"list"}, keys, false},
		"an entry that only purges secrets": {[]string{"purge"}, keys, false},
	} {
		f := signedIn(t)
		if tt.has == nil {
			f.refusing()
		} else {
			f.refusing(&fakeazure.Policy{ObjectID: fakeazure.ObjectID, Permissions: map[string][]string{"secrets": tt.has}})
		}
		if got, err := f.AllowMe(t.Context(), "payments-dev", tt.wants); err != nil || got == nil || !got.Changed || len(f.questions) != 1 {
			t.Fatalf("%s: got %+v, %v after asking %+v", name, got, err, f.questions)
		}
		if text := f.questions[0].Text; strings.Contains(text, "\n"+opens) != tt.says || strings.Contains(text, "private key") != tt.says {
			t.Errorf("%s: asked %q", name, text)
		}
	}
}

// The window sends ticks, and Go looks itself whether the vault is one that a
// policy helps with. So the window cannot have Azure's words sent, nor a policy
// written where roles decide.
func TestAllowMeChecksWhatTheWindowSends(t *testing.T) {
	f := signedIn(t)
	dev := f.refusing()
	for name, wants := range map[string][]azure.Want{
		"nothing":             nil,
		"an empty list":       {},
		"Azure's own word":    {{Kind: azure.Secret, Level: "purge"}},
		"everything":          {{Kind: azure.Secret, Level: "all"}},
		"a kind of its own":   {{Kind: "storage", Level: azure.Read}},
		"one that is no tick": {{Kind: azure.Secret, Level: azure.Read}, {Kind: azure.Key, Level: "sign"}},
	} {
		got, err := f.AllowMe(t.Context(), "payments-dev", wants)
		if got != nil || reason(err) != azure.Other {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
	// Strongroom lists what a vault has before it changes anything in it, so
	// writing and deleting need reading. Go says what to tick, and adds nothing
	// that was not ticked.
	for kinds, wants := range map[string][]azure.Want{
		"secrets":      {{Kind: azure.Secret, Level: azure.Write}},
		"keys":         {{Kind: azure.Secret, Level: azure.Read}, {Kind: azure.Secret, Level: azure.Delete}, {Kind: azure.Key, Level: azure.Delete}},
		"certificates": {{Kind: azure.Key, Level: azure.Read}, {Kind: azure.Certificate, Level: azure.Write}},
	} {
		got, err := f.AllowMe(t.Context(), "payments-dev", wants)
		says := "writing or deleting " + kinds + " is of no use here without reading them: Strongroom lists what a vault has before it creates, deletes or brings back anything. Tick reading for " + kinds + " as well"
		if got != nil || reason(err) != azure.Other || err.Error() != says {
			t.Errorf("%s: got %+v, %v", kinds, got, err)
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 || len(dev.Policies) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
	// payments-prod uses roles.
	got, err := f.AllowMe(t.Context(), "payments-prod", ticks(azure.Want{Kind: azure.Secret, Level: azure.Read}))
	if p := problem(t, err); got != nil || p.Reason != azure.NoRole || !strings.Contains(p.Message, `"Give yourself access"`) {
		t.Errorf("got %+v, %+v", got, p)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 || len(f.vaults[0].Policies) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// The account of the session is somebody in the session's tenant only. A vault
// that belongs to another tenant gets no access policy from it: nobody is
// asked, and nothing is sent.
func TestAllowMeNeedsAVaultOfTheSessionsTenant(t *testing.T) {
	f := signedIn(t)
	dev := f.refusing()
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.azure.Change(func() { dev.Tenant = string(other) })
	got, err := f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Secret, Level: azure.Read}))
	if p := problem(t, err); got != nil || p.Reason != azure.WrongTenant || !strings.Contains(p.Message, "payments-dev belongs to another tenant") {
		t.Errorf("got %+v, %+v", got, p)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 || len(dev.Policies) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// Azure's no comes through as what the user can do about it, and an answer
// that is not Azure's as a change that may have been made.
func TestAllowMeTellsWhatAzureSays(t *testing.T) {
	want := ticks(azure.Want{Kind: azure.Secret, Level: azure.Read})
	f := signedIn(t)
	dev := f.refusing()
	f.azure.Change(func() { dev.Manages = []string{fakeazure.PlainReader} })
	got, err := f.AllowMe(t.Context(), "payments-dev", want)
	if p := problem(t, err); got != nil || p.Reason != azure.NotAllowed || !strings.Contains(p.Message, "'Microsoft.KeyVault/vaults/accessPolicies/write'") {
		t.Errorf("got %+v, %+v", got, p)
	}
	if len(f.questions) != 1 || len(f.changes()) != 1 || len(dev.Policies) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}

	f = signedIn(t)
	dev = f.refusing()
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPut {
				return false
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>hunter2</html>"))
			return true
		}
	})
	got, err = f.AllowMe(t.Context(), "payments-dev", want)
	if p := problem(t, err); got != nil || p.Reason != azure.Unsure || !p.Intercepted || strings.Contains(p.Message, "hunter2") {
		t.Errorf("got %+v, %+v", got, p)
	}
	if len(f.changes()) != 1 {
		t.Errorf("sent %v", f.changes())
	}
}

// Whoever closes the window has given up what they asked for. After their yes
// and before the change has left, nothing is sent any more. Once it is out, it
// was sent all the same, and nobody knows what came of it.
func TestAllowMeWhileTheWindowGoes(t *testing.T) {
	want := ticks(azure.Want{Kind: azure.Secret, Level: azure.Read})
	f := start(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	let := make(chan struct{})
	close(let)
	f.o.HTTP = egress.New(slow{f.azure, "/vaults/payments-dev", func() {
		if len(f.questions) == 1 { // the look after the yes
			cancel()
		}
	}, let})
	f.Start(t.Context())
	dev := f.refusing()
	if got, err := f.AllowMe(ctx, "payments-dev", want); got != nil || err == nil {
		t.Errorf("before it left: got %+v, %v", got, err)
	}
	if len(f.questions) != 1 || len(f.changes()) != 0 || len(dev.Policies) != 0 {
		t.Errorf("before it left: sent %v after asking %+v, now %v", f.changes(), f.questions, dev.Policies)
	}

	f = start(t, "")
	ctx, cancel = context.WithCancel(t.Context())
	f.o.HTTP = egress.New(gone{f.azure, cancel})
	f.Start(t.Context())
	dev = f.refusing()
	if got, err := f.AllowMe(ctx, "payments-dev", want); got != nil || reason(err) != azure.Unsure {
		t.Errorf("while it is out: got %+v, %v", got, err)
	}
	if len(f.changes()) != 1 || len(dev.Policies) != 1 {
		t.Errorf("while it is out: sent %v, now %v", f.changes(), dev.Policies)
	}
}

// One access policy at a time. A second change would look at the entry as it
// was before the first one, so what one of them adds could be lost. While the
// first is on its way, a second one looks at nothing, asks nobody and sends
// nothing. It can go once the first has ended, whatever came of it.
func TestAllowMeOneAtATime(t *testing.T) {
	f := start(t, "")
	again := func(when string) {
		before := len(f.azure.Requests())
		for _, vault := range []string{"payments-dev", "payments-prod"} {
			got, err := f.AllowMe(t.Context(), vault, ticks(azure.Want{Kind: azure.Key, Level: azure.Read}))
			if got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "is being changed already") {
				t.Errorf("%s, %s: got %+v, %v", when, vault, got, err)
			}
		}
		if sent := f.azure.Requests()[before:]; len(sent) != 0 {
			t.Errorf("%s: asked Azure for %v", when, sent)
		}
	}
	var out atomic.Bool
	let := make(chan struct{})
	close(let)
	f.o.HTTP = egress.New(slow{f.azure, "/accessPolicies/add", func() {
		if out.CompareAndSwap(false, true) {
			again("while the change is out")
		}
	}, let})
	f.Start(t.Context())
	dev := f.refusing()
	f.answer = func(Question) bool {
		f.answer = nil
		again("while the question is open")
		return true
	}
	got, err := f.AllowMe(t.Context(), "payments-dev", ticks(azure.Want{Kind: azure.Secret, Level: azure.Read}))
	if err != nil || got == nil || !got.Changed {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(f.changes()) != 1 || len(f.questions) != 1 || !out.Load() || len(dev.Policies) != 1 || len(dev.Policies[0].Permissions["keys"]) != 0 {
		now, _ := json.Marshal(dev.Policies)
		t.Errorf("sent %v after asking %+v, now %s", f.changes(), f.questions, now)
	}

	// The next one can go once the first has ended: after Azure's yes, after the
	// user's no, and after Azure's no.
	keys := ticks(azure.Want{Kind: azure.Key, Level: azure.Read})
	f.answer = func(Question) bool { return false }
	if got, err := f.AllowMe(t.Context(), "payments-dev", keys); got != nil || err != nil || len(f.questions) != 2 {
		t.Errorf("after a yes: got %+v, %v after asking %+v", got, err, f.questions)
	}
	f.answer = nil
	f.azure.Change(func() { dev.Manages = []string{fakeazure.PlainReader} })
	if got, err := f.AllowMe(t.Context(), "payments-dev", keys); got != nil || reason(err) != azure.NotAllowed || len(f.questions) != 3 {
		t.Errorf("after a no of the user's: got %+v, %v after asking %+v", got, err, f.questions)
	}
	f.azure.Change(func() { dev.Manages = nil })
	if got, err := f.AllowMe(t.Context(), "payments-dev", keys); err != nil || got == nil || !got.Changed || len(dev.Policies[0].Permissions["keys"]) != 2 {
		t.Errorf("after a no of Azure's: got %+v, %v", got, err)
	}
}
