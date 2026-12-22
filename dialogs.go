//go:build !server

package main

import (
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// pause is how long a question has to be there before anybody can say yes to it.
const pause = time.Second

// confirm asks the user in a dialog of the system and waits for the answer. A
// script in the page could ask at the very moment in which somebody presses a
// key or clicks for something else, or between the two clicks of a double click.
// So Return and Escape mean no, and the button that means yes is off at first.
func confirm(wails *application.App, window *application.WebviewWindow, q app.Question) bool {
	for {
		if agreed, seen := ask(wails, window, q); !agreed || seen {
			return agreed
		} // else the click came before the button was off
	}
}

// ask also tells whether the question was there for long enough.
func ask(wails *application.App, window *application.WebviewWindow, q app.Question) (agreed, seen bool) {
	answer := make(chan bool, 1)
	d := wails.Dialog.Question().SetTitle(q.Title).SetMessage(q.Text).AttachToWindow(window)
	// In the order that people are used to.
	var yes, no *application.Button
	if runtime.GOOS == "windows" {
		yes, no = d.AddButton(q.Action), d.AddButton("Cancel")
	} else {
		no, yes = d.AddButton("Cancel"), d.AddButton(q.Action)
	}
	yes.OnClick(func() { answer <- true })
	no.OnClick(func() { answer <- false })
	d.SetCancelButton(no)
	if runtime.GOOS != "darwin" { // where a button has one key only
		d.SetDefaultButton(no)
	}

	var pausing sync.WaitGroup
	answered := make(chan struct{})
	pausing.Go(func() {
		// The dialog takes a moment to be there, on some computers a long one.
		for tries := 0; tries < 3000 && !switchButton(window, q.Action, false); tries++ {
			select {
			case <-answered:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		select {
		case <-answered:
		case <-time.After(pause):
			seen = true
			switchButton(window, q.Action, true)
		}
	})
	d.Show()
	agreed = <-answer
	close(answered)
	pausing.Wait() // or it could switch on the button of the next question
	return agreed, seen
}

// saveFolder is where the dialogs for saving start. Only the tests set it.
// Otherwise the system decides, which remembers the last one.
var saveFolder string

// savePath lets the user choose where to save a file, and whether to replace
// one that is there. It is empty if they don't want to.
func savePath(wails *application.App, window application.Window, title, name string) (string, error) {
	files := "*" + filepath.Ext(name)
	path, err := wails.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title: title, Message: title, Filename: name, Directory: saveFolder, CanCreateDirectories: true, Window: window,
		Filters: []application.FileFilter{{DisplayName: files, Pattern: files}},
	}).PromptForSingleSelection()
	if err != nil && err.Error() == "cancelled by user" { // what Wails says on Windows
		return "", nil
	}
	return path, err
}

// openPath lets the user choose a file to read that ends in ext. It is empty if
// they don't want to.
func openPath(wails *application.App, window application.Window, title, ext string) (string, error) {
	path, err := wails.Dialog.OpenFileWithOptions(&application.OpenFileDialogOptions{
		Title: title, Message: title, CanChooseFiles: true, ResolvesAliases: true, Window: window,
		Filters: []application.FileFilter{{DisplayName: "*" + ext, Pattern: "*" + ext}},
	}).PromptForSingleSelection()
	if err != nil && err.Error() == "cancelled by user" { // what Wails says on Windows
		return "", nil
	}
	return path, err
}

// openTerminal starts the system's own terminal for a vault, in a new window.
func openTerminal(v terminal.Values) ([]string, error) { return terminal.Open(v) }
