package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/policy"
)

// source reads a file of this repository as text with plain line ends. On
// Windows git checks the files out with the line ends of Windows.
func source(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.FromSlash(name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(src), "\r\n", "\n")
}

// Strongroom keeps to the rules of the computer that it runs on. No test
// starts the real backend, which opens the user's own settings, so this one
// reads how it opens them.
func TestTheAppReadsTheRulesOfItsComputer(t *testing.T) {
	if !strings.Contains(source(t, "backend.go"), `store.OpenUnder(filepath.Join(dir, "Strongroom", "settings.json"), policy.Read())`) {
		t.Error("the settings are not opened under the rules that policy.Read finds")
	}
}

// Whom Strongroom believes about the rules is one line for each system: the
// computer's part of the registry and not the user's, a file in /etc that is
// root's, and the preferences of this app. No test can put rules there, so
// this one reads those lines.
func TestWhereTheRulesComeFrom(t *testing.T) {
	for file, lines := range map[string][]string{
		"policy_windows.go": {"func Read() Rules { return fromKey(registry.LOCAL_MACHINE, `SOFTWARE\\Policies\\Strongroom`) }"},
		"policy_linux.go":   {`func Read() Rules { return fromFile("/etc/strongroom/policy.json", 0) }`},
		"policy_darwin.go":  {`const bundle = "io.github.istvancsvarga.strongroom"`, `func Read() Rules { return fromPreferences(bundle) }`},
	} {
		src := source(t, "internal/policy/"+file)
		for _, line := range lines {
			if !strings.Contains(src, "\n"+line+"\n") {
				t.Errorf("%s does not have the line %q", file, line)
			}
		}
	}
}

// For a time of the rules that it did not understand, Go takes the shortest
// that the settings offer. The page has that number, and so does the page for
// administrators. Nothing else holds the three together.
func TestTheStrictestTimeIsTheShortestOffered(t *testing.T) {
	for file, line := range map[string]string{
		"frontend/src/SettingsDialog.tsx": fmt.Sprintf("\nconst times = [%d, ", policy.Shortest),
		"docs/ADMINISTRATORS.md":          fmt.Sprintf("\n| `ClipboardSeconds` | %d seconds, the shortest time that the settings offer |", policy.Shortest),
	} {
		if !strings.Contains(source(t, file), line) {
			t.Errorf("%s does not have %q", file, line)
		}
	}
}

// The tests of the page lay nothing out, so they only see which class a line
// of the settings has. This reads what the two classes for an organization's
// rules tell the browser: both lines are as wide as the dialog, a sentence
// about a rule gets two lines of one length and never one word alone, and
// the ID of an app does not break.
func TestTheSettingsGiveRulesTheirLines(t *testing.T) {
	css := source(t, "frontend/src/style.css")
	for class, wants := range map[string][]string{
		".settings dd.hint":  {"grid-column: 1 / -1;", "text-align: right;", "text-wrap: balance;"},
		".settings dd.whole": {"grid-column: 1 / -1;", "white-space: nowrap;"},
		".welcome .whole":    {"white-space: nowrap;"},
	} {
		_, rule, _ := strings.Cut(css, "\n"+class+" {\n")
		rule, _, _ = strings.Cut(rule, "}")
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s has no %q", class, want)
			}
		}
	}
}
