//go:build !server

package pressing

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

const (
	clickButton = 0x0400 + 102 // TDM_CLICK_BUTTON
	firstButton = 1000         // what Wails calls it
	ok, cancel  = 1, 2
)

var (
	seen w32.HWND
	look = syscall.NewCallback(func(h w32.HWND, _ uintptr) uintptr {
		if _, process := w32.GetWindowThreadProcessId(h); process == os.Getpid() && w32.IsWindowVisible(h) && w32.GetClassName(h) == "#32770" {
			seen = h
			return 0
		}
		return 1
	})
	own   w32.HWND
	first = syscall.NewCallback(func(h w32.HWND, _ uintptr) uintptr {
		if _, process := w32.GetWindowThreadProcessId(h); process == os.Getpid() && w32.IsWindowVisible(h) && w32.GetWindowText(h) != "" {
			own = h
			return 0
		}
		return 1
	})
	// How far the last try for a dialog for saving came, and what the app showed.
	stopped string
	shown   []string
	list    = syscall.NewCallback(func(h w32.HWND, _ uintptr) uintptr {
		if _, process := w32.GetWindowThreadProcessId(h); process == os.Getpid() && w32.IsWindowVisible(h) {
			kind := w32.GetClassName(h)
			if strings.HasSuffix(w32.GetWindowText(h), "?") {
				kind += " with a question"
			}
			shown = append(shown, kind)
		}
		return 1
	})
	mouse = windows.NewLazySystemDLL("user32.dll").NewProc("mouse_event")
	tools bool
	find  = syscall.NewCallback(func(h w32.HWND, _ uintptr) uintptr {
		tools = tools || strings.HasPrefix(w32.GetWindowText(h), "DevTools")
		return 1
	})
)

func key(name string) error {
	const up = 2 // KEYEVENTF_KEYUP
	if !inFront() {
		// On GitHub's machines, another window can be in front from the start.
		// Windows lets no program change that, but a click on the title bar does.
		if os.Getenv("CI") != "" {
			own = 0
			w32.EnumWindows(first, 0)
			bar := w32.GetWindowRect(own)
			w32.SetCursorPos(int(bar.Left+bar.Right)/2, int(bar.Top)+12)
			_, _, _ = mouse.Call(w32.MOUSEEVENTF_LEFTDOWN, 0, 0, 0, 0)
			_, _, _ = mouse.Call(w32.MOUSEEVENTF_LEFTUP, 0, 0, 0, 0)
			time.Sleep(500 * time.Millisecond)
		}
		if !inFront() {
			other := w32.GetForegroundWindow()
			return fmt.Errorf("the keyboard belongs to %q (%s)", w32.GetWindowText(other), w32.GetClassName(other))
		}
	}
	plain, control := strings.CutPrefix(name, "mod+")
	code, ok := map[string]byte{"a": 'A', "b": 'B', "v": 'V', "w": 'W', "BackSpace": w32.VK_BACK, "Tab": w32.VK_TAB, "F12": w32.VK_F12}[plain]
	if !ok {
		return fmt.Errorf("there is no key %q", name)
	}
	if control {
		w32.KeybdEvent(w32.VK_CONTROL, 0, 0, 0)
		defer w32.KeybdEvent(w32.VK_CONTROL, 0, up, 0)
	}
	w32.KeybdEvent(code, 0, 0, 0)
	w32.KeybdEvent(code, 0, up, 0)
	return nil
}

func inFront() bool {
	_, process := w32.GetWindowThreadProcessId(w32.GetForegroundWindow())
	return process == os.Getpid()
}

func paste(text string) bool {
	if w32.SetClipboardText(text) != nil {
		return false
	}
	if key("mod+v") != nil {
		_ = w32.SetClipboardText("")
		return false
	}
	return true
}

// dialog returns the app's open dialog and its title. Questions end like one.
// The rest of their text is not for other programs to see.
func dialog(question bool) (w32.HWND, string) {
	seen = 0
	w32.EnumWindows(look, 0)
	if seen == 0 {
		return 0, ""
	}
	title := w32.GetWindowText(seen)
	if strings.HasSuffix(title, "?") != question {
		return 0, ""
	}
	return seen, title
}

func press(label string, how int) (string, bool) {
	h, title := dialog(true)
	if h == 0 || how == nothing {
		return title, h != 0
	}
	works := how == force
	w32.EnumChildWindows(h, func(child w32.HWND, _ w32.LPARAM) w32.LRESULT {
		works = works || w32.GetWindowText(child) == label && w32.IsWindowEnabled(child)
		return 1
	})
	if !works {
		return "", false
	}
	button := uintptr(firstButton)
	if label == "Cancel" {
		button++
	}
	w32.PostMessage(h, clickButton, button, 0)
	return title, true
}

func pressReturn() bool {
	h, _ := dialog(true)
	return h != 0 && w32.PostMessage(h, w32.WM_KEYDOWN, w32.VK_RETURN, 0)
}

// offers knows of nothing here. The test asks the clipboards instead.
func offers() string { return "" }

// inspector presses the key for it. Another process shows the tools then.
func inspector() bool {
	if err := key("F12"); err != nil {
		return true // nobody knows
	}
	time.Sleep(2 * time.Second)
	tools = false
	w32.EnumWindows(find, 0)
	return tools
}

// sawInstead says why the last try for a dialog for saving came to nothing, and
// which windows the app showed then: their classes, and whether one asks a
// question. The rest of a title is not for a log.
func sawInstead() string {
	shown = nil
	w32.EnumWindows(list, 0)
	return fmt.Sprintf("%s, and the app showed %q", stopped, shown)
}

func save(yes bool) (string, bool) {
	h, title := dialog(false)
	if h == 0 {
		stopped = "no dialog for saving was open"
		return "", false
	}
	var name w32.HWND
	w32.EnumChildWindows(h, func(child w32.HWND, _ w32.LPARAM) w32.LRESULT {
		if w32.GetClassName(child) == "Edit" && w32.IsWindowVisible(child) {
			name = child
			return 0
		}
		return 1
	})
	if name == 0 {
		stopped = "the dialog had no field for the name"
		return "", false
	}
	file := w32.GetWindowText(name)
	if file == "" {
		stopped = "the field for the name was empty"
		return "", false // it is not ready
	}
	button := uintptr(cancel)
	if yes {
		button = ok
	}
	w32.PostMessage(h, w32.WM_COMMAND, button, 0)
	for range 40 {
		time.Sleep(50 * time.Millisecond)
		if !w32.IsWindow(h) {
			return title + "\n" + file, true
		}
	}
	stopped = "the dialog did not close"
	return "", false // it was not ready
}
