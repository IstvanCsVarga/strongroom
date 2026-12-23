package auth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// ErrNoCLI means az is not installed, or not where Strongroom can find it.
var ErrNoCLI = errors.New("the Azure CLI is not installed")

var (
	cliTimeout   = 30 * time.Second
	shellTimeout = 5 * time.Second
)

// FromCLI opens a session with the sign-in of the Azure CLI, in tenant or in
// the CLI's default tenant if empty.
func FromCLI(ctx context.Context, tenant TenantID) (*Session, error) {
	c, err := findCLI(ctx)
	if err != nil {
		return nil, err
	}
	return Open(ctx, MethodCLI, &cliCredential{run: c.run}, tenant)
}

// cliCredential gets tokens from az. Starting az takes about a second, so it
// keeps each token until shortly before it expires.
//
// azidentity has a credential like this, but it runs az through a shell and
// would flash a console window on Windows for every token.
type cliCredential struct {
	run    func(ctx context.Context, args ...string) ([]byte, error)
	tokens sync.Map // of *cliToken by tenant and scope
}

type cliToken struct {
	turn chan struct{} // full while someone uses the token or waits for az
	azcore.AccessToken
}

func (c *cliCredential) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if len(o.Scopes) != 1 {
		return azcore.AccessToken{}, errors.New("the Azure CLI needs exactly one scope")
	}
	entry, _ := c.tokens.LoadOrStore(o.TenantID+" "+o.Scopes[0], &cliToken{turn: make(chan struct{}, 1)})
	tk := entry.(*cliToken)
	select {
	case tk.turn <- struct{}{}:
		defer func() { <-tk.turn }()
	case <-ctx.Done():
		return azcore.AccessToken{}, ctx.Err()
	}
	if o.Claims != "" {
		tk.AccessToken = azcore.AccessToken{}
		login := "az login"
		if o.TenantID != "" {
			login += " --tenant " + o.TenantID
		}
		login += " --claims-challenge " + base64.StdEncoding.EncodeToString([]byte(o.Claims))
		return azcore.AccessToken{}, &SignInRequiredError{o, fmt.Errorf("Azure asks for more proof that it is you. Sign in with the browser, or run: %s", login)}
	}
	if time.Until(tk.ExpiresOn) > 5*time.Minute {
		return tk.AccessToken, nil
	}

	args := []string{"account", "get-access-token", "--output", "json", "--resource", strings.TrimSuffix(o.Scopes[0], "/.default")}
	if o.TenantID != "" {
		args = append(args, "--tenant", o.TenantID)
	}
	out, err := c.run(ctx, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		reason, offline := readCLIError(string(exit.Stderr))
		if reason == "" {
			reason = "the Azure CLI failed: " + exit.Error()
		}
		switch {
		case offline:
			return azcore.AccessToken{}, &net.OpError{Op: "the Azure CLI", Err: errors.New(reason)}
		case strings.Contains(reason, "az login"):
			return azcore.AccessToken{}, &SignInRequiredError{o, errors.New(reason)}
		}
		return azcore.AccessToken{}, errors.New(reason)
	}
	if err != nil {
		return azcore.AccessToken{}, err
	}
	fresh, err := parseCLIToken(out)
	if err != nil {
		return azcore.AccessToken{}, err
	}
	tk.AccessToken = fresh
	return fresh, nil
}

// readCLIError takes what is for people out of what az prints when it fails. A
// failure that it does not expect comes with a traceback of Python's, also
// having no network.
func readCLIError(stderr string) (reason string, offline bool) {
	reason, trace, found := strings.Cut(stderr, "\nTraceback (most recent call last):")
	if _, text, ok := strings.Cut(reason, "Here is the traceback:"); ok && found {
		reason = text
	}
	reason = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(reason), "ERROR:"))
	return reason, strings.Contains(trace, "\nrequests.exceptions.") // the library that az reaches Azure with
}

func parseCLIToken(out []byte) (azcore.AccessToken, error) {
	var t struct {
		AccessToken string `json:"accessToken"`
		Expires     int64  `json:"expires_on"`
		LocalExpiry string `json:"expiresOn"` // all that az before 2.54 prints
	}
	// The output may hold a token, so errors must not quote it.
	unreadable := errors.New("the Azure CLI answered with something other than a token")
	if json.Unmarshal(out, &t) != nil || t.AccessToken == "" {
		return azcore.AccessToken{}, unreadable
	}
	expires := time.Unix(t.Expires, 0)
	if t.Expires == 0 {
		var err error
		if expires, err = time.ParseInLocation("2006-01-02 15:04:05.999999", t.LocalExpiry, time.Local); err != nil {
			return azcore.AccessToken{}, unreadable
		}
	}
	return azcore.AccessToken{Token: t.AccessToken, ExpiresOn: expires}, nil
}

// cli is an az executable and the PATH it needs to start.
type cli struct{ az, path string }

// plain is what az gets to see. On Windows it is a batch file, and the shell
// that runs it would take what follows an & as another command. Some of it
// comes from vaults.
var plain = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

func (c cli) run(ctx context.Context, args ...string) ([]byte, error) {
	for _, arg := range args {
		if !plain.MatchString(arg) {
			return nil, fmt.Errorf("refused to pass %q on to the Azure CLI", arg)
		}
	}
	limited, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	cmd := command(limited, c.az, args...)
	cmd.Env = append(os.Environ(), "PATH="+c.path, "AZURE_CORE_ONLY_SHOW_ERRORS=1", "AZURE_CORE_NO_COLOR=1")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if limited.Err() != nil {
		return nil, fmt.Errorf("the Azure CLI did not answer within %v", cliTimeout)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return out, nil // az is done, only something it started is not
	}
	// An az that does not start has said nothing. The system's words for
	// that name the folder that az is in, which can say who the user is. An
	// az that was found once can be gone by now, as while it is updated.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoCLI
	}
	if inPath := (*fs.PathError)(nil); errors.As(err, &inPath) {
		return nil, fmt.Errorf("the Azure CLI could not be started: %w", inPath.Err)
	}
	// On most computers az is a script that starts a Python which is
	// somewhere else. If that is gone or may not run, the shell says so with
	// the folders of both, and ends with 127 or 126. az has said nothing
	// then either.
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
		return nil, errors.New("the Azure CLI could not be started")
	}
	return out, err
}

// findCLI looks for az on PATH, then where installers put it. Apps opened from
// Finder or a launcher do not get the PATH the user's shell sets up, so the
// last resort is to ask that shell.
func findCLI(ctx context.Context) (cli, error) {
	path := os.Getenv("PATH")
	for _, more := range []func() []string{
		func() []string { return nil },
		func() []string { return installDirs },
		func() []string { return shellPath(ctx) },
	} {
		for _, dir := range more() {
			// A relative folder would run whatever az is in the current one.
			if filepath.IsAbs(dir) {
				path += string(os.PathListSeparator) + dir
			}
		}
		if az := lookIn(path); az != "" {
			return cli{az, path}, nil
		}
	}
	return cli{}, cmp.Or(ctx.Err(), ErrNoCLI)
}

func lookIn(path string) string {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if az, err := exec.LookPath(filepath.Join(dir, "az")); err == nil {
			return az
		}
	}
	return ""
}

// shellPath asks the user's login shell for its PATH.
func shellPath(ctx context.Context) []string {
	shell := os.Getenv("SHELL")
	if !filepath.IsAbs(shell) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, shellTimeout)
	defer cancel()
	// Startup files can print anything, so mark the line that matters.
	const mark = "strongroom-path="
	cmd := command(ctx, shell, "-i", "-c", `printf '\n`+mark+`%s\n' "$PATH"`)
	cmd.Args[0] = "-" + filepath.Base(shell) // a login shell; not all of them take -l here
	out, _ := cmd.Output()
	for line := range bytes.Lines(out) {
		if path, ok := strings.CutPrefix(strings.TrimRight(string(line), "\r\n"), mark); ok {
			return filepath.SplitList(path)
		}
	}
	return nil
}
