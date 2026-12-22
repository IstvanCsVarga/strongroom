//go:build !windows && !demo

package terminal

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// patience is how long start waits for a program to end. Only the tests
// change it: a busy computer takes longer to start their program.
var patience = time.Second

// start runs the plan's program. It waits a little, because what cannot open a
// terminal says so right away: open on macOS always ends at once, and so do
// some terminals of Linux, which only ask another program for a window.
func start(p Plan) error {
	// Go would look for a bare name in PATH, and take another path from where Strongroom is.
	if !filepath.IsAbs(p.Program) {
		return errNoFullPath
	}
	cmd := exec.Command(p.Program, p.Args...)
	// Interrupting Strongroom in a terminal must not close this one.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// A terminal that stays is not listened to. Once Strongroom has quit, it
	// would have nobody to write to, and that ends a program.
	var said first
	if p.Ends {
		cmd.Stderr = &said
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		if text := strings.TrimSpace(string(said)); err != nil && plain.MatchString(text) {
			return fmt.Errorf("%w: %s", err, text)
		}
		return err
	case <-time.After(patience):
		return nil
	}
}

// plain is a short sentence without anything that could be a path or markup.
// The window shows it.
var plain = regexp.MustCompile(`^[A-Za-z0-9 .,:'-]{1,200}$`)

// first is the first of what a program writes. The rest is dropped.
type first []byte

func (f *first) Write(b []byte) (int, error) {
	*f = append(*f, b[:min(len(b), 1024-len(*f))]...)
	return len(b), nil
}
