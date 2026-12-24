//go:build !windows

package auth

import (
	"cmp"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

func script(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// isolate hides whatever az and shell the machine really has. An az can be in
// /usr/bin, so only what the scripts here need is left on PATH.
func isolate(t *testing.T) {
	t.Helper()
	old := installDirs
	installDirs = nil
	t.Cleanup(func() { installDirs = old })
	t.Setenv("SHELL", "")
	dir := t.TempDir()
	for _, name := range []string{"cat", "sleep", "touch"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

// fakeAz puts an az script on PATH and returns a function listing its calls.
func fakeAz(t *testing.T, body string) func() []string {
	t.Helper()
	isolate(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script(t, filepath.Join(dir, "az"), `echo "$@" >> '`+log+"'\n"+body)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func TestFromCLI(t *testing.T) {
	token := jwt(t, map[string]any{"tid": string(contoso), "oid": "o1", "upn": "ana@contoso.com"})
	calls := fakeAz(t, "echo 'WARNING: something' >&2\ncat <<'J'\n"+tokenJSON(token, time.Hour)+"\nJ")
	s, err := FromCLI(t.Context(), contoso)
	if err != nil {
		t.Fatal(err)
	}
	if s.Account.Name != "ana@contoso.com" || s.Method != MethodCLI || s.Tenant != contoso {
		t.Errorf("got %+v", s)
	}
	// The next client to ask for the same token must not start az again.
	if _, err := s.Credential().GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{armScope}}); err != nil {
		t.Fatal(err)
	}
	if got := calls(); len(got) != 1 {
		t.Errorf("az ran %d times, want 1: %q", len(got), got)
	}
}

func TestFromCLINotInstalled(t *testing.T) {
	isolate(t)
	if _, err := FromCLI(t.Context(), ""); !errors.Is(err, ErrNoCLI) {
		t.Errorf("got %v, want ErrNoCLI", err)
	}
}

// A session of the Azure CLI asks az for every token that it does not have.
// If az is gone by then, the session says that the CLI is not installed, as
// it would have at the sign-in. If az is there and does not start, it says
// why. Neither names the folder that az is in, which can say who the user is.
//
// On most computers az is a small script that starts a Python which is
// somewhere else. While that is updated, the script is there and its Python
// is not, or may not run. The shell says so then, with the folders of both,
// and ends with 127 or 126. That is an az that does not start as well, and
// the shell's words are not passed on.
func TestASessionWhoseAzDoesNotStart(t *testing.T) {
	python := func(mode os.FileMode) func(az string) error {
		return func(az string) error {
			python := filepath.Join(filepath.Dir(az), "lib", "azure-cli", "bin", "python")
			if mode != 0 {
				if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(python, nil, mode); err != nil {
					return err
				}
			}
			return os.WriteFile(az, []byte("#!/bin/sh\n"+python+" -m azure.cli \"$@\"\n"), 0o755)
		}
	}
	for what, tt := range map[string]struct {
		does func(az string) error
		gone bool
		says string
	}{
		"az is gone":             {os.Remove, true, "the Azure CLI is not installed"},
		"az may not run":         {func(az string) error { return os.Chmod(az, 0o644) }, false, "the Azure CLI could not be started: permission denied"},
		"its Python is gone":     {python(0), false, "the Azure CLI could not be started"},
		"its Python may not run": {python(0o644), false, "the Azure CLI could not be started"},
	} {
		t.Run(what, func(t *testing.T) {
			token := jwt(t, map[string]any{"tid": string(contoso), "oid": "o1", "upn": "ana@contoso.com"})
			fakeAz(t, "cat <<'J'\n"+tokenJSON(token, time.Hour)+"\nJ")
			s, err := FromCLI(t.Context(), contoso)
			if err != nil {
				t.Fatal(err)
			}
			if err := tt.does(lookIn(os.Getenv("PATH"))); err != nil {
				t.Fatal(err)
			}
			_, err = s.Credential().GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{"https://vault.azure.net/.default"}})
			if err == nil || errors.Is(err, ErrNoCLI) != tt.gone || err.Error() != tt.says {
				t.Errorf("got %v, want %q", err, tt.says)
			}
		})
	}
}

// az fails the same way for everything, but names "az login" if that helps.
func TestFromCLIFails(t *testing.T) {
	// What az does not expect, such as having no network, it prints like this.
	unexpected := func(kind, text string) string {
		return "The command failed with an unexpected error. Here is the traceback:\nERROR: " + text + `
Traceback (most recent call last):
  File "/opt/homebrew/Cellar/azure-cli/2.81.0/libexec/lib/python3.12/site-packages/urllib3/connection.py", line 198, in _new_conn
    sock = connection.create_connection(
` + kind + ": " + text + "\nTo check existing issues, please visit: https://github.com/Azure/azure-cli/issues"
	}
	noNetwork := "HTTPSConnectionPool(host='login.microsoftonline.com', port=443): Max retries exceeded with url: /organizations/oauth2/v2.0/token"
	noPermission := "[Errno 13] Permission denied: '/Users/ana/.azure/msal_token_cache.json'"
	for _, tt := range []struct {
		name, stderr string
		signIn       bool
		want         string // if not all of it
	}{
		{"not signed in", "Please run 'az login' to setup account.", true, ""},
		{"expired", "AADSTS70043: The refresh token has expired.\nRun the command below to authenticate interactively; additional arguments may be added as needed:\naz logout\naz login", true, ""},
		{"offline", unexpected("requests.exceptions.ConnectionError", noNetwork), false, "the Azure CLI: " + noNetwork},
		{"not allowed to", unexpected("PermissionError", noPermission), false, noPermission},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := fakeAz(t, "cat >&2 <<'E'\nERROR: "+tt.stderr+"\nE\nexit 1")
			_, err := FromCLI(t.Context(), "")
			var need *SignInRequiredError
			if errors.As(err, &need) != tt.signIn {
				t.Errorf("got %T, want a sign-in: %v", err, tt.signIn)
			}
			if want := cmp.Or(tt.want, tt.stderr); err == nil || strings.TrimPrefix(err.Error(), "sign-in required: ") != want {
				t.Errorf("got %v, want az's own explanation %q", err, want)
			}
			var network net.Error
			if errors.As(err, &network) != (tt.name == "offline") {
				t.Errorf("got %T, which says the wrong thing about the network", err)
			}
			if n := len(calls()); n != 1 {
				t.Errorf("az ran %d times for one failure", n)
			}
		})
	}
}

// On Windows az is a batch file. The shell that runs it would take the part
// after an & as another command, and a vault chooses the scope.
func TestCLIOnlyGetsPlainArguments(t *testing.T) {
	token := jwt(t, map[string]any{"tid": string(contoso), "oid": "o1", "upn": "ana@contoso.com"})
	calls := fakeAz(t, "cat <<'J'\n"+tokenJSON(token, time.Hour)+"\nJ")
	s, err := FromCLI(t.Context(), contoso)
	if err != nil {
		t.Fatal(err)
	}
	for _, odd := range []string{"&calc", "|calc", ">file", "^", "%PATH%", "!PATH!", `"`, "'", " --debug", ";calc", "$(calc)", "`calc`", "\ncalc", "ö"} {
		if _, err := s.Credential().GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{"https://vault.azure.net/" + odd + "/.default"}}); err == nil {
			t.Errorf("got a token for %q", odd)
		}
	}
	if got := calls(); len(got) != 1 {
		t.Errorf("az was started with %q", got[1:])
	}
}

// Something that az starts can keep its output open after az has finished.
func TestFromCLIDoesNotWaitForOthers(t *testing.T) {
	token := jwt(t, map[string]any{"tid": string(contoso), "oid": "o1", "upn": "ana@contoso.com"})
	fakeAz(t, "sleep 4 &\ncat <<'J'\n"+tokenJSON(token, time.Hour)+"\nJ")
	start := time.Now()
	if _, err := FromCLI(t.Context(), contoso); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestFromCLIHangs(t *testing.T) {
	old := cliTimeout
	cliTimeout = 300 * time.Millisecond
	t.Cleanup(func() { cliTimeout = old })
	pidFile := filepath.Join(t.TempDir(), "pid")
	// Every az adds what it has started. One that is stopped early adds
	// nothing, and takes nothing away of what the one before has added.
	fakeAz(t, "sleep 30 & echo $! >> '"+pidFile+"'; wait")

	start := time.Now()
	_, err := FromCLI(t.Context(), "")
	var need *SignInRequiredError
	if err == nil || errors.As(err, &need) || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("got %v, want a timeout", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := FromCLI(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	b, _ := os.ReadFile(pidFile)
	started := strings.Fields(string(b))
	if len(started) == 0 {
		t.Skip("az was stopped before it had started a program, so there is none to look for")
	}
	for _, text := range started {
		pid, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		for range 50 {
			if syscall.Kill(pid, 0) != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if syscall.Kill(pid, 0) == nil {
			t.Error("a program az started is still running")
		}
	}
}

// An app opened from Finder or a launcher does not get the shell's PATH.
func TestFindCLIAsksTheLoginShell(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	az := script(t, filepath.Join(dir, "az"), "")
	// Startup files print all sorts of things around the value we want.
	t.Setenv("SHELL", script(t, filepath.Join(t.TempDir(), "shell"),
		`echo "Welcome back!"; PATH=".:`+dir+`:$PATH"; export PATH; for c; do :; done; eval "$c"; echo bye`))
	got, err := findCLI(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.az != az {
		t.Errorf("found %q, want %q", got.az, az)
	}
	if !strings.HasPrefix(got.path, os.Getenv("PATH")+":") {
		t.Errorf("the original PATH must keep priority: %s", got.path)
	}
	if strings.Contains(got.path, ":.:") {
		t.Errorf("kept a relative folder, which would run az from the current one: %s", got.path)
	}
}

// Shells do not agree on the flags for this. The ones that are not installed
// are skipped.
func TestFindCLIAsksAnyShell(t *testing.T) {
	for _, shell := range []string{"/bin/zsh", "/bin/bash", "/bin/sh", "/bin/ksh", "/bin/tcsh", "/usr/bin/fish"} {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			if _, err := os.Stat(shell); err != nil {
				t.Skip(err)
			}
			isolate(t)
			home := t.TempDir()
			az := script(t, filepath.Join(home, "az"), "")
			for file, line := range map[string]string{
				".profile":                 `export PATH="$HOME:$PATH"`,
				".zprofile":                `export PATH="$HOME:$PATH"`,
				".login":                   `setenv PATH "${HOME}:$PATH"`,
				".config/fish/config.fish": `set -x PATH $HOME $PATH`,
			} {
				file = filepath.Join(home, file)
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(line+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", home)
			t.Setenv("SHELL", shell)
			if got, err := findCLI(t.Context()); err != nil || got.az != az {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

func TestGivingUpOnFindingTheCLI(t *testing.T) {
	isolate(t)
	t.Setenv("SHELL", script(t, filepath.Join(t.TempDir(), "shell"), "sleep 30"))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := findCLI(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want context.DeadlineExceeded", err)
	}
}

func TestFindCLIAvoidsTheShellWhenItCan(t *testing.T) {
	isolate(t)
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("SHELL", script(t, filepath.Join(t.TempDir(), "shell"), "touch '"+marker+"'"))
	dir := t.TempDir()
	az := script(t, filepath.Join(dir, "az"), "")
	installDirs = []string{dir}
	if got, err := findCLI(t.Context()); err != nil || got.az != az {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("started a login shell for nothing")
	}
}

func TestFindCLISurvivesABrokenShell(t *testing.T) {
	old := shellTimeout
	shellTimeout = 300 * time.Millisecond
	t.Cleanup(func() { shellTimeout = old })
	dir := t.TempDir()
	for name, shell := range map[string]string{
		"hangs":       script(t, filepath.Join(dir, "hangs"), "sleep 30"),
		"fails":       script(t, filepath.Join(dir, "fails"), "exit 3"),
		"missing":     "/nonexistent/shell",
		"relative":    "sh",
		"unset":       "",
		"no PATH out": script(t, filepath.Join(dir, "silent"), "echo hello"),
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			t.Setenv("SHELL", shell)
			start := time.Now()
			if _, err := findCLI(t.Context()); !errors.Is(err, ErrNoCLI) {
				t.Errorf("got %v, want ErrNoCLI", err)
			}
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
}
