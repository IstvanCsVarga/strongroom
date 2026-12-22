//go:build server

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// confirm says yes to everything. There are no dialogs in a browser, and nothing
// to lose in a demo.
func confirm(_ *application.App, _ application.Window, q app.Question) bool {
	fmt.Printf("%s\n%s\n[%s]\n\n", q.Title, q.Text, q.Action)
	return true
}

// savePath puts each file into a new folder.
func savePath(_ *application.App, _ application.Window, title, name string) (string, error) {
	dir, err := os.MkdirTemp("", "strongroom-demo-")
	path := filepath.Join(dir, name)
	fmt.Printf("%s\n%s\n\n", title, path)
	return path, err
}

// openPath chooses a new file with made-up secrets.
func openPath(_ *application.App, _ application.Window, title, ext string) (string, error) {
	dir, err := os.MkdirTemp("", "strongroom-demo-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "secrets"+ext)
	fmt.Printf("%s\n%s\n\n", title, path)
	return path, os.WriteFile(path, []byte("name,value,content type\nsmtp-password,demo-1,\nsearch-api-key,demo-2,text/plain\nsearch-admin-key,demo-3,text/plain\n"), 0o600)
}

// openTerminal starts nothing, and says which variables a terminal would have.
// Whoever uses the page may be at another computer, and the window would open
// on this one.
func openTerminal(v terminal.Values) ([]string, error) {
	names, err := terminal.Names(v)
	if err == nil {
		fmt.Printf("A terminal for %s\n%s\n\n", v.Vault, strings.Join(names, ", "))
	}
	return names, err
}
