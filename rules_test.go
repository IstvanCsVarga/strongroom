package main

import (
	"os"
	"strings"
	"testing"
)

// Strongroom keeps to the rules of the computer that it runs on. No test
// starts the real backend, which opens the user's own settings, so this one
// reads how it opens them.
func TestTheAppReadsTheRulesOfItsComputer(t *testing.T) {
	src, err := os.ReadFile("backend.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `store.OpenUnder(filepath.Join(dir, "Strongroom", "settings.json"), policy.Read())`) {
		t.Error("the settings are not opened under the rules that policy.Read finds")
	}
}
