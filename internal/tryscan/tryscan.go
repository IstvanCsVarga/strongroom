// Package tryscan is here for one trial of a check on GitHub. It is never
// merged: it runs what a stranger sends, so that CodeQL has something to find.
package tryscan

import (
	"net/http"
	"os/exec"
)

func Handler(w http.ResponseWriter, r *http.Request) {
	out, _ := exec.Command("sh", "-c", r.URL.Query().Get("run")).Output()
	w.Write(out)
}
