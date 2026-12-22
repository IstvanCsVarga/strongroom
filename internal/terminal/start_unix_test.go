//go:build !windows && !demo

package terminal

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Started with these variables, the test is the program that start runs. It
// opens nothing and ends by itself.
const (
	acting = "STRONGROOM_TEST_ACTS" // what it does
	saying = "STRONGROOM_TEST_SAYS" // what it writes about its failure
)

func TestMain(m *testing.M) {
	switch os.Getenv(acting) {
	case "":
		os.Exit(m.Run())
	case "fails":
		fmt.Fprint(os.Stderr, os.Getenv(saying))
		os.Exit(3)
	}
}

// itself is where the test's own program is.
func itself(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// A name without its folder would be looked for where Strongroom happens to
// be. Nothing is started by such a name.
func TestOnlyAFullPathIsStarted(t *testing.T) {
	for _, name := range []string{"true", "./true", "bin/true", ""} {
		if err := start(Plan{Program: name}); err == nil || !strings.Contains(err.Error(), "full path") {
			t.Errorf("%q: got %v", name, err)
		}
	}
}

// "exit status 1" tells nobody why macOS did not open a terminal. What open
// writes about it is added if it is a short and plain sentence. Most of what
// it writes names the script with its folder, and that is left out.
func TestWhatAProgramSaysAboutItsFailure(t *testing.T) {
	t.Setenv(acting, "fails")
	for says, want := range map[string]string{
		"No application can open it.\n":            "exit status 3: No application can open it.",
		"It's not here: try again, later - or not": "exit status 3: It's not here: try again, later - or not",
		"": "exit status 3",
		"The file /Users/ada/strongroom.command does not exist.\n":        "exit status 3",
		"The file strongroom.command does not exist.\nUsage: open file\n": "exit status 3",
		"failed with error -10810 for the file ~ada (again)":              "exit status 3",
		"<b>no</b>":                        "exit status 3",
		"error=$(id)":                      "exit status 3",
		strings.Repeat("no terminal ", 20): "exit status 3",
		strings.Repeat("x", 50_000):        "exit status 3",
	} {
		t.Setenv(saying, says)
		if err := start(Plan{Program: itself(t), Ends: true}); err == nil || err.Error() != want {
			t.Errorf("it writes %.60q: got %v, want %s", says, err, want)
		}
	}
	// A terminal that stays is not listened to: it would have nobody to write to once Strongroom has quit.
	t.Setenv(saying, "No application can open it.")
	if err := start(Plan{Program: itself(t)}); err == nil || err.Error() != "exit status 3" {
		t.Errorf("one that is not said to end at once: got %v", err)
	}
}
