// Package app is everything the window can ask for.
//
// The page can call each exported method of Service with any arguments, so all
// of them treat their input as untrusted. Tokens never leave Go, Reveal is the
// only method that returns a secret, and nothing is changed or saved unless the
// user says so outside the page.
package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/clipboard"
	"github.com/IstvanCsVarga/strongroom/internal/search"
	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
	"github.com/IstvanCsVarga/strongroom/internal/update"
)

// Auth signs the user in. Package auth does it for real.
type Auth interface {
	FromCLI(ctx context.Context, tenant auth.TenantID) (*auth.Session, error)
	Resume(ctx context.Context, app auth.App, account json.RawMessage, tenant auth.TenantID) (*auth.Session, error)
	// SignIn is the only method that may open a browser.
	SignIn(ctx context.Context, app auth.App, request policy.TokenRequestOptions, hint string) (*auth.Session, json.RawMessage, error)
	SignOut(ctx context.Context) error
}

type Options struct {
	Auth      Auth
	HTTP      *http.Client
	Store     *store.Store
	Clipboard *clipboard.Clipboard
	OpenURL   func(string) error // shows a web page in the user's browser
	ShowTheme func()             // has what the system draws follow the theme in Store
	// Confirm waits for the user's answer. Without it, the answer is always no.
	Confirm func(Question) bool
	Updates Updates // where newer versions come from, or nil if there are none
	// FromStore says that this copy is from the Microsoft Store, which brings
	// the newer versions itself.
	FromStore bool
	Quit      func()
	// OpenTerminal starts the system's own terminal with these values, and
	// returns the names of the variables that it has set there. In a demo it
	// starts nothing, and returns the names that a terminal would have.
	OpenTerminal func(terminal.Values) ([]string, error)
	// SavePath lets the user choose where to save a file with the given name.
	// It is empty if they don't want to.
	SavePath func(title, name string) (string, error)
	// OpenPath does the same for a file to read, which ends in one of ext.
	OpenPath func(title string, ext ...string) (string, error)
	Version  string
	Demo     bool
	Notice   string // something the user should know at the start
}

type Service struct {
	o Options

	mu      sync.Mutex
	conn    *connection       // nil while signed out
	changes int               // how often conn has changed
	wishes  int               // how often the user wanted it to
	asked   map[string]signIn // what Azure wants to be asked for, by Problem.SignIn
	onWay   map[string]string // by vault, kind and name: what is being purged, brought back, saved, created or imported, of any session, and which of them
	started []time.Time       // when a terminal was to open, within the last minute

	copies  atomic.Int64 // how often something was to be copied
	copying sync.Mutex   // held while writing to the clipboard
	asking  sync.Mutex   // held while a dialog is open
	chosen  time.Time    // when the last dialog for a file to read has closed. Only with asking
	sending atomic.Int32 // secrets that copies, imports and changes to several have on their way to Azure, of any session
	leaving atomic.Bool  // quitting or closing the window was let through, by itself or by the user's yes
	inside  sync.Mutex   // held while a look into all vaults runs

	looking sync.Mutex // held while looking for a newer version
	known   Update     // what that has found
	next    time.Time  // when to look again
	giveUp  atomic.Pointer[context.CancelFunc]
	newest  atomic.Pointer[update.Release] // what known is about, if it is newer than this
}

// signIn is what a sign-in has to ask for to solve a problem.
type signIn struct {
	request policy.TokenRequestOptions
	tenant  auth.TenantID // where the user wants to be afterwards
}

func New(o Options) *Service {
	return &Service{o: o, asked: map[string]signIn{}, onWay: map[string]string{}}
}

// State is who is signed in, and what went wrong if it should be someone.
type State struct {
	// Connection grows with every change. Everything that was listed or asked
	// for before starts over then.
	Connection int           `json:"connection"`
	SignedIn   bool          `json:"signedIn"`
	Method     auth.Method   `json:"method"`
	Account    string        `json:"account"`
	Tenant     auth.TenantID `json:"tenant"`
	Problem    *Problem      `json:"problem"`
}

// Problem tells the window what went wrong and what can be done about it.
type Problem struct {
	Reason  azure.Reason `json:"reason"`
	Message string       `json:"message"` // in Azure's words
	Address string       `json:"address"` // for Firewall: the user's address as the vault sees it. For Unsure: that address, if a rule for it was sent
	Public  bool         `json:"public"`  // for Firewall: whether it can have a rule for Address
	Tenant  string       `json:"tenant"`  // for WrongTenant: the one the vault is in
	SignIn  string       `json:"signIn"`  // to solve it by signing in, pass this to Service.SignIn
	// Intercepted is for Unsure: whether something on the network has answered
	// in Azure's place, after the change was sent.
	Intercepted bool `json:"intercepted"`
}

// failure is the only kind of error the window gets. Other errors may hold
// whole responses.
type failure struct{ *Problem }

func (f failure) Error() string { return f.Message }

// fail turns an error of a request made with c, if any, into a failure.
func (s *Service) fail(c *connection, err error) error {
	if err == nil {
		return nil
	}
	return failure{s.explain(c, err, "")}
}

// mostSaid is how many bytes of what went wrong the window gets, which is far
// more than Azure's words take. An error can hold what the window has sent,
// or what something has answered in Azure's place. Either can be megabytes,
// and an error goes to the window and into the log.
const (
	mostSaid = 4000
	leftOut  = "… Strongroom has left the rest out."
)

// explain sorts an error. If the user has to sign in, they go to tenant
// afterwards, or back to where they are if it is empty.
func (s *Service) explain(c *connection, err error, tenant auth.TenantID) *Problem {
	p := s.sorted(c, err, tenant)
	if p != nil && len(p.Message) > mostSaid {
		p.Message = strings.ToValidUTF8(p.Message[:mostSaid], "") + leftOut
	}
	return p
}

func (s *Service) sorted(c *connection, err error, tenant auth.TenantID) *Problem {
	if err == nil {
		return nil
	}
	if need := (*auth.SignInRequiredError)(nil); errors.As(err, &need) {
		p := &Problem{Reason: azure.SignIn, Message: need.Err.Error(), SignIn: rand.Text()}
		if c != nil && tenant == "" {
			tenant = c.session.Tenant
			if asked := need.Request.TenantID; asked != "" && !strings.EqualFold(asked, string(tenant)) {
				p.Reason, p.Tenant = azure.WrongTenant, asked
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked[p.SignIn] = signIn{need.Request, tenant}
		return p
	}
	if errors.Is(err, auth.ErrNoCLI) {
		return &Problem{Reason: azure.NoCLI, Message: err.Error()}
	}
	if other := (*auth.OtherUserError)(nil); errors.As(err, &other) {
		return &Problem{Reason: azure.OtherUser, Message: other.Error()}
	}
	p := azure.Explain(err)
	return &Problem{Reason: p.Reason, Message: p.Message, Address: p.Address, Public: p.Public, Intercepted: p.Intercepted}
}

func (s *Service) current() (*connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return nil, failure{&Problem{Reason: azure.SignIn, Message: "nobody is signed in"}}
	}
	return s.conn, nil
}

func (s *Service) state(p *Problem) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return State{Connection: s.changes, Problem: p}
	}
	now := s.conn.session
	return State{Connection: s.changes, SignedIn: true, Method: now.Method, Account: now.Account.Name, Tenant: now.Tenant, Problem: p}
}

// wish notes that the user wants another session, or none. That can take a
// while, and only the last wish counts.
func (s *Service) wish() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wishes++
	return s.wishes
}

// grant makes session the current one and remembers how to get back to it. If
// the user has wanted something else since, it does nothing and returns nil.
func (s *Service) grant(wish int, session *auth.Session, account json.RawMessage) (*connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wish != s.wishes {
		return nil, nil
	}
	c := newConnection(session, s.o.HTTP)
	if s.conn != nil {
		c.remember(s.conn)
	}
	s.change(c)
	return s.conn, s.o.Store.Update(func(v *store.Settings) {
		v.SignIn, v.TenantID, v.Account = string(session.Method), string(session.Tenant), account
	})
}

// refuse tells the user why they did not get what they wanted, unless that was
// something else since.
func (s *Service) refuse(wish int, p *Problem) (State, error) {
	s.mu.Lock()
	last := wish == s.wishes
	s.mu.Unlock()
	if !last {
		return s.state(nil), nil
	}
	return State{}, failure{p}
}

// change needs s.mu.
func (s *Service) change(c *connection) {
	if s.conn != nil {
		s.conn.keep(nil) // a file that was chosen for an import goes with its session
		s.conn.leave()   // and so does what it still reads of Azure's list of vaults, and every change of its that has not left
	}
	s.conn = c
	s.changes++
	clear(s.asked)
}

// Stay gives up on any change that is still on its way, and returns what that
// leaves.
func (s *Service) Stay() State {
	s.wish()
	return s.state(nil)
}

// Start picks up the last session without asking the user anything.
func (s *Service) Start(ctx context.Context) State {
	wish := s.wish()
	saved := s.o.Store.Get()
	tenant, _ := auth.ParseTenantID(saved.TenantID) // or the account's own
	var session *auth.Session
	var err error
	switch saved.SignIn {
	case store.SignedOut:
		return s.state(nil)
	case string(auth.MethodBrowser):
		as, refused := s.app(saved)
		if s.o.Store.Rules().App {
			// The organization's app signs in to its own tenant and to no other,
			// wherever the user was before.
			tenant = as.Tenant
		}
		if refused == nil && s.asAnother(saved, as) {
			refused = errors.New("your organization has set the app that Strongroom signs in as, so sign in again")
		}
		if refused != nil {
			// What is stored is for an app that the organization does not want
			// here. Its tokens go first. If they cannot be deleted, what the
			// settings say of that sign-in stays, so that the next start tries
			// again.
			if err := s.o.Auth.SignOut(ctx); err != nil {
				refused = fmt.Errorf("%w. The sign-in from before could not be removed: %w", refused, err)
			} else if err := s.forget(); err != nil {
				refused = err
			}
			return s.state(s.explain(nil, refused, ""))
		}
		session, err = s.o.Auth.Resume(ctx, as, saved.Account, tenant)
	default:
		session, err = s.o.Auth.FromCLI(ctx, tenant)
		if err != nil && saved.SignIn == "" {
			return s.state(nil) // it was worth a try
		}
	}
	if err != nil {
		return s.state(s.explain(nil, err, tenant))
	}
	c, err := s.grant(wish, session, saved.Account)
	return s.state(s.explain(c, err, ""))
}

// SignIn opens the browser and waits for the user. To solve a problem, pass its
// SignIn. To start afresh, in the account's own tenant, pass nothing.
func (s *Service) SignIn(ctx context.Context, problem string) (State, error) {
	saved := s.o.Store.Get()
	as, err := s.app(saved)
	if err == nil && s.asAnother(saved, as) {
		// The start could not delete what is stored for the other app. Nobody
		// signs in as the organization's while that is there.
		if err = s.o.Auth.SignOut(ctx); err != nil {
			err = fmt.Errorf("your organization has set the app that Strongroom signs in as, and the sign-in from before could not be removed: %w", err)
		}
	}
	if err != nil {
		return State{}, s.fail(nil, err)
	}
	wish := s.wish()
	var last struct {
		Username string `json:"username"`
	}
	_ = json.Unmarshal(saved.Account, &last) // there may be none
	hint := last.Username
	if c, err := s.current(); err == nil {
		hint = c.session.Account.Name
	}
	s.mu.Lock()
	want, known := s.asked[problem]
	s.mu.Unlock()
	if problem != "" && !known {
		return State{}, s.fail(nil, errors.New("you have signed in again since, or changed the tenant"))
	}

	session, account, err := s.o.Auth.SignIn(ctx, as, want.request, hint)
	if err != nil {
		return s.refuse(wish, s.explain(nil, err, ""))
	}
	var back error
	if want.tenant != "" && session.Tenant != want.tenant {
		var there *auth.Session
		if there, back = session.Switch(ctx, want.tenant); back == nil {
			session = there
		}
	}
	if ctx.Err() != nil {
		return s.refuse(wish, s.explain(nil, ctx.Err(), "")) // the window has given up on this
	}
	c, err := s.grant(wish, session, account)
	if c != nil && back != nil {
		return s.state(s.explain(c, back, want.tenant)), nil
	}
	return s.state(s.explain(c, err, "")), nil
}

// app is what the browser signs in as: the app in the settings, or the Azure
// CLI if they have none that can be used. Where the organization's rules name
// the app, it is that one or none: the Azure CLI's would be more than they
// allow.
func (s *Service) app(v store.Settings) (auth.App, error) {
	a, err := auth.ParseApp(v.AppID, v.AppTenant)
	if s.o.Store.Rules().App && (err != nil || a.ID == "") {
		return auth.App{}, errors.New("your organization's rules name an app that Strongroom cannot use, so only the session of the Azure CLI works here")
	}
	return a, nil
}

// asAnother tells whether a sign-in is stored that was made as another app
// than the one that the organization's rules name.
func (s *Service) asAnother(saved store.Settings, as auth.App) bool {
	return s.o.Store.Rules().App && len(saved.Account) > 0 && !signedInAs(saved.Account, as)
}

// signedInAs tells whether a saved sign-in was made as an app, in the tenant
// where that is registered: the same ID in another tenant is another app.
// Microsoft's library notes both with the account.
func signedInAs(account json.RawMessage, as auth.App) bool {
	var saved struct {
		ClientID string `json:"clientId"`
		TenantID string `json:"tenantId"`
	}
	_ = json.Unmarshal(account, &saved)
	return strings.EqualFold(saved.ClientID, as.ID) && strings.EqualFold(saved.TenantID, string(as.Tenant))
}

// SetApp changes what the browser sign-in introduces itself as, while nobody is
// signed in. It tells whether it did, because a made-up app could be there to
// get at somebody's vaults, so the user has to agree.
func (s *Service) SetApp(ctx context.Context, id, tenant string) (bool, error) {
	if s.o.Store.Rules().App {
		return false, s.fail(nil, errors.New("your organization has set the app that Strongroom signs in as"))
	}
	to, err := auth.ParseApp(id, tenant)
	if err != nil {
		return false, s.fail(nil, err)
	}
	if now, _ := s.app(s.o.Store.Get()); to == now {
		return true, nil
	}
	wish := s.wish()
	if c, _ := s.current(); c != nil {
		return false, s.fail(nil, errors.New("sign out first"))
	}
	if to.ID != "" {
		yes, err := s.confirmed(ctx, nil, Question{
			"Sign in as your company's app?",
			fmt.Sprintf("Application %s in the tenant %s. Go on only if your company gave you both: whoever runs an app can use what you allow it.", to.ID, to.Tenant),
			"Use it",
		})
		if !yes || err != nil {
			return false, s.fail(nil, err)
		}
	}
	if err := s.o.Auth.SignOut(ctx); err != nil { // what is stored is for the old one
		return false, s.fail(nil, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if wish != s.wishes || ctx.Err() != nil {
		return false, s.fail(nil, errors.New("you have signed in since, or given up"))
	}
	s.change(nil)
	err = s.o.Store.Update(func(v *store.Settings) {
		v.AppID, v.AppTenant = to.ID, string(to.Tenant)
		if v.SignIn == string(auth.MethodBrowser) {
			v.SignIn, v.TenantID, v.Account = store.SignedOut, "", nil
		}
	})
	return err == nil, s.fail(nil, err)
}

// UseCLI signs in with the Azure CLI's session, in the CLI's own tenant.
func (s *Service) UseCLI(ctx context.Context) (State, error) {
	wish := s.wish()
	session, err := s.o.Auth.FromCLI(ctx, "")
	if err != nil {
		return s.refuse(wish, s.explain(nil, err, ""))
	}
	c, err := s.grant(wish, session, nil)
	if c != nil {
		// Don't leave tokens behind that are no longer used.
		err = errors.Join(s.o.Auth.SignOut(ctx), err)
	}
	return s.state(s.explain(c, err, "")), nil
}

// SignOut forgets the session and deletes its tokens. The Azure CLI's own
// session is left alone.
func (s *Service) SignOut(ctx context.Context) State {
	err := s.forget()
	return s.state(s.explain(nil, errors.Join(s.o.Auth.SignOut(ctx), err), ""))
}

// forget drops the session, and what the settings say of the sign-in.
func (s *Service) forget() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wishes++
	s.change(nil)
	return s.o.Store.Update(func(v *store.Settings) {
		v.SignIn, v.TenantID, v.Account = store.SignedOut, "", nil
	})
}

// Tenants lists the tenants the user can switch to.
func (s *Service) Tenants(ctx context.Context) ([]auth.Tenant, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	tenants, err := c.azure.Tenants(ctx)
	return tenants, s.fail(c, err)
}

func (s *Service) SwitchTenant(ctx context.Context, id string) (State, error) {
	wish := s.wish() // before looking at what is there, or signing out could come in between
	c, err := s.current()
	if err != nil {
		return State{}, err
	}
	tenant, err := auth.ParseTenantID(id)
	if err != nil {
		return State{}, s.fail(c, err)
	}
	session, err := c.session.Switch(ctx, tenant)
	if err != nil {
		return s.refuse(wish, s.explain(c, err, tenant))
	}
	c, err = s.grant(wish, session, s.o.Store.Get().Account)
	return s.state(s.explain(c, err, "")), nil
}

// Settings is what the window needs before anyone has signed in.
type Settings struct {
	Theme            string   `json:"theme"`
	ClipboardSeconds int      `json:"clipboardSeconds"`
	Pins             []string `json:"pins"`
	Columns          []string `json:"columns"` // of store.Columns
	AppID            string   `json:"appId"`   // what SetApp has set, or empty
	AppTenant        string   `json:"appTenant"`
	Updates          string   `json:"updates"`
	CanInstall       bool     `json:"canInstall"` // newer versions
	FromStore        bool     `json:"fromStore"`  // the Microsoft Store brings them
	Version          string   `json:"version"`
	Demo             bool     `json:"demo"`
	Notice           string   `json:"notice"`
	// Folded are the subscriptions whose vaults the list leaves out, by tenant.
	Folded map[string][]string `json:"folded"`
	Rules  Rules               `json:"rules"`
	// PaneWidths and ColumnWidths are how wide the user has made the panes of
	// the window and the columns of the lists, in pixels: of store.PaneLimits
	// and store.ColumnLimits. What is not there is as wide as it is by itself.
	PaneWidths   map[string]int `json:"paneWidths"`
	ColumnWidths map[string]int `json:"columnWidths"`
}

// Rules are the settings that the organization holds on this computer, for the
// window to say so. The settings above are already what counts under them, and
// nothing that the window sends changes a rule.
type Rules struct {
	App              bool   `json:"app"`              // it has set the app to sign in as
	Updates          string `json:"updates"`          // "off" or "tell" is the most that it allows, and nothing that it has no say
	ClipboardSeconds int    `json:"clipboardSeconds"` // the longest that it lets a copied secret stay, or 0
	NoFiles          bool   `json:"noFiles"`          // it allows no files with secrets
	Unclear          string `json:"unclear"`          // a sentence about what Strongroom did not understand of them
}

func (s *Service) Settings() Settings {
	v, rules := s.o.Store.Get(), s.o.Store.Rules()
	app, _ := s.app(v) // or none
	return Settings{
		v.Theme, v.ClipboardSeconds, v.Pins, v.Columns, app.ID, string(app.Tenant), v.Updates, s.canInstall(), s.o.FromStore, s.o.Version, s.o.Demo, s.o.Notice, v.Folded,
		Rules{rules.App, rules.Updates, rules.ClipboardSeconds, rules.NoFiles, rules.Unclear},
		v.PaneWidths, v.ColumnWidths,
	}
}

func (s *Service) SetTheme(theme string) error {
	if !slices.Contains(store.Themes, theme) {
		return s.fail(nil, fmt.Errorf("there is no theme %q", theme))
	}
	if err := s.o.Store.Update(func(v *store.Settings) { v.Theme = theme }); err != nil {
		return s.fail(nil, err)
	}
	s.o.ShowTheme()
	return nil
}

// SetClipboardSeconds sets how long a copied secret stays. 0 means forever,
// which is longer than every time that an organization's rule allows.
func (s *Service) SetClipboardSeconds(seconds int) error {
	if seconds < 0 || seconds > store.MaxClipboardSeconds {
		return s.fail(nil, fmt.Errorf("choose between 0 and %d seconds", store.MaxClipboardSeconds))
	}
	if most := s.o.Store.Rules().ClipboardSeconds; most > 0 && (seconds == 0 || seconds > most) {
		long := fmt.Sprintf("%d seconds", most)
		if most == 1 {
			long = "1 second"
		}
		return s.fail(nil, fmt.Errorf("your organization lets a copied secret stay for %s at most", long))
	}
	return s.fail(nil, s.o.Store.Update(func(v *store.Settings) { v.ClipboardSeconds = seconds }))
}

// SetColumns sets what a vault's list shows besides the names, and in which order.
func (s *Service) SetColumns(columns []string) error {
	for i, c := range columns {
		if !slices.Contains(store.Columns, c) || slices.Contains(columns[:i], c) {
			return s.fail(nil, fmt.Errorf("there is no column %q, or it is there twice", c))
		}
	}
	return s.fail(nil, s.o.Store.Update(func(v *store.Settings) { v.Columns = append([]string{}, columns...) }))
}

// SetPaneWidth sets how wide the list of vaults or the details of an item are,
// in pixels. 0 is for as wide as they are by themselves.
func (s *Service) SetPaneWidth(pane string, width int) error {
	if err := checkWidth(store.PaneLimits, "pane", pane, width); err != nil {
		return s.fail(nil, err)
	}
	return s.fail(nil, s.o.Store.SetPaneWidth(pane, width))
}

// SetColumnWidth does the same for a column of a vault's list, also for one
// that the list does not show.
func (s *Service) SetColumnWidth(column string, width int) error {
	if err := checkWidth(store.ColumnLimits, "column", column, width); err != nil {
		return s.fail(nil, err)
	}
	return s.fail(nil, s.o.Store.SetColumnWidth(column, width))
}

// checkWidth refuses a width for what limits do not have, and one that they
// do not let it have.
func checkWidth(limits map[string][2]int, what, name string, width int) error {
	l, ok := limits[name]
	if !ok {
		return fmt.Errorf("there is no %s %q", what, name)
	}
	if width != 0 && !store.Fits(limits, name, width) {
		return fmt.Errorf("choose a width between %d and %d pixels", l[0], l[1])
	}
	return nil
}

func (s *Service) SetPinned(vault string, pinned bool) error {
	if pinned {
		if err := azure.CheckVault(vault); err != nil {
			return s.fail(nil, err)
		}
	}
	return s.fail(nil, s.o.Store.SetPinned(vault, pinned))
}

// Azure gives every subscription a GUID.
var subscriptionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// SetFolded has the list of vaults leave out those of a subscription, or show
// them again, in the tenant of the session.
func (s *Service) SetFolded(subscription string, folded bool) error {
	c, err := s.current()
	if err != nil {
		return err
	}
	id := strings.ToLower(subscription)
	if !subscriptionID.MatchString(id) {
		return s.fail(c, fmt.Errorf("%q is not the ID of a subscription", subscription))
	}
	return s.fail(c, s.o.Store.SetFolded(string(c.session.Tenant), id, folded))
}

// Vaults lists the vaults that Azure shows the user in this tenant.
func (s *Service) Vaults(ctx context.Context) ([]azure.Vault, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	vaults, err := c.listVaults(ctx)
	return vaults, s.fail(c, err)
}

// FindVaults returns the names of the listed vaults that match.
func (s *Service) FindVaults(query string) []string {
	c, err := s.current()
	if err != nil {
		return []string{}
	}
	return c.findVaults(query)
}

// Items returns a page of a vault's secrets, keys or certificates: the first
// one if next is empty, else the one that Page.Next stands for. Like everything
// that contacts a vault, it needs AllowVault first if Azure does not list it.
func (s *Service) Items(ctx context.Context, vault string, kind azure.Kind, next string) (Page, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return Page{}, err
	}
	page, err := c.items(ctx, vault, kind, next)
	return page, s.fail(c, err)
}

// FindItems returns the items that match, written as kind/name. It searches
// everything that Items has returned for the vault so far.
func (s *Service) FindItems(vault, query string, o search.Options) ([]string, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	found, err := c.findItems(vault, query, o)
	return found, s.fail(c, err)
}

// Versions lists an item's versions, newest first.
func (s *Service) Versions(ctx context.Context, vault string, kind azure.Kind, name string) ([]azure.Item, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	versions, err := c.azure.Versions(ctx, vault, kind, name)
	return versions, s.fail(c, err)
}

// Reveal returns a secret for the window to show. An empty version means the
// current one.
func (s *Service) Reveal(ctx context.Context, vault, name, version string) (string, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return "", err
	}
	value, err := c.azure.SecretValue(ctx, vault, name, version)
	return value.Reveal(), s.fail(c, err)
}

// Copy puts a secret on the clipboard without showing it to the window, or only
// a part of it if that is not empty. It returns after how many seconds the
// clipboard will be cleared, or 0 for never.
func (s *Service) Copy(ctx context.Context, vault, name, version, part string) (int, error) {
	// Its turn is when it is asked for. The vault can take a while, and so can
	// Azure's list of vaults, which says whether the window may reach the vault.
	// What is asked for meanwhile is asked for later, and is what stays.
	this := s.copies.Add(1)
	c, err := s.with(ctx, vault)
	if err != nil {
		return 0, err
	}
	value, err := c.azure.SecretValue(ctx, vault, name, version)
	if err != nil {
		return 0, s.fail(c, err)
	}
	text := value.Reveal()
	if part != "" {
		if !strings.Contains(text, part) { // or the page could have anything pasted
			return 0, s.fail(c, errors.New("the secret does not contain what you have selected"))
		}
		text = part
	}
	seconds, err := s.toClipboard(c, this, text, true)
	return seconds, s.fail(c, err)
}

// toClipboard copies text, unless something else was to be copied since, or c is
// no longer the session. It returns after how many seconds it is cleared, which
// is never for what is no secret.
func (s *Service) toClipboard(c *connection, this int64, text string, secret bool) (int, error) {
	s.copying.Lock()
	defer s.copying.Unlock()
	if this != s.copies.Load() {
		return 0, errors.New("you have copied something else since") // and that was faster
	}
	if now, _ := s.current(); now != c {
		return 0, errors.New("you have signed out since, or changed the tenant")
	}
	seconds := 0
	if secret {
		seconds = s.o.Store.Get().ClipboardSeconds
	}
	return seconds, s.o.Clipboard.Copy(text, time.Duration(seconds)*time.Second)
}

// CopyAddress puts the address of an item on the clipboard, or that of one of
// its versions if version is not empty. As a reference it is what the settings
// of an App Service take in place of a secret's value. Without a kind and a
// name it is the address of the vault itself. An address is no secret, so no
// timer clears it, and no vault is asked for it: the item is one that a list
// of the vault has had, or that was made here.
func (s *Service) CopyAddress(ctx context.Context, vault string, kind azure.Kind, name, version string, reference bool) error {
	this := s.copies.Add(1) // before anything that can wait, as for a secret
	c, err := s.with(ctx, vault)
	if err != nil {
		return err
	}
	if kind == "" && name == "" && version == "" && !reference {
		address, err := azure.VaultURL(vault)
		if err != nil {
			return s.fail(c, err)
		}
		_, err = s.toClipboard(c, this, address, false)
		return s.fail(c, err)
	}
	address, err := azure.ItemURL(vault, kind, name)
	if err == nil {
		err = azure.CheckItem(name, version)
	}
	if err == nil && reference && kind != azure.Secret {
		err = errors.New("only a secret has a reference for an App Service")
	}
	if err == nil && !c.knows(vault, kind, name) {
		err = fmt.Errorf("%s has no %s with the name %s, as far as its lists have said", vault, kind, name)
	}
	if err != nil {
		return s.fail(c, err)
	}
	if version != "" {
		address += "/" + version
	}
	if reference {
		address = "@Microsoft.KeyVault(SecretUri=" + address + ")"
	}
	_, err = s.toClipboard(c, this, address, false)
	return s.fail(c, err)
}

// CopyName puts the name of an item on the clipboard, or that of the vault if
// there is no kind and no name. Like an address it is no secret, and no vault
// is asked for it. The window does not choose what is written: an item's name
// is one that a list of the vault has had, or that was made here, and the
// vault's is spelled as Azure does.
func (s *Service) CopyName(ctx context.Context, vault string, kind azure.Kind, name string) error {
	this := s.copies.Add(1) // before anything that can wait, as for a secret
	c, err := s.with(ctx, vault)
	if err != nil {
		return err
	}
	text := c.spelled(vault)
	if kind != "" || name != "" {
		text = name
		// ItemURL is asked because it checks the kind and the name.
		if _, err = azure.ItemURL(vault, kind, name); err == nil && !c.knows(vault, kind, name) {
			err = fmt.Errorf("%s has no %s with the name %s, as far as its lists have said", vault, kind, name)
		}
		if err != nil {
			return s.fail(c, err)
		}
	}
	_, err = s.toClipboard(c, this, text, false)
	return s.fail(c, err)
}

// OnClipboard tells whether what was copied last is still there.
func (s *Service) OnClipboard() bool { return s.o.Clipboard.Holds() }

// ClearClipboard removes a copied secret right away.
func (s *Service) ClearClipboard() error { return s.fail(nil, s.o.Clipboard.Flush()) }

func (s *Service) KeyDetails(ctx context.Context, vault, name, version string) (azure.KeyInfo, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return azure.KeyInfo{}, err
	}
	info, err := c.azure.KeyDetails(ctx, vault, name, version)
	return info, s.fail(c, err)
}

func (s *Service) CertificateDetails(ctx context.Context, vault, name, version string) (azure.CertificateInfo, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return azure.CertificateInfo{}, err
	}
	info, err := c.azure.CertificateDetails(ctx, vault, name, version)
	return info, s.fail(c, err)
}

// OpenPortal shows an item in the Azure portal, or a listed vault if kind is
// empty. Where a vault is in the portal is what Azure's list says of it: see
// located.
func (s *Service) OpenPortal(ctx context.Context, vault string, kind azure.Kind, name string) error {
	c, err := s.with(ctx, vault)
	if err != nil {
		return err
	}
	link := "https://portal.azure.com/#@" + string(c.session.Tenant)
	if kind != "" {
		item, err := azure.ItemURL(vault, kind, name)
		if err != nil {
			return s.fail(c, err)
		}
		k := string(kind)
		return s.fail(c, s.o.OpenURL(link+"/asset/Microsoft_Azure_KeyVault/"+strings.ToUpper(k[:1])+k[1:]+"/"+item))
	}
	v, ok, err := s.located(ctx, c, vault, fmt.Sprintf("Strongroom does not know where %q is in the portal", vault))
	if err != nil {
		return err
	}
	if !ok {
		return s.fail(c, fmt.Errorf("%q is not one of the listed vaults", vault))
	}
	return s.fail(c, s.o.OpenURL(link+"/resource"+v.Path()))
}

// located finds the vault in Azure's list for what only shows what the list
// says of it, or reads at the place that the list gives: how the vault is set
// up, where it is in the portal, its subscription for a terminal, and the
// roles that the user could activate. Whoever has opened a vault before
// reaches it without a list, so the session may have none yet, or none with
// the vault. Then the call waits for the list as where says, and it is false
// only after a whole list without the vault. Where no list has come, the
// window hears that, and what Strongroom cannot do for it, which is what so
// says, with the reason as it was. What the user can do something about in
// the session is told as just that, and the window offers it: who has to
// sign in, here or in another tenant, an Azure CLI that is gone, and one
// that has another user by now.
func (s *Service) located(ctx context.Context, c *connection, vault, so string) (azure.Vault, bool, error) {
	v, ok, err := c.where(ctx, vault)
	if err == nil {
		return v, ok, nil
	}
	p := s.explain(c, err, "")
	switch p.Reason {
	case azure.SignIn, azure.WrongTenant, azure.NoCLI, azure.OtherUser:
	default:
		p.Message = "Azure's list of your vaults did not come, so " + so + ": " + p.Message
	}
	return azure.Vault{}, false, failure{p}
}

// Protection says how a vault is set up to keep what is in it. Strongroom
// shows that and changes none of it.
func (s *Service) Protection(ctx context.Context, vault string) (azure.Protection, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return azure.Protection{}, err
	}
	v, ok, err := s.located(ctx, c, vault, fmt.Sprintf("Strongroom cannot tell how %q is set up", vault))
	if err != nil {
		return azure.Protection{}, err
	}
	if !ok {
		return azure.Protection{}, s.fail(c, fmt.Errorf("Azure does not list %q among your vaults, so it does not say how it is set up", vault))
	}
	now, err := c.azure.Protection(ctx, v)
	return now, s.fail(c, err)
}

// What Microsoft advises on the parts of a vault's protection.
var advice = map[string]string{
	"softDelete":      "https://learn.microsoft.com/azure/key-vault/general/soft-delete-overview",
	"purgeProtection": "https://learn.microsoft.com/azure/key-vault/general/soft-delete-overview#purge-protection",
	"roles":           "https://learn.microsoft.com/azure/key-vault/general/rbac-access-policy",
	"network":         "https://learn.microsoft.com/azure/key-vault/general/network-security",
}

// OpenAdvice shows Microsoft's advice on one of these in the user's browser.
// The window names which, and never an address.
func (s *Service) OpenAdvice(topic string) error {
	link, ok := advice[topic]
	if !ok {
		return s.fail(nil, fmt.Errorf("there is no advice on %q", topic))
	}
	return s.fail(nil, s.o.OpenURL(link))
}
