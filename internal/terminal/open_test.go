//go:build !demo

package terminal

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// program writes a file that the system would run, and returns where it is.
// It says nothing that can run, and no test starts it.
func program(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("planted, and never run\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A program is taken from the folders of PATH that have a full path, and from
// nowhere else. Whoever can write to the folder that Strongroom happens to be
// in must not choose what it starts.
func TestAProgramIsOnlyTakenFromAFolderWithAFullPath(t *testing.T) {
	here, apart := t.TempDir(), t.TempDir()
	for _, planted := range []string{"xterm", "bin/xterm", "pwsh.exe", "kitty"} {
		program(t, here, planted)
	}
	konsole := program(t, apart, "konsole")
	t.Chdir(here)
	nowhere := filepath.Join(apart, "nothing")
	for _, path := range []string{".", "", "bin", "." + string(os.PathSeparator), "bin" + string(os.PathListSeparator) + "."} {
		t.Setenv("PATH", path+string(os.PathListSeparator)+nowhere)
		for _, name := range []string{"xterm", "pwsh.exe", "kitty", "./xterm", "bin/xterm", `bin\xterm`, `.\xterm`, "../" + filepath.Base(here) + "/xterm", "C:pwsh.exe", ".", ".."} {
			if got := look(name); got != "" {
				t.Errorf("PATH=%q: %q is found at %q", os.Getenv("PATH"), name, got)
			}
		}
		// So Linux has no terminal, whatever TERMINAL says, and Windows takes its own PowerShell.
		for _, named := range []string{"", "kitty", "./kitty", "bin/xterm"} {
			if got, err := (System{OS: "linux", Find: look, Terminal: named}).Plan(listed, file); err == nil {
				t.Errorf("PATH=%q, TERMINAL=%q: would start %q", os.Getenv("PATH"), named, got.Program)
			}
		}
		if got, err := (System{OS: "windows", Find: look, Root: `C:\Windows`}).Plan(listed, file); err != nil || !strings.HasPrefix(got.Program, `C:\Windows\`) {
			t.Errorf("PATH=%q: Windows would start %q, %v", os.Getenv("PATH"), got.Program, err)
		}
	}
	// One that is in a folder with a full path is found, by its name or by its own full path.
	t.Setenv("PATH", "bin"+string(os.PathListSeparator)+nowhere+string(os.PathListSeparator)+apart)
	for _, name := range []string{"konsole", konsole} {
		if got := look(name); got != konsole || !filepath.IsAbs(got) {
			t.Errorf("%q is found at %q, want %q", name, got, konsole)
		}
	}
	if got := look("xterm"); got != "" {
		t.Errorf("xterm is found at %q", got)
	}
	if got, err := (System{OS: "linux", Find: look, Terminal: konsole}).Plan(listed, file); err != nil || got.Program != konsole {
		t.Errorf("TERMINAL=%q: got %q, %v", konsole, got.Program, err)
	}
	// What is not there, or is no program, is not taken by its full path either.
	for _, name := range []string{filepath.Join(apart, "gone"), apart} {
		if got := look(name); got != "" {
			t.Errorf("%q is found at %q", name, got)
		}
	}
}

// What Open knows about the computer is what the computer says: the terminal
// that the user names, their own folder, and where Windows is. It looks for
// programs in its own way.
func TestTheComputerThatStrongroomIsOn(t *testing.T) {
	home, apart := t.TempDir(), t.TempDir()
	for name, value := range map[string]string{"HOME": home, "USERPROFILE": home, "TERMINAL": "wezterm", "SystemRoot": `C:\Windows`, "PATH": "." + string(os.PathListSeparator) + apart} {
		t.Setenv(name, value)
	}
	program(t, home, "konsole")
	konsole := program(t, apart, "konsole")
	t.Chdir(home)
	s := own()
	if s.OS != runtime.GOOS || s.Terminal != "wezterm" || s.Home != home || s.Root != `C:\Windows` || s.Temp != "" {
		t.Errorf("got %+v", s)
	}
	if got := s.Find("konsole"); got != konsole {
		t.Errorf("konsole is found at %q, want %q", got, konsole)
	}
}
