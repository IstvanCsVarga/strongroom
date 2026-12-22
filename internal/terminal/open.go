//go:build !demo

package terminal

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Open starts the system's terminal for the values, and returns the names of
// the variables that it has there. A demo has no Open and nothing that starts a
// program: its vaults are made up, and az in a terminal for one would ask
// whoever has that name in the real Azure.
func Open(v Values) ([]string, error) { return open(own(), v, start) }

// own is the computer that Strongroom is on.
func own() System {
	home, _ := os.UserHomeDir() // without one, the terminal starts where Strongroom is
	return System{OS: runtime.GOOS, Find: look, Terminal: os.Getenv("TERMINAL"), Root: os.Getenv("SystemRoot"), Home: home}
}

// errNoFullPath is what start says to a program that is not named by its full
// path. Nothing is started for it.
var errNoFullPath = errors.New("it is not named by its full path")

// look finds a program, by its full path or by its name in the folders of
// PATH that have a full path, as Strongroom looks for az. It is empty if the
// program is not there. Go's own search also takes one from the folder that
// Strongroom happens to be in: on Windows before any other, and elsewhere if
// PATH names a folder without a full path. Whoever can write there would
// choose what Strongroom starts.
func look(program string) string {
	if filepath.IsAbs(program) {
		found, _ := exec.LookPath(program)
		return found
	}
	if strings.ContainsAny(program, `/\:`) {
		return "" // a path from where Strongroom is
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(dir, program)); err == nil {
			return found
		}
	}
	return ""
}
