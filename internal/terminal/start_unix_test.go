//go:build !windows && !demo

package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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
	case "session":
		session, _ := unix.Getsid(0)
		_ = os.WriteFile(os.Getenv(saying), fmt.Appendf(nil, "%d %d", os.Getpid(), session), 0o600)
	case "stays":
		time.Sleep(3 * time.Second)
		os.Exit(3)
	}
}

// waiting has start wait this long for a program to end, in this test. A
// second is little for a busy computer to start the test's own program.
func waiting(t *testing.T, long time.Duration) {
	t.Helper()
	was := patience
	patience = long
	t.Cleanup(func() { patience = was })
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

// Interrupting Strongroom in the terminal that it was started from must not
// close the ones that it has opened. So each is in a session of its own.
func TestATerminalIsInASessionOfItsOwn(t *testing.T) {
	note := filepath.Join(t.TempDir(), "session")
	t.Setenv(acting, "session")
	t.Setenv(saying, note)
	waiting(t, time.Minute)
	if err := start(Plan{Program: itself(t)}); err != nil {
		t.Fatalf("a program that ends well: got %v", err)
	}
	said, _ := os.ReadFile(note)
	var program, session int
	if _, err := fmt.Sscan(string(said), &program, &session); err != nil {
		t.Fatalf("it wrote %q: %v", said, err)
	}
	if own, _ := unix.Getsid(0); session != program || session == own {
		t.Errorf("the program %d is in the session %d, and the test in %d", program, session, own)
	}
}

// What cannot open a terminal says so right away, and the window passes it on.
func TestAProgramThatFailsAtOnceIsTold(t *testing.T) {
	waiting(t, time.Minute)
	t.Setenv(acting, "fails")
	if err := start(Plan{Program: itself(t)}); err == nil || err.Error() != "exit status 3" {
		t.Errorf("one that ends with an error: got %v", err)
	}
	if err := start(Plan{Program: filepath.Join(t.TempDir(), "gone")}); err == nil {
		t.Error("one that is not there: got no error")
	}
}

// A terminal that has opened stays, and Strongroom does not wait for it to
// close. This program ends by itself three seconds later, with an error that
// nobody hears.
func TestAProgramThatStaysIsLeftAlone(t *testing.T) {
	if patience != time.Second {
		t.Errorf("start waits %v for a program to end, and the threat model says a second", patience)
	}
	waiting(t, 100*time.Millisecond)
	t.Setenv(acting, "stays")
	if err := start(Plan{Program: itself(t)}); err != nil {
		t.Errorf("got %v", err)
	}
}

// "exit status 1" tells nobody why macOS did not open a terminal. What open
// writes about it is added if it is a short and plain sentence. Most of what
// it writes names the script with its folder, and that is left out.
func TestWhatAProgramSaysAboutItsFailure(t *testing.T) {
	waiting(t, time.Minute)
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
