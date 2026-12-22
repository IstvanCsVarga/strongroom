package terminal

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	subscription = "00000000-0000-0000-0000-00000000000a"
	tenant       = "11111111-1111-1111-1111-111111111111"
	file         = "/tmp/made-up/strongroom.command"
)

var (
	listed   = Values{Vault: "payments-prod", Subscription: subscription, Tenant: tenant}
	unlisted = Values{Vault: "build-agents", Tenant: tenant}
	all      = []string{"KEY_VAULT_NAME", "AZURE_SUBSCRIPTION_ID", "AZURE_TENANT_ID"}
	two      = []string{"KEY_VAULT_NAME", "AZURE_TENANT_ID"}
)

// on is a made-up computer with these programs, each by its name and where it is.
func on(system string, programs map[string]string) System {
	s := System{OS: system, Find: func(program string) string { return programs[program] }, Home: "/home/ada"}
	if system == "windows" {
		s.Root, s.Home = `C:\Windows`, `C:\Users\ada`
	}
	return s
}

const (
	scriptOfMacOS = `#!/bin/sh
rm -f "$0"
rmdir "${0%/*}"
export KEY_VAULT_NAME='payments-prod'
export AZURE_SUBSCRIPTION_ID='00000000-0000-0000-0000-00000000000a'
export AZURE_TENANT_ID='11111111-1111-1111-1111-111111111111'
cd "$HOME"
printf '%s\n' 'Strongroom set KEY_VAULT_NAME, AZURE_SUBSCRIPTION_ID and AZURE_TENANT_ID here. For example: az keyvault secret list --vault-name "$KEY_VAULT_NAME" -o table'
exec "${SHELL:-/bin/zsh}" -l
`
	scriptOfLinux = `#!/bin/sh
rm -f "$0"
rmdir "${0%/*}"
export KEY_VAULT_NAME='payments-prod'
export AZURE_SUBSCRIPTION_ID='00000000-0000-0000-0000-00000000000a'
export AZURE_TENANT_ID='11111111-1111-1111-1111-111111111111'
cd "$HOME"
printf '%s\n' 'Strongroom set KEY_VAULT_NAME, AZURE_SUBSCRIPTION_ID and AZURE_TENANT_ID here. For example: az keyvault secret list --vault-name "$KEY_VAULT_NAME" -o table'
exec "${SHELL:-/bin/sh}"
`
	// Azure does not list this vault, so nobody knows its subscription. The one
	// that Strongroom may have itself is of something else.
	scriptWithoutSubscription = `#!/bin/sh
rm -f "$0"
rmdir "${0%/*}"
export KEY_VAULT_NAME='build-agents'
unset AZURE_SUBSCRIPTION_ID
export AZURE_TENANT_ID='11111111-1111-1111-1111-111111111111'
cd "$HOME"
printf '%s\n' 'Strongroom set KEY_VAULT_NAME and AZURE_TENANT_ID here. For example: az keyvault secret list --vault-name "$KEY_VAULT_NAME" -o table'
exec "${SHELL:-/bin/zsh}" -l
`
	lineOfWindows = `Write-Host 'Strongroom set KEY_VAULT_NAME, AZURE_SUBSCRIPTION_ID and AZURE_TENANT_ID here. For example: az keyvault secret list --vault-name $env:KEY_VAULT_NAME -o table'`
)

// What is started on each system, word for word.
func TestPlans(t *testing.T) {
	pwsh := `C:\Program Files\PowerShell\7\pwsh.exe`
	for name, tt := range map[string]struct {
		system System
		values Values
		want   Plan
	}{
		"macOS": {on("darwin", nil), listed, Plan{
			Program: "/usr/bin/open", Args: []string{file}, Script: scriptOfMacOS, Names: all, Ends: true,
		}},
		"macOS, a vault that Azure does not list": {on("darwin", nil), unlisted, Plan{
			Program: "/usr/bin/open", Args: []string{file}, Script: scriptWithoutSubscription, Names: two, Ends: true,
		}},
		"Linux": {on("linux", map[string]string{"gnome-terminal": "/usr/bin/gnome-terminal"}), listed, Plan{
			Program: "/usr/bin/gnome-terminal", Args: []string{"--", "/bin/sh", file}, Script: scriptOfLinux, Names: all,
		}},
		"Windows with PowerShell 7": {on("windows", map[string]string{"pwsh.exe": pwsh}), listed, Plan{
			Program: pwsh, Args: []string{"-NoLogo", "-NoExit", "-Command", lineOfWindows},
			Env:   []string{"KEY_VAULT_NAME=payments-prod", "AZURE_SUBSCRIPTION_ID=" + subscription, "AZURE_TENANT_ID=" + tenant},
			Dir:   `C:\Users\ada`,
			Names: all,
		}},
		"Windows with its own PowerShell": {on("windows", nil), listed, Plan{
			Program: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, Args: []string{"-NoLogo", "-NoExit", "-Command", lineOfWindows},
			Env:   []string{"KEY_VAULT_NAME=payments-prod", "AZURE_SUBSCRIPTION_ID=" + subscription, "AZURE_TENANT_ID=" + tenant},
			Dir:   `C:\Users\ada`,
			Names: all,
		}},
		"Windows, a vault that Azure does not list": {on("windows", nil), unlisted, Plan{
			Program: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
			Args:    []string{"-NoLogo", "-NoExit", "-Command", `Write-Host 'Strongroom set KEY_VAULT_NAME and AZURE_TENANT_ID here. For example: az keyvault secret list --vault-name $env:KEY_VAULT_NAME -o table'`},
			Env:     []string{"KEY_VAULT_NAME=build-agents", "AZURE_SUBSCRIPTION_ID=", "AZURE_TENANT_ID=" + tenant},
			Dir:     `C:\Users\ada`,
			Names:   two,
		}},
	} {
		got, err := tt.system.Plan(tt.values, file)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %v and\n%+v\nwant\n%+v", name, err, got, tt.want)
		}
	}
}

// Each terminal of Linux has its own way to be told what to run.
func TestTerminalsOfLinux(t *testing.T) {
	run := []string{"/bin/sh", file}
	for program, form := range map[string][]string{
		"xdg-terminal-exec":   nil,
		"x-terminal-emulator": {"-e"},
		"ptyxis":              {"--"}, // what Fedora and Ubuntu have by now
		"kgx":                 {"-e"}, // GNOME Console
		"gnome-terminal":      {"--"},
		"konsole":             {"-e"},
		"xfce4-terminal":      {"-x"},
		"kitty":               nil,
		"alacritty":           {"-e"},
		"foot":                nil,
		"xterm":               {"-e"},
	} {
		got, err := on("linux", map[string]string{program: "/usr/bin/" + program}).Plan(listed, file)
		if want := append(form, run...); err != nil || got.Program != "/usr/bin/"+program || !slices.Equal(got.Args, want) {
			t.Errorf("%s: got %v, %q %q, want %q", program, err, got.Program, got.Args, want)
		}
	}

	// The first one that is there, in this order.
	order := []string{"xdg-terminal-exec", "x-terminal-emulator", "wezterm", "ptyxis", "kgx", "gnome-terminal", "konsole", "xfce4-terminal", "kitty", "alacritty", "foot", "xterm"}
	there := map[string]string{}
	for _, program := range order {
		there[program] = "/usr/bin/" + program
	}
	for _, program := range order {
		s := on("linux", there)
		s.Terminal = "wezterm"
		if got, err := s.Plan(listed, file); err != nil || got.Program != "/usr/bin/"+program {
			t.Errorf("with %d of them: got %v, %q, want %s", len(there), err, got.Program, program)
		}
		delete(there, program)
	}
}

// TERMINAL names a program. It is no line of a shell.
func TestTheTerminalThatTheUserNames(t *testing.T) {
	run := []string{"/bin/sh", file}
	there := map[string]string{"wezterm": "/usr/bin/wezterm", "/opt/kitty/bin/kitty": "/opt/kitty/bin/kitty", "konsole": "/usr/bin/konsole"}
	for named, want := range map[string][]string{
		"wezterm":              append([]string{"/usr/bin/wezterm", "-e"}, run...), // as most take it
		"/opt/kitty/bin/kitty": append([]string{"/opt/kitty/bin/kitty"}, run...),   // by its name, wherever it is
		// Not split into words, so it is no program, and the next one that is there is taken.
		"wezterm start --always-new-process": append([]string{"/usr/bin/konsole", "-e"}, run...),
		"wezterm; id":                        append([]string{"/usr/bin/konsole", "-e"}, run...),
		"":                                   append([]string{"/usr/bin/konsole", "-e"}, run...),
	} {
		s := on("linux", there)
		s.Terminal = named
		got, err := s.Plan(listed, file)
		if err != nil || !slices.Equal(append([]string{got.Program}, got.Args...), want) {
			t.Errorf("TERMINAL=%q: got %v, %q %q, want %q", named, err, got.Program, got.Args, want)
		}
	}
}

// Whoever has none is told how to name one.
func TestNoTerminal(t *testing.T) {
	s := on("linux", nil)
	s.Terminal = "wezterm"
	got, err := s.Plan(listed, file)
	if err == nil || !strings.Contains(err.Error(), "TERMINAL") || !reflect.DeepEqual(got, Plan{}) {
		t.Errorf("got %v, %+v", err, got)
	}
	if got, err := on("plan9", nil).Plan(listed, file); err == nil || !reflect.DeepEqual(got, Plan{}) {
		t.Errorf("on a system that Strongroom does not know: got %v, %+v", err, got)
	}
	// Without the folder of Windows, its PowerShell would be looked for where Strongroom happens to be.
	s = on("windows", nil)
	s.Root = ""
	if got, err := s.Plan(listed, file); err == nil || !reflect.DeepEqual(got, Plan{}) {
		t.Errorf("without the folder of Windows: got %v, %+v", err, got)
	}
}

var (
	// What is no name of a vault. Some of it would end a quote or start a command.
	noVaults = []string{
		"", "ab", "a-name-of-25-characters-x", "pay ments", "pay'ments", `pay"ments`, "$(id)", "pay$(id)", "pay`id`", "pay\nments", "payments\n", "payments\r\n",
		"pay;id", "pay&id", "pay|id", "pay%PATH%", "pay\\ments", "pay/ments", "pay.ments", "pay_ments", "päyments", "pay\x00ments", "'; id; '",
		// What Azure allows no vault to be called. The first ones would be options for az.
		"--debug", "-o-", "---", "-payments", "payments-", "pay--ments", "123", "1payments",
	}
	// What is no ID.
	noIDs = []string{
		"x", "payments-prod", "{" + tenant + "}", tenant + "\n", "\n" + tenant, tenant + " ", tenant + "'", tenant + "0", tenant[1:],
		"$(id)", "`id`", "'; id; '", "11111111-1111-1111-1111-11111111111g", "11111111_1111_1111_1111_111111111111", "11111111111111111111111111111111",
		"11111111-1111-1111-1111-1111 1111111",
	}
)

// refused are values that fail their check, each in every place.
func refused() map[string]Values {
	bad := map[string]Values{"no tenant": {Vault: "payments-prod", Subscription: subscription}}
	for _, name := range noVaults {
		bad["the vault "+name] = Values{Vault: name, Subscription: subscription, Tenant: tenant}
	}
	for _, id := range noIDs {
		bad["the subscription "+id] = Values{Vault: "payments-prod", Subscription: id, Tenant: tenant}
		bad["the tenant "+id] = Values{Vault: "payments-prod", Subscription: subscription, Tenant: id}
	}
	return bad
}

// Whatever the caller has checked, nothing gets into a script, an argument or
// the environment that is not a name or an ID.
func TestValuesAreChecked(t *testing.T) {
	systems := []System{
		on("darwin", nil),
		on("linux", map[string]string{"xterm": "/usr/bin/xterm"}),
		on("windows", nil),
	}
	for name, values := range refused() {
		for _, s := range systems {
			got, err := s.Plan(values, file)
			if err == nil || !reflect.DeepEqual(got, Plan{}) {
				t.Errorf("%q on %s: got %v, %+v", name, s.OS, err, got)
			}
			if err != nil && !strings.Contains(err.Error(), "no terminal was opened") {
				t.Errorf("%q on %s: it says %q", name, s.OS, err)
			}
		}
		if names, err := Names(values); err == nil || names != nil {
			t.Errorf("%q: got the names %v, %v", name, names, err)
		}
	}
	// An ID is the same in any case, and a name may have capitals.
	fine := Values{Vault: "Payments-PROD-01", Subscription: strings.ToUpper(subscription), Tenant: strings.ToUpper(tenant)}
	for _, s := range systems {
		if _, err := s.Plan(fine, file); err != nil {
			t.Errorf("%+v on %s: %v", fine, s.OS, err)
		}
	}
}

// Strongroom has an AZURE_SUBSCRIPTION_ID itself if it was started from a
// terminal that it had opened for another vault. A vault that Azure does not
// list has no subscription, so its terminal has none, and the window says so.
func TestNoSubscriptionMeansNone(t *testing.T) {
	own := []string{"Path=x", "AZURE_SUBSCRIPTION_ID=" + subscription, "azure_subscription_id=" + subscription}
	for name, tt := range map[string]struct {
		values Values
		has    bool
	}{"a vault that Azure lists": {listed, true}, "one that it does not": {unlisted, false}} {
		windows, err := on("windows", nil).Plan(tt.values, file)
		if err != nil {
			t.Fatal(err)
		}
		env := with(own, windows.Env)
		if got := slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(strings.ToUpper(v), "AZURE_SUBSCRIPTION_ID=") }); got != tt.has || slices.Contains(windows.Names, "AZURE_SUBSCRIPTION_ID") != tt.has {
			t.Errorf("%s on Windows: the terminal has %q, and the window is told %v", name, env, windows.Names)
		}
		for _, s := range []System{on("darwin", nil), on("linux", map[string]string{"xterm": "/usr/bin/xterm"})} {
			p, err := s.Plan(tt.values, file)
			if err != nil {
				t.Fatal(err)
			}
			if set, unset := strings.Contains(p.Script, "\nexport AZURE_SUBSCRIPTION_ID='"), strings.Contains(p.Script, "\nunset AZURE_SUBSCRIPTION_ID\n"); set != tt.has || unset == tt.has {
				t.Errorf("%s on %s: the script says\n%s", name, s.OS, p.Script)
			}
		}
	}
}

// AGENTS.md: on Windows nothing that varies goes into arguments. The values
// are in the environment and nowhere else.
func TestNothingVariesInTheArgumentsOfWindows(t *testing.T) {
	other := Values{Vault: "web-prod", Subscription: "22222222-2222-2222-2222-222222222222", Tenant: "33333333-3333-3333-3333-333333333333"}
	for _, s := range []System{on("windows", nil), on("windows", map[string]string{"pwsh.exe": `C:\pwsh.exe`})} {
		one, err1 := s.Plan(listed, file)
		two, err2 := s.Plan(other, file)
		if err1 != nil || err2 != nil || !slices.Equal(one.Args, two.Args) || one.Program != two.Program || one.Dir != two.Dir {
			t.Errorf("got %v, %v,\n%q and\n%q", err1, err2, one.Args, two.Args)
		}
		for _, value := range []string{listed.Vault, listed.Subscription, listed.Tenant} {
			if strings.Contains(strings.Join(append(one.Args, one.Program, one.Dir, one.Script), " "), value) {
				t.Errorf("%s is in %q", value, one.Args)
			}
		}
		if one.Script != "" || slices.Equal(one.Env, two.Env) {
			t.Errorf("a script %q, and the environments %q and %q", one.Script, one.Env, two.Env)
		}
		// Nothing in them that a shell would read as more than text, though none reads them.
		if strings.ContainsAny(strings.Join(one.Args, ""), "\"%^&|<>`\n") {
			t.Errorf("the arguments are %q", one.Args)
		}
	}
}

// What a build for a browser does in place of opening one.
func TestNames(t *testing.T) {
	if names, err := Names(listed); err != nil || !slices.Equal(names, all) {
		t.Errorf("got %v, %v", names, err)
	}
	if names, err := Names(unlisted); err != nil || !slices.Equal(names, two) {
		t.Errorf("got %v, %v", names, err)
	}
}

// folders lists what is in a folder.
func folders(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The script is read here, and never run.
func TestTheScriptIsForTheUserAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such rights, and no script")
	}
	for _, s := range []System{on("darwin", nil), on("linux", map[string]string{"xterm": "/usr/bin/xterm"})} {
		s.Temp = t.TempDir()
		started := 0
		names, err := open(s, listed, func(p Plan) error {
			started++
			script := p.Args[len(p.Args)-1]
			dir := filepath.Dir(script)
			if filepath.Dir(dir) != s.Temp || filepath.Base(script) != "strongroom.command" {
				t.Errorf("%s: the script is %s", s.OS, script)
			}
			for path, want := range map[string]os.FileMode{dir: os.ModeDir | 0o700, script: 0o700} {
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode() != want {
					t.Errorf("%s: %s is %v, want %v", s.OS, path, info.Mode(), want)
				}
			}
			text, err := os.ReadFile(script)
			if err != nil || string(text) != p.Script || p.Script == "" {
				t.Errorf("%s: the file says %q, %v, and the plan %q", s.OS, text, err, p.Script)
			}
			// It takes itself and its folder away before anything else.
			if !strings.HasPrefix(p.Script, "#!/bin/sh\nrm -f \"$0\"\nrmdir \"${0%/*}\"\n") {
				t.Errorf("%s: the script starts with %q", s.OS, p.Script)
			}
			if got := folders(t, dir); !slices.Equal(got, []string{"strongroom.command"}) {
				t.Errorf("%s: the folder has %v", s.OS, got)
			}
			return nil
		})
		if err != nil || started != 1 || !slices.Equal(names, all) {
			t.Errorf("%s: got %v, %v after %d starts", s.OS, names, err, started)
		}
	}
}

// Each terminal has a folder of its own for its script, with a name that
// nobody knows before. One name for all would be there for somebody else to
// make first.
func TestEveryScriptHasAFolderOfItsOwn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no script")
	}
	s := on("darwin", nil)
	s.Temp = t.TempDir()
	seen := map[string]bool{}
	for range 3 {
		if _, err := open(s, listed, func(p Plan) error { seen[filepath.Dir(p.Args[0])] = true; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if left := folders(t, s.Temp); len(seen) != 3 || len(left) != 3 {
		t.Errorf("three terminals have their scripts in %v, and there are %v", seen, left)
	}
}

// Some terminals only ask a program that runs already for a window, and that
// one is in another folder. A path from where Strongroom is would lead nowhere
// there, so the script is named by its full path, also if the folder for
// temporary files is not.
func TestTheScriptHasAFullPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no script")
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", "tmp")
	for _, temp := range []string{"", "tmp"} {
		s := on("darwin", nil)
		s.Temp = temp
		_, err := open(s, listed, func(p Plan) error {
			script := p.Args[0]
			if _, err := os.Stat(script); err != nil || !filepath.IsAbs(script) {
				t.Errorf("in %q: the script is %q, %v", temp, script, err)
			}
			return errors.New("nothing was started")
		})
		if left := folders(t, "tmp"); err == nil || len(left) != 0 {
			t.Errorf("in %q: got %v, and left behind %v", temp, err, left)
		}
	}
}

func TestNothingIsLeftOfATerminalThatDoesNotStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no script")
	}
	s := on("darwin", nil)
	s.Temp = t.TempDir()
	names, err := open(s, listed, func(Plan) error { return errors.New("there is no such program") })
	if err == nil || names != nil || !strings.Contains(err.Error(), "there is no such program") {
		t.Errorf("got %v, %v", names, err)
	}
	if left := folders(t, s.Temp); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	// Nor of one that nobody could find.
	s = on("linux", nil)
	s.Temp = t.TempDir()
	if names, err := open(s, listed, func(Plan) error { t.Error("something was started"); return nil }); err == nil || names != nil {
		t.Errorf("got %v, %v", names, err)
	}
	if left := folders(t, s.Temp); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// The window shows why no terminal opened. That names the program and no
// folder: where a program or a temporary file is can say who the user is.
func TestATerminalThatFailsNamesNoFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows says these errors in other words")
	}
	for name, tt := range map[string]struct {
		system System
		fails  func(Plan) error
		want   string
	}{
		"a program that may not run": {on("linux", map[string]string{"kitty": "/home/ada/bin/kitty"}),
			func(p Plan) error { return &os.PathError{Op: "fork/exec", Path: p.Program, Err: syscall.EACCES} },
			"could not open a terminal with kitty: permission denied"},
		"a program that ends with an error": {on("darwin", nil),
			func(Plan) error { return errors.New("exit status 1") },
			"could not open a terminal with open: exit status 1"},
		"Windows refuses": {on("windows", map[string]string{"pwsh.exe": `C:\Users\ada\AppData\Local\Microsoft\WindowsApps\pwsh.exe`}),
			func(Plan) error { return syscall.ENOENT },
			"could not open a terminal with pwsh.exe: no such file or directory"},
	} {
		tt.system.Temp = t.TempDir()
		names, err := open(tt.system, listed, tt.fails)
		if names != nil || err == nil || err.Error() != tt.want {
			t.Errorf("%s: got %v, %v\nwant %s", name, names, err, tt.want)
		}
	}
	// No room, or no right, for the script.
	s := on("darwin", nil)
	s.Temp = filepath.Join(t.TempDir(), "gone")
	names, err := open(s, listed, func(Plan) error { t.Error("something was started"); return nil })
	if want := "could not make a folder for the terminal's script: no such file or directory"; names != nil || err == nil || err.Error() != want {
		t.Errorf("without a folder for it: got %v, %v\nwant %s", names, err, want)
	}
}

// For values that fail their check nothing is written and nothing is started.
func TestNothingStartsForValuesThatAreRefused(t *testing.T) {
	for _, system := range []string{"darwin", "linux", "windows"} {
		s := on(system, map[string]string{"xterm": "/usr/bin/xterm"})
		s.Temp = t.TempDir()
		for name, values := range refused() {
			names, err := open(s, values, func(p Plan) error {
				t.Errorf("%q on %s: started %+v", name, system, p)
				return nil
			})
			if err == nil || names != nil {
				t.Errorf("%q on %s: got %v, %v", name, system, names, err)
			}
		}
		if left := folders(t, s.Temp); len(left) != 0 {
			t.Errorf("%s: written %v", system, left)
		}
	}
}

// Windows gets no script. Its terminal has the values from its environment.
func TestWindowsGetsNoScript(t *testing.T) {
	s := on("windows", nil)
	s.Temp = t.TempDir()
	var got Plan
	names, err := open(s, listed, func(p Plan) error { got = p; return nil })
	if err != nil || !slices.Equal(names, all) || got.Script != "" || len(got.Env) != 3 {
		t.Errorf("got %v, %v, %+v", names, err, got)
	}
	if left := folders(t, s.Temp); len(left) != 0 {
		t.Errorf("written %v", left)
	}
}

// The terminal of Windows has Strongroom's environment and the three names,
// each once: the first of two would count. They are in the order of their
// names, whatever the case, as Microsoft asks for and as Go has them when it
// starts a program itself.
func TestTheEnvironmentOfWindows(t *testing.T) {
	own := []string{`=C:=C:\Users\ada`, `=D:=D:\`, "windir=C:\\Windows", "Path=C:\\Windows", "key_vault_name=old", "PROCESSOR_LEVEL=6", "AZURE_TENANT_ID=old", "USERNAME=ada", "Azure_Subscription_Id=old", "appdata=C:\\Users\\ada"}
	more := []string{"KEY_VAULT_NAME=payments-prod", "AZURE_SUBSCRIPTION_ID=", "AZURE_TENANT_ID=" + tenant}
	got := with(own, more)
	// A name without a value is one that the terminal does not get.
	want := []string{`=C:=C:\Users\ada`, `=D:=D:\`, "appdata=C:\\Users\\ada", "AZURE_TENANT_ID=" + tenant, "KEY_VAULT_NAME=payments-prod", "Path=C:\\Windows", "PROCESSOR_LEVEL=6", "USERNAME=ada", "windir=C:\\Windows"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if len(own) != 10 || own[4] != "key_vault_name=old" {
		t.Errorf("Strongroom's own environment is now %q", own)
	}
	if got, want := block([]string{"A=b", "C=é"}), []uint16{'A', '=', 'b', 0, 'C', '=', 0xe9, 0, 0}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := block(nil); !slices.Equal(got, []uint16{0, 0}) {
		t.Errorf("an empty one is %v", got)
	}
}
