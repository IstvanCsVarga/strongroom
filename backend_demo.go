//go:build demo

package main

import (
	"os"
	"path/filepath"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/demo"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/policy"
	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// backend makes up an Azure. Nothing here touches the user's own settings.
func backend() (app.Options, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return app.Options{}, err
	}
	path := filepath.Join(dir, "Strongroom demo", "settings.json")
	_ = os.Remove(path) // every demo starts the same
	// Nor the rules of the user's organization: a demo makes up its own.
	settings, err := store.OpenUnder(path, policy.Demo())
	return app.Options{Auth: &demo.Auth{}, HTTP: egress.New(demo.Azure()), Store: settings, Demo: true}, err
}

// openTerminal starts nothing, and says which variables a terminal would have.
// The vaults of the demo are made up: in a terminal for one, the user's own az
// would ask whoever has that name in the real Azure. With the server tag,
// whoever uses the page may also be at another computer, and the terminal
// would open on this one.
func openTerminal(v terminal.Values) ([]string, error) { return terminal.Names(v) }
