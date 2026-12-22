//go:build !windows && !demo

package terminal

import (
	"strings"
	"testing"
)

// A name without its folder would be looked for where Strongroom happens to
// be. Nothing is started by such a name.
func TestOnlyAFullPathIsStarted(t *testing.T) {
	for _, name := range []string{"true", "./true", "bin/true", ""} {
		if err := start(Plan{Program: name}); err == nil || !strings.Contains(err.Error(), "full path") {
			t.Errorf("%q: got %v", name, err)
		}
	}
}
