package main

import (
	"cmp"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// The server tag makes Wails serve the app to everyone who can reach the port.
func TestServerModeNeedsTheDemo(t *testing.T) {
	out, err := exec.Command("go", "build", "-buildvcs=false", "-tags", "server", "-o", os.DevNull, ".").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the_server_tag_needs_the_demo_tag") {
		t.Errorf("building with the server tag gave %v and\n%s", err, out)
	}
}

// The vaults of the demo are made up. In a terminal for one, the user's own az
// would ask whoever has that name in the real Azure. And with the server tag,
// whoever can reach the port uses the page, from any computer: a terminal would
// open on this one, in front of somebody else. So a demo has nothing that
// starts a terminal, and a file that asks for it does not compile.
func TestTheDemoCannotOpenATerminal(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, tt := range map[string]struct{ at, says, missing string }{
		// The window's way to a terminal.
		"Open": {"internal/terminal/asks/asks.go", "package asks\n\nimport \"github.com/IstvanCsVarga/strongroom/internal/terminal\"\n\nvar _ = terminal.Open\n", "undefined: terminal.Open"},
		// What runs the program.
		"start": {"internal/terminal/asks.go", "package terminal\n\nvar _ = start\n", "undefined: start"},
	} {
		file, overlay := filepath.Join(dir, name+".go"), filepath.Join(dir, name+".json")
		replace, err := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(root, filepath.FromSlash(tt.at)): file}})
		if err != nil {
			t.Fatal(err)
		}
		if err := cmp.Or(os.WriteFile(file, []byte(tt.says), 0o600), os.WriteFile(overlay, replace, 0o600)); err != nil {
			t.Fatal(err)
		}
		build := func(tags string) (string, error) {
			out, err := exec.Command("go", "build", "-buildvcs=false", "-tags", tags, "-overlay", overlay, "./"+path.Dir(tt.at)).CombinedOutput()
			return string(out), err
		}
		// Nothing is wrong with the file itself: Strongroom for real vaults has both.
		if out, err := build(""); err != nil {
			t.Errorf("%s: without a tag it gave %v and\n%s", name, err, out)
		}
		for _, tags := range []string{"demo", "demo production", "server demo"} {
			if out, err := build(tags); err == nil || !strings.Contains(out, tt.missing) {
				t.Errorf("%s: with the tags %q it gave %v and\n%s", name, tags, err, out)
			}
		}
	}
}

// The button for a terminal calls what main gives the service. Without it,
// the button would end Strongroom.
func TestTheServiceGetsWhatOpensATerminal(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	given := false
	ast.Inspect(file, func(n ast.Node) bool {
		if set, ok := n.(*ast.AssignStmt); ok && len(set.Lhs) == 1 && len(set.Rhs) == 1 {
			to, _ := set.Lhs[0].(*ast.SelectorExpr)
			what, _ := set.Rhs[0].(*ast.Ident)
			given = given || to != nil && what != nil && to.Sel.Name == "OpenTerminal" && what.Name == "openTerminal"
		}
		return true
	})
	if !given {
		t.Error("main.go does not give the service openTerminal")
	}
}

// The standard logger writes nothing in Strongroom: see internal/egress. So
// what Strongroom itself has to say on the terminal goes through a logger
// that it has made. Through the standard one, nobody would see it.
func TestNothingIsSaidThroughTheStandardLogger(t *testing.T) {
	err := filepath.WalkDir(".", func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if at != "." && filepath.ToSlash(at) != "internal" && !strings.HasPrefix(filepath.ToSlash(at), "internal/") {
				return filepath.SkipDir // the page, and the tools that build
			}
			return nil
		}
		if !strings.HasSuffix(at, ".go") || strings.HasSuffix(at, "_test.go") {
			return nil
		}
		files := token.NewFileSet()
		file, err := parser.ParseFile(files, at, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if use, ok := n.(*ast.SelectorExpr); ok {
				of, _ := use.X.(*ast.Ident)
				if of != nil && of.Name == "log" && use.Sel.Name != "New" && use.Sel.Name != "SetOutput" {
					t.Errorf("%s uses log.%s", files.Position(use.Pos()), use.Sel.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// What the web view of Windows leaves behind must not follow the user around,
// and whoever removes the app has to find it.
func TestWhereTheWebViewKeepsItsFiles(t *testing.T) {
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	own, demo := webData(false), webData(true)
	if own != filepath.Join(dir, "Strongroom", "WebView2") || demo != filepath.Join(dir, "Strongroom demo", "WebView2") {
		t.Errorf("got %q and %q", own, demo)
	}
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, "")
	}
	if got := webData(false); got != "" {
		t.Errorf("without a place for it: %q, want Wails' own choice", got)
	}
}

// A window that is white for a moment hurts the eyes at night.
func TestTheWindowStartsInItsOwnColour(t *testing.T) {
	white, black := application.NewRGB(0xff, 0xff, 0xff), application.NewRGB(0x15, 0x19, 0x1a)
	for _, tt := range []struct {
		theme string
		dark  bool // the system
		want  application.RGBA
	}{
		{"system", false, white}, {"system", true, black},
		{"light", true, white}, {"dark", false, black},
	} {
		if got := windowOptions(isDark(tt.theme, tt.dark)).BackgroundColour; got != tt.want {
			t.Errorf("%s, system dark %v: got %v, want %v", tt.theme, tt.dark, got, tt.want)
		}
	}
	// The page paints over it, so both have to be the same.
	css, err := os.ReadFile("frontend/src/style.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, colour := range []string{"--bg: #ffffff;", "--bg: #15191a;"} {
		if !strings.Contains(string(css), colour) {
			t.Errorf("the page has no %q", colour)
		}
	}
}

// WebView2 can fill in a form with what was typed into one before, and can
// offer to save a password. The dialog for an import has a field for the
// password of a file. Wails switches both as the options of the window say,
// and these say no, whichever colour the window has.
func TestTheWindowKeepsNothingThatIsTypedIntoAForm(t *testing.T) {
	for _, dark := range []bool{false, true} {
		if on := windowOptions(dark).Windows; on.GeneralAutofillEnabled || on.PasswordAutosaveEnabled {
			t.Errorf("dark %v: filling in forms is %v, and saving passwords is %v", dark, on.GeneralAutofillEnabled, on.PasswordAutosaveEnabled)
		}
	}
}

// The dialog for a new key says what such a key can be used for, before Go's
// question says it. Both have to say what Azure is asked for.
func TestThePageSaysWhatANewKeyCanBeUsedFor(t *testing.T) {
	page, err := os.ReadFile("frontend/src/KeyDialog.tsx")
	if err != nil {
		t.Fatal(err)
	}
	list := func(kind string) string { return `"` + strings.Join(azure.Operations(kind), `", "`) + `"` }
	want := "const uses = {\n  RSA: [" + list("RSA") + "],\n  EC: [" + list("EC") + "],\n};\n"
	// Windows checks files out with its own line breaks.
	if !strings.Contains(strings.ReplaceAll(string(page), "\r\n", "\n"), want) {
		t.Errorf("the page does not say\n%s", want)
	}
}

// The page keeps an edge within the limits that it has for each pane and
// column, and Go refuses a width outside its own. With two sets of them an
// edge would stop short of what Go takes, or go on to what Go refuses.
func TestThePageHasTheLimitsOfGo(t *testing.T) {
	find := func(pattern, in string) [][]string {
		found := regexp.MustCompile(pattern).FindAllStringSubmatch(in, -1)
		if found == nil {
			t.Fatalf("the page has nothing like %s", pattern)
		}
		return found
	}
	number := func(digits string) int {
		n, err := strconv.Atoi(digits)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	panes := map[string][2]int{}
	for _, pane := range find(`(\w+): \[(\d+), (\d+)\]`, find(`(?m)^export const sizes = .*$`, pageSource(t, "Edge.tsx"))[0][0]) {
		panes[pane[1]] = [2]int{number(pane[2]), number(pane[3])}
	}
	if !maps.Equal(panes, store.PaneLimits) {
		t.Errorf("the page keeps the panes within %v, and Go within %v", panes, store.PaneLimits)
	}

	widest := number(find(`(?m)^const widest = (\d+);`, pageSource(t, "Table.tsx"))[0][1])
	columns := map[string][2]int{}
	for _, column := range find(`(?m)^  (\w+): \{ label: .*\bleast: (\d+),`, pageSource(t, "items.ts")) {
		columns[column[1]] = [2]int{number(column[2]), widest}
	}
	if !maps.Equal(columns, store.ColumnLimits) {
		t.Errorf("the page keeps the columns within %v, and Go within %v", columns, store.ColumnLimits)
	}
}

// High contrast takes the colours of the page away, and with them the line
// that shows which edge the pointer or the keyboard has hold of. A colour of
// the system is the only one that stays.
func TestAnEdgeShowsInHighContrast(t *testing.T) {
	_, forced, found := strings.Cut(pageSource(t, "style.css"), "\n@media (forced-colors: active) {\n")
	forced, _, _ = strings.Cut(forced, "\n}\n")
	rule := `
  .edge:hover::after,
  .edge:focus-visible::after,
  .edge[data-dragged]::after {
    forced-color-adjust: none;
    background: Highlight;
  }
`
	if !found || !strings.Contains(forced+"\n", rule) {
		t.Errorf("in high contrast the page has no%s", rule)
	}
}

// What the filter is set to is above the list of vaults, and takes its room
// from that list. With many choices nothing would be left of the list, and the
// tenant and the settings below it would be out of the window. So the labels
// take three rows and a half at most, and scroll beyond that.
func TestTheLabelsOfTheFilterLeaveRoomForTheList(t *testing.T) {
	_, rule, found := strings.Cut(pageSource(t, "style.css"), "\n.chosen {\n")
	rule, _, _ = strings.Cut(rule, "\n}\n")
	for _, line := range []string{"  max-height: 85px;", "  overflow: auto;"} {
		if !found || !strings.Contains(rule, line) {
			t.Errorf("the labels of the filter have no %q", strings.TrimSpace(line))
		}
	}
}

// Whoever made a file has chosen its name, and Go lets a name of 255
// characters through. The dialog for an import shows it in an element of the
// class file. The tests of the page lay nothing out, so they only see that
// class. This reads what it tells the browser: the name stays on one line,
// and what does not fit there is cut, so no name makes the dialog wider or
// taller. The line beside the buttons of a dialog can have the name of a key
// or a certificate, or how the name of a file begins, and neither needs to
// have a space: it goes on in the next line wherever its room ends.
func TestTheNameOfAChosenFileStaysOnItsLine(t *testing.T) {
	css := pageSource(t, "style.css")
	for selector, lines := range map[string][]string{
		".file":             {"  display: flex;"},
		".file bdi":         {"  min-width: 0;", "  overflow: hidden;", "  text-overflow: ellipsis;", "  white-space: nowrap;"},
		"form > .buttons p": {"  overflow-wrap: anywhere;"},
	} {
		_, rule, found := strings.Cut(css, "\n"+selector+" {\n")
		rule, _, _ = strings.Cut(rule, "\n}\n")
		for _, line := range lines {
			if !found || !strings.Contains(rule+"\n", line+"\n") {
				t.Errorf("%s has no %q", selector, strings.TrimSpace(line))
			}
		}
	}
}

// pageSource reads a file of the page with plain line ends. On Windows git
// checks them out with others.
func pageSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("frontend", "src", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// Only our installer brings the web view. Whoever has the app from the
// Microsoft Store would install it again in vain.
func TestWithoutTheWebView(t *testing.T) {
	ours, store := withoutWebView(false), withoutWebView(true)
	if !strings.Contains(ours, "Install Strongroom again") || strings.Contains(store, "Install Strongroom again") || !strings.Contains(store, "microsoft.com") {
		t.Errorf("got %q and for the Store %q", ours, store)
	}
}

// A signal asks Strongroom to quit, as the menu does, and it may say no while
// secrets are on their way. So the next signal has to ask again.
func TestEverySignalAsksToQuit(t *testing.T) {
	signals, over := make(chan os.Signal), make(chan struct{})
	asked := 0
	go func() {
		quitOn(signals, func() { asked++ })
		close(over)
	}()
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, os.Interrupt} {
		select {
		case signals <- s:
		case <-over:
		}
	}
	close(signals)
	<-over
	if asked != 3 {
		t.Errorf("asked to quit %d times after 3 signals", asked)
	}
}

// What the app does last is asked for when Wails quits, and again when the loop
// of the window has ended. It happens once: a new version is not to be
// installed twice.
func TestTheEndComesOnce(t *testing.T) {
	ended := 0
	end := once(func() { ended++ })
	if ended != 0 {
		t.Error("it has ended before anybody asked")
	}
	end()
	end()
	if ended != 1 {
		t.Errorf("it has ended %d times", ended)
	}
}
