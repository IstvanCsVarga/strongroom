// Package terminal opens the system's own terminal for a vault, in a window of
// its own, with the vault's name, its subscription and its tenant in three
// variables. What runs there is the user's: their shell, and their az with its
// own sign-in. Strongroom gives it no token, no secret and nothing from the
// clipboard.
package terminal

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// Values are what a terminal is told about a vault.
type Values struct {
	Vault        string
	Subscription string // empty if nobody knows it
	Tenant       string
}

var id = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// variable is one of the three names with its value for the terminal. Without
// a value the terminal is not to have the name at all.
type variable struct{ name, value string }

// variables checks the values, whatever the caller has done, and gives each
// its name. What passes has letters, digits and hyphens and nothing else. So
// no value can end a quote or start a command, whoever reads it: a shell,
// PowerShell, or Windows when it starts a program. The name of the vault is
// checked as everywhere else, so it also starts with a letter, and az takes
// it for no option.
func (v Values) variables() ([]variable, error) {
	if azure.CheckVault(v.Vault) != nil {
		return nil, fmt.Errorf("%q is not the name of a vault, so no terminal was opened", v.Vault)
	}
	if v.Subscription != "" && !id.MatchString(v.Subscription) {
		return nil, fmt.Errorf("%q is not the ID of a subscription, so no terminal was opened", v.Subscription)
	}
	if !id.MatchString(v.Tenant) {
		return nil, fmt.Errorf("%q is not the ID of a tenant, so no terminal was opened", v.Tenant)
	}
	// The first is what Microsoft's own examples call it.
	return []variable{{"KEY_VAULT_NAME", v.Vault}, {"AZURE_SUBSCRIPTION_ID", v.Subscription}, {"AZURE_TENANT_ID", v.Tenant}}, nil
}

// names are those that have a value.
func names(all []variable) []string {
	out := []string{}
	for _, v := range all {
		if v.value != "" {
			out = append(out, v.name)
		}
	}
	return out
}

// Names checks the values as Open does and returns the variables that a
// terminal would get. It starts nothing and writes nothing.
func Names(v Values) ([]string, error) {
	all, err := v.variables()
	if err != nil {
		return nil, err
	}
	return names(all), nil
}

// Plan is what to start for a terminal, and how.
type Plan struct {
	Program string
	Args    []string
	Env     []string // what the program gets in place of Strongroom's own. A name without a value is one that it does not get
	Dir     string   // where it starts, or empty for where Strongroom is
	Script  string   // what the file says that the last of Args names, or empty if there is none
	Names   []string // the variables that the terminal has
	Ends    bool     // whether the program ends at once, so that what it writes about a failure can be read
}

// System is the computer that a plan is for. The tests make one up for each
// system that Strongroom runs on.
type System struct {
	OS       string                      // darwin, linux or windows, as runtime.GOOS has them
	Find     func(program string) string // where a program is, by its name or its path, or empty if it is not there
	Terminal string                      // what the variable TERMINAL says, for Linux
	Root     string                      // the folder of Windows itself
	Home     string                      // the user's own folder
	Temp     string                      // where the folder for a script goes, or empty for the system's place
}

// How each terminal of Linux is told what to run: what comes before it.
var forms = map[string][]string{
	"xdg-terminal-exec":   nil,
	"x-terminal-emulator": {"-e"},
	"ptyxis":              {"--"},
	"kgx":                 {"-e"}, // GNOME Console, which takes all that follows as the command
	"gnome-terminal":      {"--"},
	"konsole":             {"-e"},
	"xfce4-terminal":      {"-x"},
	"kitty":               nil,
	"alacritty":           {"-e"},
	"foot":                nil,
	"xterm":               {"-e"},
}

// terminal is the first terminal of Linux that is there: the one that the
// desktop names, then the one that the user names, then the usual ones.
func (s System) terminal() (string, []string, error) {
	for _, name := range []string{"xdg-terminal-exec", "x-terminal-emulator", s.Terminal, "ptyxis", "kgx", "gnome-terminal", "konsole", "xfce4-terminal", "kitty", "alacritty", "foot", "xterm"} {
		if name == "" {
			continue
		}
		// TERMINAL is taken as one name. Split into words, it would be a line
		// that Strongroom runs.
		if found := s.Find(name); found != "" {
			form, known := forms[path.Base(name)]
			if !known {
				form = []string{"-e"} // as most take it
			}
			return found, form, nil
		}
	}
	return "", nil, errors.New("there is no terminal that Strongroom knows. Set the variable TERMINAL to the name of yours, and start Strongroom again")
}

// line is what the terminal says first. It names the variables and has none
// of their values. vault is how the shell writes the first of them.
func line(names []string, vault string) string {
	last := len(names) - 1
	return "Strongroom set " + strings.Join(names[:last], ", ") + " and " + names[last] + " here. For example: az keyvault secret list --vault-name " + vault + " -o table"
}

// script is what the terminal runs on macOS and Linux. It takes itself and its
// folder away first, so that nothing stays of them whatever comes after. The
// values are in single quotes, though the checks leave nothing that needs them.
// A name without a value is taken away: Strongroom may have it itself, from a
// terminal that it was started in, and then it is about something else. Then
// the script becomes the user's shell.
func script(all []variable, shell string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nrm -f \"$0\"\nrmdir \"${0%/*}\"\n")
	for _, v := range all {
		if v.value == "" {
			b.WriteString("unset " + v.name + "\n")
			continue
		}
		b.WriteString("export " + v.name + "='" + v.value + "'\n")
	}
	b.WriteString("cd \"$HOME\"\n")
	b.WriteString("printf '%s\\n' '" + line(names(all), `"$KEY_VAULT_NAME"`) + "'\n")
	b.WriteString("exec " + shell + "\n")
	return b.String()
}

// Plan says what opens a terminal with the values on this system. On macOS and
// Linux that is a script, which will be in the file that is given.
func (s System) Plan(v Values, file string) (Plan, error) {
	all, err := v.variables()
	if err != nil {
		return Plan{}, err
	}
	switch s.OS {
	case "darwin":
		// The program that the user has chosen for such files takes it, which is
		// Terminal unless they have chosen another. It runs a login shell, so
		// the script becomes one too.
		return Plan{Program: "/usr/bin/open", Args: []string{file}, Script: script(all, `"${SHELL:-/bin/zsh}" -l`), Names: names(all), Ends: true}, nil
	case "linux":
		program, form, err := s.terminal()
		if err != nil {
			return Plan{}, err
		}
		// A folder for temporary files may not let a program run from it, so
		// the shell is told to read the script.
		return Plan{Program: program, Args: append(slices.Clone(form), "/bin/sh", file), Script: script(all, `"${SHELL:-/bin/sh}"`), Names: names(all)}, nil
	case "windows":
		program := s.Find("pwsh.exe")
		if program == "" {
			if s.Root == "" {
				return Plan{}, errors.New("Windows does not say where its own folder is, so Strongroom cannot find PowerShell")
			}
			program = s.Root + `\System32\WindowsPowerShell\v1.0\powershell.exe`
		}
		// AGENTS.md: nothing that varies goes into arguments on Windows. The
		// values are in the environment and nowhere else.
		p := Plan{Program: program, Args: []string{"-NoLogo", "-NoExit", "-Command", "Write-Host '" + line(names(all), "$env:KEY_VAULT_NAME") + "'"}, Dir: s.Home, Names: names(all)}
		for _, v := range all {
			p.Env = append(p.Env, v.name+"="+v.value)
		}
		return p, nil
	}
	return Plan{}, errors.New("Strongroom cannot open a terminal on this system")
}

// with adds variables to an environment, each in place of the one that has its
// name. One without a value only takes the name away. Windows takes a name the
// same in any case, and of two the first. It wants them in the order of their
// names, whatever the case, which is how Go has them when it starts a program
// itself. The ones that Windows keeps for itself have no name before the "="
// and stay first.
func with(env, more []string) []string {
	name := func(one string) string {
		name, _, _ := strings.Cut(one, "=")
		return name
	}
	all := []string{}
	for _, old := range env {
		if !slices.ContainsFunc(more, func(added string) bool { return strings.EqualFold(name(added), name(old)) }) {
			all = append(all, old)
		}
	}
	for _, added := range more {
		if !strings.HasSuffix(added, "=") {
			all = append(all, added)
		}
	}
	slices.SortStableFunc(all, func(a, b string) int { return strings.Compare(strings.ToUpper(name(a)), strings.ToUpper(name(b))) })
	return all
}

// block is an environment as Windows takes it: each variable with a zero after
// it, and one more zero at the end.
func block(env []string) []uint16 {
	return utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
}

// base is the name of a program without its folder, on any system.
func base(program string) string {
	return program[strings.LastIndexAny(program, `/\`)+1:]
}

// bare is an error without the path that it is about. The window shows what
// went wrong, and where a program or a temporary file is can say who the user
// is.
func bare(err error) error {
	if inPath := (*fs.PathError)(nil); errors.As(err, &inPath) {
		return inPath.Err
	}
	return err
}

// open writes the script, if the system takes one, into a new folder that only
// the user can enter, and has start run the plan. The script removes itself
// and the folder when it runs. If the terminal does not start, open removes
// them.
func open(s System, v Values, start func(Plan) error) (set []string, err error) {
	file := ""
	if s.OS != "windows" {
		// Some terminals only ask a program that runs already for a window.
		// That one is in another folder, where a path from the folder that
		// Strongroom is in leads nowhere.
		var temp, dir string
		if temp, err = filepath.Abs(cmp.Or(s.Temp, os.TempDir())); err == nil {
			dir, err = os.MkdirTemp(temp, "strongroom-terminal-")
		}
		if err != nil {
			return nil, fmt.Errorf("could not make a folder for the terminal's script: %w", bare(err))
		}
		file = filepath.Join(dir, "strongroom.command") // macOS knows by this ending that it is for a terminal
		defer func() {
			if err != nil {
				_ = os.Remove(file)
				_ = os.Remove(dir)
			}
		}()
	}
	p, err := s.Plan(v, file)
	if err != nil {
		return nil, err
	}
	if p.Script != "" {
		if err := os.WriteFile(file, []byte(p.Script), 0o700); err != nil {
			return nil, fmt.Errorf("could not write the terminal's script: %w", bare(err))
		}
	}
	if err := start(p); err != nil {
		return nil, fmt.Errorf("could not open a terminal with %s: %w", base(p.Program), bare(err))
	}
	return p.Names, nil
}
