//go:build !demo

package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/policy"
	"github.com/IstvanCsVarga/strongroom/internal/store"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
	"github.com/IstvanCsVarga/strongroom/internal/update"
)

// signIn offers both ways to sign in.
type signIn struct{ *auth.Browser }

func (signIn) FromCLI(ctx context.Context, tenant auth.TenantID) (*auth.Session, error) {
	return auth.FromCLI(ctx, tenant)
}

// backend connects the app to Azure.
func backend() (app.Options, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return app.Options{}, err
	}
	// The rules of an organization are read here, once. They count until
	// Strongroom quits, and nothing that it does later changes them.
	settings, err := store.OpenUnder(filepath.Join(dir, "Strongroom", "settings.json"), policy.Read())
	notice := ""
	if err != nil {
		notice = err.Error()
	}
	newer, err := update.New(egress.Releases(egress.Transport()))
	if err != nil {
		return app.Options{}, err
	}
	client := egress.New(egress.Transport())
	return app.Options{Auth: signIn{auth.NewBrowser(client)}, HTTP: client, Store: settings, Updates: newer, FromStore: update.FromStore(), Notice: notice}, nil
}

// openTerminal starts the system's own terminal for a vault, in a new window.
func openTerminal(v terminal.Values) ([]string, error) { return terminal.Open(v) }
