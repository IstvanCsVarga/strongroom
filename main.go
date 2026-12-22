// Strongroom is a desktop app for Azure Key Vault.
package main

import (
	"embed"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/clipboard"
)

//go:embed all:frontend/dist
var files embed.FS

var version = "dev" // set by the release build

// stderr is for what Strongroom itself has to say on the terminal. The
// standard logger writes nothing: see internal/egress.
var stderr = log.New(os.Stderr, "", 0)

func main() {
	o, err := backend()
	if err != nil {
		stderr.Fatal(err)
	}
	if err := run(o, files, newBoard()); err != nil {
		stderr.Fatal(err)
	}
}

// run shows page in the window until the user quits.
func run(o app.Options, page fs.FS, board clipboard.Board) error {
	id := "io.github.istvancsvarga.strongroom"
	if o.Demo {
		id += ".demo"
	}
	var wails *application.App
	var window *application.WebviewWindow
	o.Clipboard, o.Version = clipboard.New(board), version
	o.Quit = func() { wails.Quit() }
	o.OpenURL = func(link string) error { return wails.Browser.OpenURL(link) }
	o.OpenTerminal = openTerminal
	o.Confirm = func(q app.Question) bool { return confirm(wails, window, q) }
	o.SavePath = func(title, name string) (string, error) { return savePath(wails, window, title, name) }
	o.OpenPath = func(title string, ext ...string) (string, error) { return openPath(wails, window, title, ext...) }
	// showTheme also says whether it is dark. On Linux it has to ask the desktop.
	var showing sync.Mutex
	showTheme := func() (dark bool) {
		showing.Lock() // so that the last one counts
		defer showing.Unlock()
		theme := o.Store.Get().Theme
		dark = isDark(theme, wails.Env.IsDarkMode())
		application.InvokeSync(func() { setTheme(window, theme, dark) })
		return dark
	}
	o.ShowTheme = func() { showTheme() }
	service := app.New(o)
	last := once(o.Close)

	wails = application.New(application.Options{
		Name:        "Strongroom",
		Description: "A desktop app for Azure Key Vault",
		Logger:      logger(),
		Services:    []application.Service{application.NewService(service)},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(page),
			Middleware: protect,
		},
		// Two copies would undo each other's changes, and one could bring back
		// the tokens that the other has just deleted.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: id,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					window.Restore()
					window.Focus()
				}
			},
		},
		// Wails hears the first signal and no other. See quitOn.
		DisableDefaultSignalHandler: true,
		// Quitting would cut off a secret that is on its way to Azure.
		ShouldQuit: func() bool { return app.MayQuit(service) },
		OnShutdown: last,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Linux:      application.LinuxOptions{ApplicationID: id}, // also the name of its icon
		Windows: application.WindowsOptions{
			WebviewUserDataPath: webData(o.Demo),
			// The page and its calls never leave the app, so the web view needs
			// no address. WebRTC could do without one, but then needs UDP.
			AdditionalBrowserArgs: []string{`--host-resolver-rules="MAP * ~NOTFOUND"`, "--webrtc-ip-handling-policy=disable_non_proxied_udp"},
		},
	})
	if runtime.GOOS == "darwin" {
		wails.Menu.SetApplicationMenu(menu(wails))
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go quitOn(signals, wails.Quit)

	// Wails would show windows made now in no particular order with the rest.
	wails.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		// Wails would only print that, where nobody sees it.
		if runtime.GOOS == "windows" && wails.Env.Info().PlatformInfo["WebView2"] == "" {
			wails.Dialog.Error().SetTitle("Strongroom cannot start").
				SetMessage(withoutWebView(o.FromStore)).Show()
			wails.Quit()
			return
		}
		if err := application.InvokeSyncWithError(refuseNavigation); err != nil {
			stderr.Fatal(err)
		}
		window = wails.Window.NewWithOptions(windowOptions(showTheme()))
		// Closing the window quits as well, and on Windows Wails does not ask
		// ShouldQuit then.
		window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			if !app.MayQuit(service) {
				e.Cancel()
			}
		})
	})
	wails.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) { showTheme() })
	err := wails.Run()
	last()
	return err
}

// quitOn asks to quit for each signal that comes, as the menu does. Strongroom
// may say no while secrets are on their way, so the next one has to ask again.
func quitOn(signals <-chan os.Signal, quit func()) {
	for range signals {
		quit()
	}
}

// once makes it safe to ask twice for what the app does last. Wails asks for
// it when it quits, and run asks when the loop of the window has ended. On
// Windows that loop ends by itself when the last window has closed, and Wails
// does not ask then. Elsewhere both ask, and a new version is not to be
// installed twice.
func once(last func()) func() { return sync.OnceFunc(last) }

// withoutWebView says what to do if Windows has no WebView2. Our installer
// brings it, the package of the Microsoft Store does not.
func withoutWebView(fromStore bool) string {
	missing := "It needs WebView2 from Microsoft, which is missing on this computer. "
	if fromStore {
		return missing + "Microsoft has it at developer.microsoft.com/microsoft-edge/webview2."
	}
	return missing + "Install Strongroom again to get it."
}

// webData is where the web view of Windows keeps its files. Its usual place
// would follow the user to other computers.
func webData(demo bool) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	if demo {
		return filepath.Join(dir, "Strongroom demo", "WebView2")
	}
	return filepath.Join(dir, "Strongroom", "WebView2")
}

// isDark takes the user's theme and whether the system is dark.
func isDark(theme string, system bool) bool { return theme == "dark" || theme == "system" && system }

func windowOptions(dark bool) application.WebviewWindowOptions {
	// Seen until the page has drawn itself, so the same as --bg in its style.
	background, titleBar := application.NewRGB(0xff, 0xff, 0xff), application.Light
	if dark {
		background, titleBar = application.NewRGB(0x15, 0x19, 0x1a), application.Dark
	}
	denied := map[application.PermissionType]application.Permission{}
	for p := application.PermissionMicrophone; p <= application.PermissionClipboardRead; p++ {
		denied[p] = application.PermissionDeny
	}
	return application.WebviewWindowOptions{
		Title:     "Strongroom",
		Width:     1240,
		Height:    780,
		MinWidth:  820,
		MinHeight: 520,
		// The page says where the window can be dragged.
		Mac:              application.MacWindow{TitleBar: application.MacTitleBarHiddenInset},
		Windows:          application.WindowsWindow{Theme: titleBar},
		BackgroundColour: background,
		Permissions:      denied,
		// macOS has its own shortcuts for this in the menu.
		KeyBindings: map[string]func(application.Window){
			"Ctrl+=": func(w application.Window) { w.ZoomIn() },
			"Ctrl+-": func(w application.Window) { w.ZoomOut() },
			"Ctrl+0": func(w application.Window) { w.ZoomReset() },
		},
		URL: "/",
	}
}

// menu is what macOS shows at the top of the screen. The usual one of Wails
// has entries that reload the page and that leave it for a website. On Linux it
// would be in the window, and its shortcuts would keep keys from the page: the
// one to delete, and Ctrl+W, which would close the window instead of a tab.
func menu(wails *application.App) *application.Menu {
	m := wails.NewMenu()
	m.AddRole(application.AppMenu)
	m.AddRole(application.EditMenu)
	view := m.AddSubmenu("View")
	view.AddRole(application.ResetZoom)
	view.AddRole(application.ZoomIn)
	view.AddRole(application.ZoomOut)
	view.AddSeparator()
	view.AddRole(application.ToggleFullscreen)
	m.AddRole(application.WindowMenu)
	return m
}

// logger leaves out what Wails logs at lower levels: every call from the page
// with its result, so secrets too.
func logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
}
