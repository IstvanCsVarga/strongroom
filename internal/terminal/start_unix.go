//go:build !windows && !demo

package terminal

import (
	"os/exec"
	"syscall"
	"time"
)

// start runs the plan's program. It waits a little, because what cannot open a
// terminal says so right away: open on macOS always ends at once, and so do
// some terminals of Linux, which only ask another program for a window.
func start(p Plan) error {
	cmd := exec.Command(p.Program, p.Args...)
	// Interrupting Strongroom in a terminal must not close this one.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(time.Second):
		return nil
	}
}
