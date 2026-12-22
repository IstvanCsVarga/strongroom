//go:build server

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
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

// openPath chooses a new file with made-up secrets. Where a certificate is
// asked for, it is one with a made-up certificate and its key, which opens
// with the password demo.
func openPath(_ *application.App, _ application.Window, title string, ext ...string) (string, error) {
	dir, err := os.MkdirTemp("", "strongroom-demo-")
	if err != nil {
		return "", err
	}
	path, content := filepath.Join(dir, "secrets"+ext[0]), []byte("name,value,content type\nsmtp-password,demo-1,\nsearch-api-key,demo-2,text/plain\nsearch-admin-key,demo-3,text/plain\n")
	if ext[0] == ".pfx" {
		path, content = filepath.Join(dir, "shop-contoso-example.pfx"), fakeazure.NewCertificateFile("shop.contoso.example", time.Now().Add(-time.Hour), time.Now().AddDate(1, 0, 0), "demo")
		title += "\nIts password is demo"
	}
	fmt.Printf("%s\n%s\n\n", title, path)
	return path, os.WriteFile(path, content, 0o600)
}
