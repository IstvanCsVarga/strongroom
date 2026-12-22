// Package store keeps user preferences in a JSON file. It never holds secrets.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/IstvanCsVarga/strongroom/internal/policy"
)

type Settings struct {
	// SignIn is how to sign in at the next start: cli, browser, SignedOut to
	// not try, or empty if the user never has.
	SignIn           string `json:"signIn"`
	TenantID         string `json:"tenantId"`
	Theme            string `json:"theme"`            // one of Themes
	ClipboardSeconds int    `json:"clipboardSeconds"` // 0 means never clear it
	// Pins are vault names. Azure makes sure a name exists only once.
	Pins []string `json:"pins"`
	// Folded are the subscriptions whose vaults the list of vaults leaves out,
	// by the ID of their tenant.
	Folded map[string][]string `json:"folded"`
	// Columns are those of a vault's list after the name, in their order.
	Columns []string `json:"columns"`
	// PaneWidths and ColumnWidths are how wide the user has made the panes of
	// the window and the columns of the lists, in pixels. What is not there is as
	// wide as it is by itself. A column that is not shown keeps its width.
	PaneWidths   map[string]int `json:"paneWidths"`
	ColumnWidths map[string]int `json:"columnWidths"`
	// Opened are vaults that Azure does not list and that the user still wanted
	// to open. The window cannot add to them.
	Opened []string `json:"opened"`
	// Account identifies the browser sign-in to resume. It contains no tokens.
	Account json.RawMessage `json:"account,omitempty"`
	// AppID and AppTenant are the app that the browser sign-in uses, if it is
	// not the Azure CLI.
	AppID     string `json:"appId,omitempty"`
	AppTenant string `json:"appTenant,omitempty"`
	Updates   string `json:"updates"` // one of Updates
	// Tried is the version that Strongroom last changed to, or tried to.
	Tried string `json:"tried,omitempty"`
}

const SignedOut = "none"

// MaxClipboardSeconds is the longest a secret can be set to stay, other than
// forever.
const MaxClipboardSeconds = 3600

// MaxFolded is how many folded subscriptions are kept for a tenant. Each one
// takes a click, so nobody gets there by hand.
const MaxFolded = 500

var Themes = []string{"system", "light", "dark"}

// Columns are all that the list of a vault can have besides the name.
var Columns = []string{"expires", "updated", "created", "type", "tags"}

// PaneLimits are the narrowest and the widest that the list of vaults and the
// details of an item can be, in pixels. The window also keeps them from taking
// the room of the list between them, which only it can measure.
var PaneLimits = map[string][2]int{"sidebar": {200, 480}, "details": {300, 2000}}

// ColumnLimits are the same for each of Columns. At its narrowest, the heading
// of a column still reads.
var ColumnLimits = map[string][2]int{"expires": {80, 480}, "updated": {88, 480}, "created": {88, 480}, "type": {116, 480}, "tags": {64, 480}}

// What to do about a newer version: install it without asking, tell the user, or
// never look for one.
const (
	InstallUpdates = "install"
	TellUpdates    = "tell"
	NoUpdates      = "off"
)

var Updates = []string{InstallUpdates, TellUpdates, NoUpdates}

type Store struct {
	path  string
	rules policy.Rules // of the organization
	mu    sync.Mutex
	s     Settings // as the user has chosen them
}

// Open reads settings from path, or starts from defaults if there are none. An
// unreadable file is moved aside rather than overwritten. The store can be used
// even if there is an error.
func Open(path string) (*Store, error) { return OpenUnder(path, policy.Rules{}) }

// OpenUnder does that on a computer whose organization has set rules. Get
// keeps to them, whatever the file says, so that nothing which asks for the
// settings can forget a rule.
func OpenUnder(path string, rules policy.Rules) (*Store, error) {
	st := &Store{path: path, rules: rules, s: defaults()}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	s := defaults()
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err == nil {
		st.s = repair(s)
		return st, nil
	}
	bad := path + ".bad"
	for n := 2; ; n++ {
		if _, err := os.Lstat(bad); err != nil {
			break
		}
		bad = fmt.Sprintf("%s.bad%d", path, n)
	}
	if moved := os.Rename(path, bad); moved != nil {
		return st, fmt.Errorf("the settings could not be read: %w", errors.Join(err, moved))
	}
	return st, fmt.Errorf("the settings could not be read, so they were moved to %s: %w", bad, err)
}

// repair replaces values that mean nothing with defaults.
func repair(s Settings) Settings {
	d := defaults()
	if !slices.Contains(Themes, s.Theme) {
		s.Theme = d.Theme
	}
	if s.ClipboardSeconds < 0 || s.ClipboardSeconds > MaxClipboardSeconds {
		s.ClipboardSeconds = d.ClipboardSeconds
	}
	if !slices.Contains([]string{"cli", "browser", SignedOut}, s.SignIn) {
		s.SignIn = d.SignIn
	}
	if !slices.Contains(Updates, s.Updates) {
		s.Updates = d.Updates
	}
	if s.Pins == nil {
		s.Pins = d.Pins
	}
	if s.Columns == nil {
		s.Columns = d.Columns
	}
	for i := len(s.Columns) - 1; i >= 0; i-- {
		if !slices.Contains(Columns, s.Columns[i]) || slices.Contains(s.Columns[:i], s.Columns[i]) {
			s.Columns = slices.Delete(s.Columns, i, i+1)
		}
	}
	if s.Opened == nil {
		s.Opened = d.Opened
	}
	maps.DeleteFunc(s.PaneWidths, func(pane string, width int) bool { return !Fits(PaneLimits, pane, width) })
	maps.DeleteFunc(s.ColumnWidths, func(column string, width int) bool { return !Fits(ColumnLimits, column, width) })
	return s
}

// Fits says whether limits have something of that name, and let it be that wide.
func Fits(limits map[string][2]int, name string, width int) bool {
	l, ok := limits[name]
	return ok && width >= l[0] && width <= l[1]
}

func defaults() Settings {
	return Settings{Theme: "system", ClipboardSeconds: 30, Updates: TellUpdates, Pins: []string{}, Columns: []string{"expires", "updated"}, Opened: []string{}}
}

// Get returns the settings that count: what the user has chosen, as far as
// the organization's rules allow it.
func (st *Store) Get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	return within(st.rules, clone(st.s))
}

// Rules are what the organization has set on this computer. They are read at
// the start, and never change.
func (st *Store) Rules() policy.Rules { return st.rules }

// Allows tells whether the rules leave a choice about newer versions as it is.
func (st *Store) Allows(updates string) bool {
	return within(st.rules, Settings{Updates: updates}).Updates == updates
}

// within returns what is left of the user's settings under rules. A rule only
// takes away: it never switches on what the user has switched off, and never
// makes a time longer.
func within(rules policy.Rules, s Settings) Settings {
	if rules.App {
		s.AppID, s.AppTenant = rules.AppID, rules.AppTenant
	}
	switch rules.Updates {
	case "":
	case policy.Tell:
		if s.Updates == InstallUpdates {
			s.Updates = TellUpdates
		}
	default:
		s.Updates = NoUpdates
	}
	// Never is longer than every time.
	if most := rules.ClipboardSeconds; most > 0 && (s.ClipboardSeconds == 0 || s.ClipboardSeconds > most) {
		s.ClipboardSeconds = most
	}
	return s
}

// Update applies change to what the user has chosen, and writes the result to
// disk.
func (st *Store) Update(change func(*Settings)) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	next := clone(st.s)
	change(&next)
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(st.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Write then rename, so a crash can't leave half a file. Without the sync, a
	// power cut can still leave an empty one.
	tmp, err := os.CreateTemp(dir, "settings-*.tmp") // only this user can read it
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // if it still has that name
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), st.path); err != nil {
		return err
	}
	st.s = next
	return nil
}

// SetPinned adds or removes a vault.
func (st *Store) SetPinned(vault string, pinned bool) error {
	return st.Update(func(s *Settings) {
		s.Pins = slices.DeleteFunc(s.Pins, func(p string) bool { return strings.EqualFold(p, vault) })
		if pinned {
			s.Pins = append(s.Pins, vault)
		}
	})
}

// SetFolded adds or removes a subscription of a tenant. Of more than MaxFolded,
// it drops the ones that were added first.
func (st *Store) SetFolded(tenant, subscription string, folded bool) error {
	return st.Update(func(s *Settings) {
		list := slices.DeleteFunc(s.Folded[tenant], func(f string) bool { return strings.EqualFold(f, subscription) })
		if folded {
			list = append(list, subscription)
		}
		if len(list) == 0 {
			delete(s.Folded, tenant)
			return
		}
		s.Folded[tenant] = list[max(0, len(list)-MaxFolded):]
	})
}

// SetPaneWidth keeps how wide a pane is. 0 is for as wide as it is by itself.
func (st *Store) SetPaneWidth(pane string, width int) error {
	return st.Update(func(s *Settings) { set(s.PaneWidths, pane, width) })
}

// SetColumnWidth does the same for a column.
func (st *Store) SetColumnWidth(column string, width int) error {
	return st.Update(func(s *Settings) { set(s.ColumnWidths, column, width) })
}

func set(widths map[string]int, name string, width int) {
	if width == 0 {
		delete(widths, name)
		return
	}
	widths[name] = width
}

func clone(s Settings) Settings {
	s.Pins = append([]string{}, s.Pins...)
	s.Columns = append([]string{}, s.Columns...)
	s.Opened = append([]string{}, s.Opened...)
	folded := make(map[string][]string, len(s.Folded))
	for tenant, subscriptions := range s.Folded {
		folded[tenant] = slices.Clone(subscriptions)
	}
	s.Folded = folded
	s.PaneWidths = maps.Collect(maps.All(s.PaneWidths))
	s.ColumnWidths = maps.Collect(maps.All(s.ColumnWidths))
	s.Account = slices.Clone(s.Account)
	return s
}
