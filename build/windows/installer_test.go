//go:build windows

// Package installer tries the installer. It installs the app, starts it, and
// removes it with everything that it has stored, so it needs a computer on
// which nobody uses Strongroom.
package installer

import (
	"debug/pe"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	entry = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Strongroom`
	web   = `Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
)

func TestInstaller(t *testing.T) {
	setup := os.Getenv("STRONGROOM_SETUP")
	if setup == "" {
		t.Skip("STRONGROOM_SETUP does not say where the installer is")
	}
	local, roaming := os.Getenv("LocalAppData"), os.Getenv("AppData")
	folder := filepath.Join(local, "Programs", "Strongroom")
	program := filepath.Join(folder, "strongroom.exe")
	webData := filepath.Join(local, "Strongroom", "WebView2", "EBWebView")
	link := filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", "Strongroom.lnk")

	t.Logf("WebView2 before: %q", version(web))
	// fails makes it impossible to write a file, as if the disk was full.
	fails := func(what, file string) {
		t.Helper()
		obstacle := filepath.Join(folder, file+".new")
		if err := os.MkdirAll(obstacle, 0o700); err != nil {
			t.Fatal(err)
		}
		if code := run(t, setup, "/S"); code != 2 {
			t.Errorf("%s ended with %d, want 2", what, code)
		}
		if err := os.Remove(obstacle); err != nil {
			t.Error(err)
		}
	}
	fails("an installation that cannot work", "uninstall.exe")
	if left, _ := os.ReadDir(folder); len(left) > 0 || exists(link) || registered() {
		t.Errorf("an installation has failed and left %v", left)
	}
	if code := run(t, setup, "/S"); code != 0 {
		t.Fatalf("the installer ended with %d", code)
	}
	t.Logf("WebView2 after: %q", version(web))
	for _, path := range []string{program, link, filepath.Join(folder, "LICENSE.txt"), filepath.Join(folder, "THIRD-PARTY-NOTICES.txt")} {
		if !exists(path) {
			t.Errorf("did not install %s", path)
		}
	}
	if !registered() {
		t.Error("Windows does not list the app")
	}
	checkProgram(t, program)

	// While nobody has signed in, the page starts by asking for the session of
	// az. This az shows that the page has loaded and can talk to the program.
	az := t.TempDir()
	write(t, filepath.Join(az, "az.bat"), "@type nul > \"%~dp0asked\"\r\n@exit 1\r\n")
	app := exec.Command(program)
	app.Env = append(os.Environ(), "PATH="+az+";"+os.Getenv("PATH"))
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer app.Process.Kill()
	window := findWindow(t, "Strongroom")
	if !soon(func() bool { return exists(filepath.Join(az, "asked")) }) {
		t.Error("the page does not work")
	}
	time.Sleep(5 * time.Second)
	savePicture(t, os.Getenv("STRONGROOM_PICTURE"))
	if !exists(webData) {
		t.Errorf("the web view does not keep its files in %s", webData)
	}
	if code := run(t, setup, "/S"); code != 2 {
		t.Errorf("installing over the open app ended with %d, want 2", code)
	}
	if code := run(t, filepath.Join(folder, "uninstall.exe"), "/S", "_?="+folder); code != 2 {
		t.Errorf("removing the open app ended with %d, want 2", code)
	}
	// As Strongroom does it by itself: the installer starts while the app is
	// still about to quit, and starts the new one.
	updated := make(chan int)
	go func() { updated <- run(t, setup, "/S", "/UPDATE", "/RESTART") }()
	time.Sleep(3 * time.Second)
	postMessage.Call(window, 0x0010, 0, 0) // WM_CLOSE
	if err := app.Wait(); err != nil {
		t.Errorf("the app ended with %v", err)
	}
	if code := <-updated; code != 0 {
		t.Errorf("an update while the app quits ended with %d", code)
	}
	window = findWindow(t, "Strongroom")
	closeWindow(t, window)
	if err := os.Remove(program); err != nil {
		t.Errorf("the app has not quit: %v", err)
	}

	write(t, program, "an old version")
	fails("an update that cannot work", "strongroom.exe")
	if b, err := os.ReadFile(program); string(b) != "an old version" {
		t.Errorf("an update has failed and left a program of %d bytes (%v)", len(b), err)
	}
	if code := run(t, setup, "/S"); code != 0 {
		t.Errorf("the update ended with %d", code)
	}
	checkProgram(t, program)
	if left, _ := filepath.Glob(filepath.Join(folder, "*.new")); left != nil {
		t.Errorf("the update has left %v", left)
	}

	tokens := filepath.Join(local, ".IdentityService")
	ours := []string{
		filepath.Join(roaming, "Strongroom", "settings.json"),
		filepath.Join(tokens, "strongroom"),
		filepath.Join(tokens, "strongroom.cae"),
		filepath.Join(tokens, "strongroom.cae.lockfile"),
	}
	others := []string{filepath.Join(tokens, "msal.cache"), filepath.Join(folder, "notes.txt")}
	for _, path := range append(ours, others...) {
		write(t, path, "stored")
	}
	// Windows reads a new link now and then. Nobody can delete it meanwhile,
	// and the uninstaller has to wait for that to end.
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	reading, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("the link: %v", err)
	}
	go func() {
		time.Sleep(3 * time.Second)
		windows.CloseHandle(reading)
	}()
	// It goes on as a copy of itself, after this has returned.
	run(t, filepath.Join(folder, "uninstall.exe"), "/S")
	soon(func() bool { return !registered() })
	ours = append(ours, program, link, filepath.Join(folder, "uninstall.exe"), filepath.Join(local, "Strongroom"), filepath.Join(roaming, "Strongroom"))
	for _, path := range ours {
		if exists(path) {
			t.Errorf("did not remove %s", path)
		}
	}
	if registered() {
		t.Error("Windows still lists the app")
	}
	for _, path := range others {
		if !exists(path) {
			t.Errorf("removed %s, which is not ours", path)
		}
		os.Remove(path)
	}
}

// soon gives something a minute to become true.
func soon(is func() bool) bool {
	for i := 0; i < 120 && !is(); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	return is()
}

// run returns the exit code.
func run(t *testing.T, program string, args ...string) int {
	t.Helper()
	command := exec.Command(program)
	// The last parameter may have spaces, and must not have quotes.
	command.SysProcAttr = &windows.SysProcAttr{CmdLine: `"` + program + `"`}
	for _, arg := range args {
		command.SysProcAttr.CmdLine += " " + arg
	}
	err := command.Run()
	if failed := new(exec.ExitError); err != nil && !errors.As(err, &failed) {
		t.Fatal(err)
	}
	return command.ProcessState.ExitCode()
}

// checkProgram makes sure that the program is the one for this kind of PC.
func checkProgram(t *testing.T, path string) {
	t.Helper()
	file, err := pe.Open(path)
	if err != nil {
		t.Fatalf("the installed program: %v", err)
	}
	defer file.Close()
	want := map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64}[runtime.GOARCH]
	if file.Machine != want {
		t.Errorf("the installed program is for %#x, want %#x", file.Machine, want)
	}
}

func registered() bool {
	_, err := read(registry.CURRENT_USER, entry, "DisplayName")
	return err == nil
}

// version is the one of WebView2, for everybody or for this user.
func version(key string) string {
	all, _ := read(registry.LOCAL_MACHINE, key, "pv")
	own, _ := read(registry.CURRENT_USER, key, "pv")
	return all + own
}

func read(root registry.Key, key, name string) (string, error) {
	k, err := registry.OpenKey(root, key, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err != nil {
		return "", err
	}
	defer k.Close()
	value, _, err := k.GetStringValue(name)
	return value, err
}

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	findWindowW = user32.NewProc("FindWindowW")
	postMessage = user32.NewProc("PostMessageW")
)

// closeWindow closes a window and waits until its program has ended.
func closeWindow(t *testing.T, window uintptr) {
	t.Helper()
	var id uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(window), &id); err != nil {
		t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, id)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	postMessage.Call(window, 0x0010, 0, 0) // WM_CLOSE
	if event, err := windows.WaitForSingleObject(process, 60_000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Errorf("the app does not quit: %d, %v", event, err)
	}
}

func findWindow(t *testing.T, title string) uintptr {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(title)
	for range 120 {
		if window, _, _ := findWindowW.Call(0, uintptr(unsafe.Pointer(name))); window != 0 {
			return window
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("there is no window %q", title)
	return 0
}

// savePicture saves what is on the screen.
func savePicture(t *testing.T, path string) {
	t.Helper()
	if path == "" {
		return
	}
	out, err := exec.Command("powershell", "-NoProfile", "-Command", `
		Add-Type -AssemblyName System.Windows.Forms, System.Drawing
		$size = [System.Windows.Forms.SystemInformation]::PrimaryMonitorSize
		$picture = New-Object System.Drawing.Bitmap $size.Width, $size.Height
		[System.Drawing.Graphics]::FromImage($picture).CopyFromScreen(0, 0, 0, 0, $size)
		$picture.Save('`+path+`')`).CombinedOutput()
	if err != nil {
		t.Errorf("no picture: %v\n%s", err, out)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
