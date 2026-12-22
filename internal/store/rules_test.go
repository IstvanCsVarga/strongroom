package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/policy"
)

// under opens what the user has saved on a computer with these rules.
func under(t *testing.T, saved string, rules policy.Rules) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenUnder(path, rules)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A rule never switches on what the user has switched off, and never makes a
// time longer. So what counts is never more than the user has chosen, and
// never more than the rule allows.
func TestRulesOnlyTakeAway(t *testing.T) {
	much := func(updates string) int {
		return slices.Index([]string{NoUpdates, TellUpdates, InstallUpdates}, updates)
	}
	for _, own := range Updates {
		for rule, want := range map[string]string{"": own, policy.Tell: map[string]string{InstallUpdates: TellUpdates, TellUpdates: TellUpdates, NoUpdates: NoUpdates}[own], policy.Off: NoUpdates} {
			s := under(t, fmt.Sprintf(`{"updates":%q}`, own), policy.Rules{Updates: rule})
			got := s.Get().Updates
			if got != want || much(got) > much(own) {
				t.Errorf("the user wants %q and the rule is %q: got %q, want %q", own, rule, got, want)
			}
			if s.Allows(own) != (want == own) {
				t.Errorf("the rule %q allows %q: %t", rule, own, s.Allows(own))
			}
		}
	}
	// A rule that says something else was not understood by whoever made it.
	if got := under(t, `{"updates":"install"}`, policy.Rules{Updates: "maybe"}).Get().Updates; got != NoUpdates {
		t.Errorf("a rule that says nothing: got %q", got)
	}

	for _, tt := range []struct{ own, most, want int }{
		{30, 0, 30}, {0, 0, 0}, // no rule
		{20, 60, 20}, {60, 60, 60}, {61, 60, 60}, {3600, 60, 60},
		{0, 60, 60},                     // never is longer than every time
		{30, 7200, 30}, {0, 7200, 7200}, // a rule can allow more than the settings offer
		// One second is a rule as well.
		{30, 1, 1}, {0, 1, 1}, {1, 1, 1},
	} {
		got := under(t, fmt.Sprintf(`{"clipboardSeconds":%d}`, tt.own), policy.Rules{ClipboardSeconds: tt.most}).Get().ClipboardSeconds
		if got != tt.want || tt.most > 0 && (got == 0 || got > tt.most) || tt.own > 0 && got > tt.own {
			t.Errorf("the user wants %d seconds and the rule allows %d: got %d, want %d", tt.own, tt.most, got, tt.want)
		}
	}
}

// The organization's app takes the place of the user's, also of the Azure
// CLI. One that cannot be used leaves none.
func TestTheAppOfTheRulesCounts(t *testing.T) {
	const own, theirs, tenant = "11111111-2222-3333-4444-555555555555", "abcdef01-2345-6789-abcd-ef0123456789", "22222222-2222-2222-2222-222222222222"
	rules := policy.Rules{App: true, AppID: theirs, AppTenant: tenant}
	for _, saved := range []string{`{}`, `{"appId":"` + own + `","appTenant":"` + own + `"}`} {
		if got := under(t, saved, rules).Get(); got.AppID != theirs || got.AppTenant != tenant {
			t.Errorf("%s: signs in as %q in %q", saved, got.AppID, got.AppTenant)
		}
		if got := under(t, saved, policy.Rules{App: true}).Get(); got.AppID != "" || got.AppTenant != "" {
			t.Errorf("%s under an app that cannot be used: signs in as %q in %q", saved, got.AppID, got.AppTenant)
		}
	}
}

// What the user has chosen stays in the file, for when the rule goes. And the
// rules are in no file of Strongroom's: they are read again at every start.
func TestRulesAreNotSaved(t *testing.T) {
	const own = "11111111-2222-3333-4444-555555555555"
	rules := policy.Rules{App: true, AppID: "abcdef01-2345-6789-abcd-ef0123456789", AppTenant: own, Updates: policy.Off, ClipboardSeconds: 10, NoFiles: true, Unclear: "a sentence"}
	s := under(t, `{"appId":"`+own+`","appTenant":"`+own+`","updates":"install","clipboardSeconds":0}`, rules)
	if s.Rules() != rules {
		t.Errorf("got the rules %+v", s.Rules())
	}
	if err := s.Update(func(v *Settings) {
		if v.AppID != own || v.Updates != InstallUpdates || v.ClipboardSeconds != 0 {
			t.Errorf("a change starts from %+v, which is not what the user has chosen", v)
		}
		v.Theme = "dark"
	}); err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got.Theme != "dark" || got.Updates != NoUpdates || got.ClipboardSeconds != 10 || got.AppID != rules.AppID {
		t.Errorf("after a change: got %+v", got)
	}
	again, err := Open(s.path)
	if got := again.Get(); err != nil || got.Theme != "dark" || got.AppID != own || got.AppTenant != own || got.Updates != InstallUpdates || got.ClipboardSeconds != 0 {
		t.Errorf("without the rules: got %+v, %v", got, err)
	}
	if b, _ := os.ReadFile(s.path); strings.Contains(string(b), rules.AppID) || strings.Contains(string(b), "a sentence") {
		t.Errorf("the file has the rules: %s", b)
	}
	if again.Rules() != (policy.Rules{}) {
		t.Errorf("a computer without rules has %+v", again.Rules())
	}
}
