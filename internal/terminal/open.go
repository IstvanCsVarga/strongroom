//go:build !demo

package terminal

import (
	"os"
	"os/exec"
	"runtime"
)

// Open starts the system's terminal for the values, and returns the names of
// the variables that it has there. A demo has no Open and nothing that starts a
// program: its vaults are made up, and az in a terminal for one would ask
// whoever has that name in the real Azure.
func Open(v Values) ([]string, error) {
	home, _ := os.UserHomeDir() // without one, the terminal starts where Strongroom is
	find := func(program string) string {
		found, _ := exec.LookPath(program)
		return found
	}
	return open(System{OS: runtime.GOOS, Find: find, Terminal: os.Getenv("TERMINAL"), Root: os.Getenv("SystemRoot"), Home: home}, v, start)
}
