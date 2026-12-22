//go:build !demo

package terminal

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// start runs the plan's program in a console of its own, which the terminal
// that the user has chosen for Windows takes over. Go's own way to start a
// program would give it Strongroom's input and output, and those lead nowhere:
// PowerShell would show nothing and end at once.
func start(p Plan) error {
	// Windows would complete another name from where Strongroom is.
	if !filepath.IsAbs(p.Program) {
		return errNoFullPath
	}
	program, err := windows.UTF16PtrFromString(p.Program)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{p.Program}, p.Args...)))
	if err != nil {
		return err
	}
	var dir *uint16 // nil is where Strongroom is
	if p.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(p.Dir); err != nil {
			return err
		}
	}
	env := block(with(os.Environ(), p.Env))
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var started windows.ProcessInformation
	if err := windows.CreateProcess(program, line, nil, nil, false, windows.CREATE_NEW_CONSOLE|windows.CREATE_UNICODE_ENVIRONMENT, &env[0], dir, &startup, &started); err != nil {
		return err
	}
	_ = windows.CloseHandle(started.Thread)
	_ = windows.CloseHandle(started.Process)
	return nil
}
