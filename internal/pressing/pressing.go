//go:build !server

// Package pressing answers the app's own dialogs and presses keys like a user
// would. Only tests may import it.
package pressing

import (
	"fmt"
	"time"
)

// What press does with a button that it has found.
const (
	nothing = iota
	click   // only if the button works, or it has not found any
	force
)

// Button waits for a question with such a button and presses it as soon as that
// works. It returns what the question says, and how long it was there before.
func Button(label string) (text string, after time.Duration, err error) {
	what := fmt.Sprintf("question with %q", label)
	if _, err := wait(what, func() (string, bool) { return press(label, nothing) }); err != nil {
		return "", 0, err
	}
	there := time.Now()
	time.Sleep(100 * time.Millisecond) // the app may not have switched it off yet
	text, err = wait(what+" that works", func() (string, bool) { return press(label, click) })
	return text, time.Since(there), err
}

// AtOnce waits for a question with such a button, and has the button say that it
// was pressed, whether or not it works yet.
func AtOnce(label string) (string, error) {
	return wait(fmt.Sprintf("question with %q", label), func() (string, bool) { return press(label, force) })
}

// Return waits for a question and answers it with the Return key alone.
func Return() error {
	_, err := wait("question", func() (string, bool) { return "", pressReturn() })
	return err
}

// Save waits for a dialog for saving a file and answers it, without changing
// anything in it. It returns what the dialog says and, in the last line, the
// file, or on Windows only its name.
func Save(yes bool) (string, error) {
	said, err := wait("dialog for saving", func() (string, bool) { return save(yes) })
	if err != nil {
		if saw := sawInstead(); saw != "" {
			err = fmt.Errorf("%w: %s", err, saw)
		}
	}
	return said, err
}

// Key presses a key of the keyboard, but only if the app's window would get it:
// "a", "b", "w", "BackSpace" or "Tab", also with "mod+", which is the key that
// shortcuts start with.
func Key(name string) error { return key(name) }

// Paste waits until a field of the window has the keyboard and inserts text
// there, as if it had been copied before. On macOS it leaves the user's
// clipboard alone.
func Paste(text string) error {
	_, err := wait("field for that", func() (string, bool) { return "", paste(text) })
	return err
}

// Offers returns what other programs of the system are given, or may work with,
// because it is selected in the window.
func Offers() string { return offers() }

// Inspector tells whether the window has developer tools. They show everything
// that is in the page.
func Inspector() bool { return inspector() }

// wait is patient: a computer without graphics can need many seconds to show
// the first dialog.
func wait(what string, try func() (string, bool)) (string, error) {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if text, ok := try(); ok {
			return text, nil
		}
	}
	return "", fmt.Errorf("there was no %s", what)
}
