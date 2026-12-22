//go:build demo

package policy

import "os"

// Demo returns the rules that a demo shows: those in the file that the
// variable STRONGROOM_DEMO_RULES names, which is written as the one in /etc
// on Linux, and which anybody may own. Without the variable there are none.
//
// Only a build with the demo tag has this. In the real app, a variable must
// not decide which rules count.
func Demo() Rules {
	path := os.Getenv("STRONGROOM_DEMO_RULES")
	if path == "" {
		return Rules{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return unreadable()
	}
	return fromJSON(b)
}
