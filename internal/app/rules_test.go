package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/policy"
	"github.com/IstvanCsVarga/strongroom/internal/store"
)

// ruled makes an app on a computer whose organization has set rules, with
// what the user has saved before.
func ruled(t *testing.T, saved string, rules policy.Rules) *fixture {
	t.Helper()
	f := start(t, saved)
	st, err := store.OpenUnder(f.settings, rules)
	if err != nil {
		t.Fatal(err)
	}
	f.o.Store = st
	return f
}

const (
	ownID = "11111111-2222-3333-4444-555555555555" // an app that the user has set
	orgID = "abcdef01-2345-6789-abcd-ef0123456789" // the one of the organization
)

var (
	named  = policy.Rules{App: true, AppID: orgID, AppTenant: string(other)}
	asOwn  = `"appId":"` + ownID + `","appTenant":"` + string(home) + `"`
	theApp = auth.App{ID: orgID, Tenant: other}
)

// "Everybody here has to use our app ID." The browser signs in as the app of
// the rules, whatever the user has set, and the window cannot change that.
func TestTheOrganizationsApp(t *testing.T) {
	for _, saved := range []string{`{"signIn":"none"}`, `{"signIn":"none",` + asOwn + `}`} {
		f := ruled(t, saved, named)
		f.login.account = json.RawMessage(`{"homeAccountId":"ada","clientId":"` + strings.ToUpper(orgID) + `"}`)
		if v := f.Settings(); v.AppID != orgID || v.AppTenant != string(other) {
			t.Errorf("%s: the window shows %q in %q", saved, v.AppID, v.AppTenant)
		}
		if s, err := f.SignIn(t.Context(), ""); err != nil || !s.SignedIn || f.login.app != theApp {
			t.Errorf("%s: signed in as %+v: %+v, %v", saved, f.login.app, s, err)
		}
		// The next start picks that up, as the same app.
		again := ruled(t, f.saved(t), named)
		s := again.Start(t.Context())
		if calls := again.login.calls; !s.SignedIn || s.Problem != nil || again.login.app != theApp || len(calls) != 1 || !strings.HasPrefix(calls[0], "resume ") {
			t.Errorf("%s: the next start did %q as %+v: %+v", saved, calls, again.login.app, s)
		}
	}
}

func TestSetAppUnderARule(t *testing.T) {
	saved := `{"signIn":"none",` + asOwn + `}`
	f := ruled(t, saved, named)
	for _, to := range [][2]string{{"", ""}, {ownID, string(home)}, {orgID, string(other)}, {"strongroom", ""}} {
		ok, err := f.SetApp(t.Context(), to[0], to[1])
		if ok || err == nil || !strings.Contains(problem(t, err).Message, "organization") {
			t.Errorf("%q: got %v, %v", to, ok, err)
		}
	}
	if len(f.questions) > 0 || len(f.login.calls) > 0 {
		t.Errorf("asked %+v and did %q for what cannot be", f.questions, f.login.calls)
	}
	if v := f.Settings(); v.AppID != orgID {
		t.Errorf("the window shows %q", v.AppID)
	}
	// What the user had set is still in the file, for when the rule goes.
	if got := start(t, f.saved(t)).Settings(); got.AppID != ownID {
		t.Errorf("without the rule: %q, want %q", got.AppID, ownID)
	}
}

// What is stored for a sign-in belongs to the app that it was made as. If that
// is not the organization's, it is not used, and it does not stay either.
func TestASignInAsAnotherAppIsNotResumed(t *testing.T) {
	const cli = "04b07795-8ddb-461a-bbee-02f9e1bf7b46"
	for _, account := range []string{`{"homeAccountId":"grace","clientId":"` + cli + `"}`, `{"homeAccountId":"grace","clientId":"` + ownID + `"}`, `{"homeAccountId":"grace"}`} {
		f := ruled(t, `{"signIn":"browser","account":`+account+`,"tenantId":"`+string(home)+`"}`, named)
		s := f.Start(t.Context())
		if s.SignedIn || s.Problem == nil || !strings.Contains(s.Problem.Message, "organization") {
			t.Errorf("%s: got %+v", account, s)
		}
		if got := strings.Join(f.login.calls, "; "); got != "sign out" || strings.Contains(f.saved(t), "grace") || !strings.Contains(f.saved(t), `"signIn": "none"`) {
			t.Errorf("%s: did %q and kept %s", account, got, f.saved(t))
		}
		// Signing in again is as the organization's app.
		if s, err := f.SignIn(t.Context(), ""); err != nil || !s.SignedIn || f.login.app != theApp {
			t.Errorf("%s: signed in as %+v: %+v, %v", account, f.login.app, s, err)
		}
	}

	// Without a rule, nothing is looked at: that is as it was.
	f := start(t, `{"signIn":"browser","account":{"homeAccountId":"grace","clientId":"`+cli+`"},`+asOwn+`}`)
	if s := f.Start(t.Context()); !s.SignedIn || f.login.app != (auth.App{ID: ownID, Tenant: home}) {
		t.Errorf("without a rule: %+v as %+v", s, f.login.app)
	}
	// The session of the Azure CLI uses no app.
	f = ruled(t, `{"signIn":"cli"}`, named)
	if s := f.Start(t.Context()); !s.SignedIn || s.Method != auth.MethodCLI || strings.Join(f.login.calls, "; ") != "cli " {
		t.Errorf("with az: %+v after %q", s, f.login.calls)
	}
	// Where no sign-in is kept, there is none of another app. Whether there is
	// one to go on with is for the sign-in to say, as without a rule.
	f = ruled(t, `{"signIn":"browser"}`, named)
	f.Start(t.Context())
	if calls := f.login.calls; len(calls) != 1 || !strings.HasPrefix(calls[0], "resume ") || f.login.app != theApp {
		t.Errorf("with nothing stored: did %q as %+v", calls, f.login.app)
	}
}

// Rules that name an app which cannot be used do not mean the Azure CLI's app:
// that would be more than the organization allows. So nobody signs in with the
// browser, and whoever uses az goes on.
func TestAnAppOfTheOrganizationThatCannotBeUsed(t *testing.T) {
	for _, rules := range []policy.Rules{
		{App: true}, // as package policy has it
		{App: true, AppID: "strongroom", AppTenant: string(other)}, {App: true, AppID: orgID}, {App: true, AppTenant: string(other)}, {App: true, AppID: orgID, AppTenant: "contoso.com"},
	} {
		f := ruled(t, `{"signIn":"none",`+asOwn+`}`, rules)
		s, err := f.SignIn(t.Context(), "")
		if s.SignedIn || err == nil || !strings.Contains(problem(t, err).Message, "organization") || len(f.login.calls) > 0 {
			t.Errorf("%+v: got %+v, %v after %q", rules, s, err, f.login.calls)
		}
		if v := f.Settings(); v.AppID != "" || v.AppTenant != "" {
			t.Errorf("%+v: the window shows %q in %q", rules, v.AppID, v.AppTenant)
		}
		if s, err := f.UseCLI(t.Context()); err != nil || !s.SignedIn || s.Method != auth.MethodCLI {
			t.Errorf("%+v: with az: %+v, %v", rules, s, err)
		}

		f = ruled(t, `{"signIn":"browser","account":{"homeAccountId":"grace","clientId":"`+ownID+`"},`+asOwn+`}`, rules)
		start := f.Start(t.Context())
		if start.SignedIn || start.Problem == nil || !strings.Contains(start.Problem.Message, "organization") {
			t.Errorf("%+v: a start got %+v", rules, start)
		}
		if got := strings.Join(f.login.calls, "; "); got != "sign out" || strings.Contains(f.saved(t), "grace") {
			t.Errorf("%+v: a start did %q and kept %s", rules, got, f.saved(t))
		}
	}
}

// "Get updates from us." Where the rules switch updates off, nobody asks GitHub
// for anything, whatever the user has chosen and whatever the window calls.
func TestNoUpdatesUnderARule(t *testing.T) {
	for _, own := range store.Updates {
		p := &page{latest: "2.1.0"}
		f := ruled(t, `{"updates":"`+own+`"}`, policy.Rules{Updates: policy.Off})
		f.o.Updates = p
		if u := f.Update(t.Context()); u != (Update{}) {
			t.Errorf("the user wants %q: told %+v", own, u)
		}
		if u := f.LookForUpdate(t.Context()); u != (Update{}) {
			t.Errorf("the user wants %q: a look now told %+v", own, u)
		}
		if err := f.InstallUpdate(t.Context()); err == nil {
			t.Errorf("the user wants %q: installed something", own)
		}
		if err := f.ShowUpdate(); err == nil || len(f.opened) > 0 {
			t.Errorf("the user wants %q: showed %q, %v", own, f.opened, err)
		}
		for _, to := range []string{store.InstallUpdates, store.TellUpdates} {
			if err := f.SetUpdates(to); err == nil || !strings.Contains(problem(t, err).Message, "organization") {
				t.Errorf("the user wants %q: set to %q: %v", own, to, err)
			}
		}
		if p.asked != 0 || len(p.prepared) != 0 || p.ready != "" {
			t.Errorf("the user wants %q: asked GitHub %d times, and got %q ready", own, p.asked, p.prepared)
		}
		if v := f.Settings(); v.Updates != store.NoUpdates || v.CanInstall {
			t.Errorf("the user wants %q: the window shows %q, and that it can install: %t", own, v.Updates, v.CanInstall)
		}
		// What the user had chosen is still theirs, for when the rule goes.
		if got := start(t, f.saved(t)).Settings().Updates; got != own {
			t.Errorf("without the rule: %q, want %q", got, own)
		}
		if err := f.SetUpdates(store.NoUpdates); err != nil {
			t.Errorf("the user wants %q: cannot choose what the rule says: %v", own, err)
		}
	}
}

// Where the rules let Strongroom tell, it tells, and installs nothing: not by
// itself, and not for a window that asks. The user can still switch it off.
func TestUpdatesAreOnlyToldUnderARule(t *testing.T) {
	p := &page{latest: "2.1.0"}
	f := ruled(t, `{"updates":"install"}`, policy.Rules{Updates: policy.Tell})
	f.o.Updates = p
	f.o.Quit = func() { f.quits++ }
	told := Update{Version: "2.1.0"}
	if u := f.Update(t.Context()); u != told {
		t.Errorf("told %+v", u)
	}
	if v := f.Settings(); v.Updates != store.TellUpdates || v.CanInstall {
		t.Errorf("the window shows %q, and that it can install: %t", v.Updates, v.CanInstall)
	}
	if err := f.InstallUpdate(t.Context()); err == nil {
		t.Error("installed for a window that asked")
	}
	if err := f.SetUpdates(store.InstallUpdates); err == nil || !strings.Contains(problem(t, err).Message, "organization") {
		t.Errorf("set to install: %v", err)
	}
	if u := f.LookForUpdate(t.Context()); u != told {
		t.Errorf("a look now told %+v", u)
	}
	if err := f.Restart(); err == nil || f.quits > 0 {
		t.Errorf("quit to install: %v", err)
	}
	if len(p.prepared) != 0 || p.ready != "" || p.asked != 2 {
		t.Errorf("got %q ready after asking GitHub %d times", p.prepared, p.asked)
	}
	if got := start(t, f.saved(t)).Settings().Updates; got != store.InstallUpdates {
		t.Errorf("without the rule: %q", got)
	}

	if err := f.SetUpdates(store.NoUpdates); err != nil {
		t.Fatal(err)
	}
	if u := f.Update(t.Context()); u != (Update{}) || p.asked != 2 || f.Settings().Updates != store.NoUpdates {
		t.Errorf("switched off: told %+v after asking GitHub %d times", u, p.asked)
	}
	if err := f.SetUpdates(store.TellUpdates); err != nil || f.Settings().Updates != store.TellUpdates {
		t.Errorf("switched on again: %v", err)
	}

	// A rule does not switch on what the user has switched off.
	p = &page{latest: "2.1.0"}
	f = ruled(t, `{"updates":"off"}`, policy.Rules{Updates: policy.Tell})
	f.o.Updates = p
	if u := f.Update(t.Context()); u != (Update{}) || p.asked != 0 {
		t.Errorf("the user wants none: told %+v after asking GitHub %d times", u, p.asked)
	}
}
