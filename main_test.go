package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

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
