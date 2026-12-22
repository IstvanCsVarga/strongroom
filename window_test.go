//go:build demo && !server

package main

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/wailsapp/wails/v3/pkg/application"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/pressing"
)

var (
	//go:embed testdata
	scripts embed.FS
)

// Started with these variables, the test is the app: with its own page and
// somebody who looks around in it or changes things, with a hostile page that
// tries to reach the target, or with one that says how the system looks.
const (
	testPage   = "STRONGROOM_TEST_PAGE" // a file in testdata, without .js
	testTarget = "STRONGROOM_TEST_TARGET"
	testFolder = "STRONGROOM_TEST_FOLDER" // for files that the app saves
)

func TestMain(m *testing.M) {
	name, target := os.Getenv(testPage), os.Getenv(testTarget)
	if name == "" {
		os.Exit(m.Run())
	}
	page := fstest.MapFS{"index.html": {Data: []byte(`<!doctype html><head></head><body>`)}}
	// On Windows, the app's page itself refuses to be left.
	if name == "user" || name == "changes" || name == "quitting" || name == "paste" || name == "hostile" && runtime.GOOS == "windows" {
		page = ownPage()
	}
	for _, file := range []string{"person.js", "service.js", name + ".js"} {
		b, _ := scripts.ReadFile("testdata/" + file)
		page[file] = &fstest.MapFile{Data: b}
	}
	index := page["index.html"]
	index.Data = bytes.Replace(index.Data, []byte("<head>"), []byte(`<head><meta name="target" content="`+target+`"><script type="module" src="/`+name+`.js"></script>`), 1)
	if err := show(page, target); err != nil {
		fmt.Println("failed:", err)
		os.Exit(1)
	}
}

// ownPage is the app's page, as it was built.
func ownPage() fstest.MapFS {
	page := fstest.MapFS{}
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := files.ReadFile(name)
			page[strings.TrimPrefix(name, "frontend/dist/")] = &fstest.MapFile{Data: b}
		}
		return err
	})
	return page
}

func show(page fstest.MapFS, target string) error {
	o, err := backend()
	if err != nil {
		return err
	}
	saveFolder = os.Getenv(testFolder)
	go func() { // the test wants to know where the app stands, or wants it to quit
		in := bufio.NewReader(os.Stdin)
		for {
			if line, _ := in.ReadString('\n'); line != "stacks\n" {
				break
			}
			_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)
		}
		application.Get().Quit()
	}()
	return run(o, reports{page}, testBoard(target))
}

// reports prints what the page has to say. It says it by asking for files. The
// same way it has a key or a button of the app's dialogs pressed, and waits for
// that, or asks what the rest of the system gets to see.
type reports struct{ fstest.MapFS }

func (r reports) Open(name string) (fs.File, error) {
	if text, ok := strings.CutPrefix(name, "report/"); ok && path.Ext(text) != ".html" {
		// What quits or closes also answers the question that comes of it. On
		// Windows the next request of the page did not always arrive while that
		// question was open, and then nobody could answer it.
		if rest, ok := strings.CutPrefix(text, "quit, "); ok {
			fmt.Println("quit")
			application.Get().Quit() // as the menu does it
			text = rest
		}
		// This is Wails' own way to close a window. It begins where Wails has
		// heard of the button of the window, so what each system does between
		// that button and Wails is not tried here.
		if rest, ok := strings.CutPrefix(text, "close, "); ok {
			fmt.Println("close")
			for _, window := range application.Get().Window.GetAll() {
				window.Close()
			}
			text = rest
		}
		if button, ok := strings.CutPrefix(text, "press "); ok {
			text = "asked before " + button + ": " + press(button)
		}
		if text == "save" {
			said, err := pressing.Save(true)
			text = fmt.Sprintf("asked where to save: %s %v", said, err)
		}
		if text == "offers" {
			text += ": " + pressing.Offers()
		}
		if text == "inspector" {
			development := application.Get().Env.Info().Debug
			text += fmt.Sprint(": ", !development && pressing.Inspector())
		}
		if quoted, ok := strings.CutPrefix(text, "paste "); ok {
			text = "paste"
			if copied, err := strconv.Unquote(quoted); err != nil || pressing.Paste(copied) != nil {
				text += ": failed"
			}
		}
		if key, ok := strings.CutPrefix(text, "key "); ok {
			if err := pressing.Key(key); err != nil {
				text += ": " + err.Error()
			}
		}
		fmt.Println(strings.ReplaceAll(text, "\n", " "))
	}
	return r.MapFS.Open(name)
}

// press returns what the dialog has said. Its button for yes must not work at
// once.
func press(button string) string {
	if button == "Return" {
		return fmt.Sprint(pressing.Return())
	}
	var text string
	var after time.Duration
	var err error
	if label, ok := strings.CutSuffix(button, " at once"); ok {
		text, err = pressing.AtOnce(label)
	} else if text, after, err = pressing.Button(button); button != "Cancel" && after < 800*time.Millisecond {
		text = fmt.Sprintf("the button worked after %v: %s", after, text)
	}
	if err != nil {
		return err.Error()
	}
	return text
}

// listen notes everything that arrives at an address of this computer.
func listen(t *testing.T) (address string, heard func() []string) {
	t.Helper()
	var tcp net.Listener
	var udp net.PacketConn
	// The system picks a port for one of the two, and the other has to get the
	// same one. Windows keeps whole ranges of ports from UDP or from TCP, and
	// hands out neighbours, so ten ports that TCP got in a row were once all
	// refused for UDP. So the two take turns in asking first, and what was
	// refused stays taken until a pair is found, which makes the system move on.
	var refused []io.Closer
	for try := 0; ; try++ {
		var err error
		if try%2 == 0 {
			if tcp, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			if udp, err = net.ListenPacket("udp4", tcp.Addr().String()); err == nil {
				break
			}
			refused = append(refused, tcp)
		} else {
			if udp, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			if tcp, err = net.Listen("tcp4", udp.LocalAddr().String()); err == nil {
				break
			}
			refused = append(refused, udp)
		}
		if try == 19 {
			t.Fatal(err)
		}
	}
	for _, c := range refused {
		c.Close()
	}
	t.Cleanup(func() { tcp.Close(); udp.Close() })
	var mu sync.Mutex
	var all []string
	note := func(how string, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		first, _, _ := strings.Cut(string(b), "\r\n")
		all = append(all, fmt.Sprintf("%s %q", how, first))
	}
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				note("TCP connection", nil)
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				b := make([]byte, 1024)
				n, _ := c.Read(b)
				note("TCP", b[:n])
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			}()
		}
	}()
	go func() {
		for {
			b := make([]byte, 1024)
			n, _, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			note("UDP", b[:n])
		}
	}()
	return tcp.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), all...)
	}
}

// noAlerts says that macOS could not make an alert for an earlier test. A later
// try can be in time, and the app then still waits for minutes for its own.
var noAlerts bool

// needAlerts skips a test on an Intel Mac that cannot make an empty alert either
// when Apple's own osascript asks for one. GitHub's have no graphics, and there
// macOS waits for minutes for the icon.
func needAlerts(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" || runtime.GOARCH != "amd64" {
		return
	}
	if noAlerts {
		t.Skip("macOS itself could not make an alert here before")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e",
		`ObjC.import("AppKit"); $.NSApplication.sharedApplication; $.NSAlert.alloc.init; "made"`).CombinedOutput()
	if ctx.Err() != nil {
		noAlerts = true
		t.Skip("macOS itself cannot make an alert here in 20 seconds")
	}
	if err != nil || !strings.Contains(string(out), "made") {
		t.Fatalf("%s, %v", out, err)
	}
}

// watch starts the app with a page and returns what the page has said, by name,
// once it is done. The app then runs until quit.
func watch(t *testing.T, page, target string, each func(name string)) (said map[string]string, quit func() (logs string)) {
	t.Helper()
	said, quit = follow(t, page, target, each)
	if _, ok := said["done"]; !ok {
		t.Error("the page did not survive, so it left the app or crashed, or another window was in front of it: a page that nobody sees stands still")
	}
	return said, quit
}

// follow is watch for a page that may be gone before it is done, because it
// has the app quit.
func follow(t *testing.T, page, target string, each func(name string)) (said map[string]string, quit func() (logs string)) {
	t.Helper()
	for _, folder := range webFolders() { // what an earlier run has left there says nothing about this one
		err := os.RemoveAll(folder)
		for i := 0; err != nil && i < 100; i++ { // Windows waits for the last of its web view to end
			time.Sleep(100 * time.Millisecond)
			err = os.RemoveAll(folder)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	app := exec.Command(os.Args[0])
	app.Env = append(os.Environ(), testPage+"="+page, testTarget+"="+target)
	var logs strings.Builder
	app.Stderr = &logs
	in, err := app.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := app.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	timeout := time.AfterFunc(5*time.Minute, func() { _ = app.Process.Kill() })
	silence := time.AfterFunc(time.Minute, func() {
		fmt.Fprintln(in, "stacks")    // the app's log gets what each of its goroutines is waiting for
		if runtime.GOOS == "darwin" { // which can also tell what the app does outside of Go
			out, err := exec.Command("sample", strconv.Itoa(app.Process.Pid), "1", "-file", "/dev/stdout").Output()
			_, calls, _ := strings.Cut(string(out), "Call graph:")
			lines := strings.SplitAfterN(calls, "\n", 150)
			t.Logf("silent for a minute, %v:\n%s", err, strings.Join(lines[:len(lines)-1], ""))
		}
	})
	t.Cleanup(func() { timeout.Stop(); silence.Stop() })

	said = map[string]string{}
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		silence.Reset(time.Minute)
		name, text, _ := strings.Cut(lines.Text(), ": ")
		t.Logf("%5.1f s  %s", time.Since(started).Seconds(), lines.Text())
		said[name] = text
		each(name)
		if name == "done" {
			break
		}
	}
	silence.Stop()
	return said, func() string {
		fmt.Fprintln(in, "quit")
		if err := app.Wait(); err != nil {
			t.Errorf("the app ended with %v", err)
		}
		t.Logf("the app's log:\n%s", logs.String())
		return logs.String()
	}
}

// tokenStart is how every token of the demo begins. The three letters that any
// token begins with are not enough to look for: once they were in a file that
// the web view keeps for itself.
func tokenStart(t *testing.T) string {
	t.Helper()
	token, err := fakeazure.Credential{}.GetToken(context.Background(), policy.TokenRequestOptions{})
	head, _, found := strings.Cut(token.Token, ".")
	if err != nil || !found || !strings.HasPrefix(head, "eyJ") {
		t.Fatalf("the demo's token begins with %q: %v", head, err)
	}
	return head + "."
}

// nothingKept looks for secrets in what the web view has written to the disk.
func nothingKept(t *testing.T, secrets ...string) {
	t.Helper()
	const mark = "kept by the web view"
	marked := false
	for _, folder := range webFolders() {
		_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(path)
			for i := 0; err != nil && !os.IsNotExist(err) && i < 100; i++ { // as above
				time.Sleep(100 * time.Millisecond)
				b, err = os.ReadFile(path)
			}
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				t.Errorf("nobody knows what is in this file: %v", err)
			}
			b = bytes.ReplaceAll(b, []byte{0}, nil) // databases may use two bytes for a letter
			marked = marked || bytes.Contains(b, []byte(mark))
			for _, secret := range secrets {
				if bytes.Contains(b, []byte(secret)) {
					t.Errorf("the secret %q is in %s", secret, path)
				}
			}
			return nil
		})
	}
	if !marked {
		t.Errorf("the web view keeps its files somewhere else than in %q", webFolders())
	}
}

// The built page has to work in each system's own web view. No token may reach
// it, and a secret only when the user asks to see it, not for copying.
func TestTheAppInItsWindow(t *testing.T) {
	needClipboard(t)
	target := fmt.Sprintf("own-%d", os.Getpid())
	said, quit := watch(t, "user", target, func(name string) {
		if text := selectedText(); name == "selected" && strings.Contains(text, "demo-") {
			t.Errorf("another app can paste what is selected: %q", text)
		}
	})
	want := map[string]string{
		"broken": "", "row": "32", "shown": "demo-", "selected": "true", "still selected": "true", "offers": "", "the browser copies it": "false", "hidden": "true", "fits": "true",
		"answers with the value": "1", "answers with a token": "0",
		"without a theme": "normal rgba(0, 0, 0, 0)", "dark": "dark, dark system: true", "light": "light, dark system: false",
		"typed": "a", "tab goes round": "true", "left open": "0", "inspector": "false",
	}
	if runtime.GOOS == "windows" { // there the web view always follows the system
		delete(want, "dark")
		delete(want, "light")
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" { // nothing can press keys there
		delete(want, "typed")
		delete(want, "tab goes round")
		delete(want, "left open")
	}
	for name, want := range want {
		if said[name] != want {
			t.Errorf("%s: %q, want %q", name, said[name], want)
		}
	}
	if text := clipboardText(t, target); !strings.HasPrefix(text, "demo-") {
		t.Errorf("another app would paste %q, want the copied secret", text)
	}
	quit()
	nothingKept(t, "demo-", tokenStart(t))
}

// Only a yes to a question of the system changes something in Azure, and a
// private key only leaves it for a file with a password.
func TestChangesInTheWindow(t *testing.T) {
	needClipboard(t)
	needAlerts(t)
	folder := t.TempDir()
	t.Setenv(testFolder, folder)
	// On Linux the desktop may show its own dialog for saving in place of the
	// app's, and that one is out of reach. This keeps GTK to its own.
	t.Setenv("GDK_DEBUG", "no-portals")
	target := fmt.Sprintf("changes-%d", os.Getpid())
	said, quit := watch(t, "changes", target, func(string) {})
	for name, want := range map[string]string{
		"broken": "", "goes to what is missing": "true", "pasted": "true", "hidden": "password", "after no": "true",
		"created": "smtp-login", "left in the page": "false", "shown": "true",
	} {
		if said[name] != want {
			t.Errorf("%s: %q, want %q", name, said[name], want)
		}
	}
	want := "Create smtp-login? In payments-prod, with a value of 17 characters."
	if runtime.GOOS == "windows" { // which keeps the rest of the text to itself
		want = "Create smtp-login?"
	}
	for _, button := range []string{"Cancel", "Create"} {
		if asked := said["asked before "+button]; !strings.HasPrefix(asked, want) {
			t.Errorf("before %s the question was %q, want %q", button, asked, want)
		}
	}
	password := clipboardText(t, target)
	logs := quit()
	file, err := os.ReadFile(filepath.Join(folder, "pay-contoso-example.pfx"))
	if err != nil {
		there, _ := filepath.Glob(filepath.Join(folder, "*"))
		t.Fatalf("%v, after %q, but there is %q", err, said["asked where to save"], there)
	}
	if _, certificate, _, err := pkcs12.DecodeChain(file, password); err != nil || certificate.Subject.CommonName != "pay.contoso.example" {
		t.Errorf("the saved file with the password from the clipboard: %v, %v", certificate, err)
	}
	for _, secret := range []string{"typed by", password} {
		if strings.Contains(logs, secret) {
			t.Errorf("the secret %q is in the app's log", secret)
		}
	}
	nothingKept(t, "typed by", password)
}

// Quitting cuts off the secret that is on its way to another vault. So whoever
// quits the app or closes its window meanwhile is asked first. After a no the
// copy goes on, and the page says what has come of it. After a yes the app
// quits, and its page is gone before it can say anything more.
func TestQuittingInTheWindow(t *testing.T) {
	needAlerts(t)
	said, quit := follow(t, "quitting", fmt.Sprintf("quitting-%d", os.Getpid()), func(string) {})
	for name, want := range map[string]string{
		"broken": "", "after quitting": "15 secrets were copied to sandbox.", "after closing": "15 secrets were copied to web-dev.",
	} {
		if said[name] != want {
			t.Errorf("%s: %q, want %q", name, said[name], want)
		}
	}
	for _, button := range []string{"Cancel", "Cancel at once"} {
		if asked := said["asked before "+button]; !strings.HasPrefix(asked, "Quit while secrets are copied?") {
			t.Errorf("before %s the question was %q", button, asked)
		}
	}
	// The app may be gone before it has printed what it was asked.
	if asked, ok := said["asked before Quit"]; ok && !strings.HasPrefix(asked, "Quit while secrets are copied?") {
		t.Errorf("before Quit the question was %q", asked)
	}
	_, done := said["done"]
	if stayed, ok := said["after a yes"]; ok || done {
		t.Errorf("after a yes the app was still there, and its page said %q", stayed)
	}
	quit() // which also wants the app to have ended well
}

// A script that gets into the page must not be able to send anything anywhere.
// And whatever happens, a copied secret has to be gone once the app has quit,
// and no secret may end up in the log.
func TestNothingLeavesTheWindow(t *testing.T) {
	needClipboard(t)
	needAlerts(t)
	address, heard := listen(t)
	known := 0
	check := func(name string) {
		if got := heard(); len(got) > known {
			t.Errorf("got out of the window by %s:\n%s", name, strings.Join(got[known:], "\n"))
			known = len(got)
		}
	}
	said, quit := watch(t, "hostile", address, check)
	for _, call := range []string{"openURL", "readClipboard", "writeClipboard", "event", "dialog"} {
		if !strings.Contains(said[call], "status 403") {
			t.Errorf("%s: got %q, want a refusal", call, said[call])
		}
	}
	for _, code := range []string{"markup", "evaluate"} {
		if said[code] == "ran" {
			t.Errorf("the page turned text into %s", code)
		}
	}
	if said["reveal"] != "got the secret" {
		t.Errorf("revealing a secret said %q", said["reveal"])
	}
	if !strings.Contains(said["another question"], "question") {
		t.Errorf("asking for two changes at once said %q, want a refusal", said["another question"])
	}
	if said["changed"] != "null" {
		t.Errorf("a change that nobody has agreed to said %q, want nothing", said["changed"])
	}
	if !strings.HasPrefix(said["asked before Save at once"], "Save a new version") || said["too early"] != "null" {
		t.Errorf("a yes before anybody can have read the question %q: %q, want to be asked again", said["asked before Save at once"], said["too early"])
	}
	if !strings.HasPrefix(said["asked before Create"], "Create new-one?") || !strings.Contains(said["refused"], `"no-role"`) {
		t.Errorf("a change that the user has agreed to: asked %q, then said %q, want to hear what Azure says", said["asked before Create"], said["refused"])
	}
	if !strings.Contains(said["other vault"], "you have not opened") {
		t.Errorf("a vault that is not the user's said %q, want a refusal", said["other vault"])
	}
	if said["copy"] != "30" {
		t.Errorf("copying a secret said %q, want to hear that it stays for 30 seconds", said["copy"])
	}
	secret := clipboardText(t, address)
	if !strings.HasPrefix(secret, "demo-") {
		t.Errorf("another app would paste %q, want the copied secret", secret)
	}
	logs := quit()
	check("something that took its time")
	if text := clipboardText(t, address); text != "" {
		t.Errorf("the clipboard still holds %q after the app has quit", text)
	}
	for _, secret := range []string{secret, "demo-typed-by-the-user"} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Errorf("the secret %s is in the app's log", secret)
		}
	}
	if strings.Contains(logs, "no content rules") {
		t.Error("the second line of defence is missing")
	}
}
