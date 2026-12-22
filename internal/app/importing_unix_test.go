//go:build !windows

package app

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// A pipe can be called as a list of secrets is, and nobody knows when what
// comes out of it ends, if ever. Strongroom does not begin to read one.
func TestAPipeIsNotReadAsAListOfSecrets(t *testing.T) {
	f := signedIn(t)
	f.pick = filepath.Join(f.folder, "secrets.csv")
	if err := syscall.Mkfifo(f.pick, 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.ImportSecrets(t.Context(), "payments-prod")
		done <- err
	}()
	select {
	case err := <-done:
		if reason(err) != azure.Other || !strings.Contains(err.Error(), "such as a folder or a pipe") || strings.Contains(err.Error(), f.folder) || len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("got %v, asked %+v and sent %v", err, f.questions, f.changes())
		}
	case <-time.After(5 * time.Second):
		t.Error("still at the pipe")
		// Somebody who writes to the pipe lets the reader go.
		if fd, err := syscall.Open(f.pick, syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = syscall.Close(fd)
		}
		<-done
	}
}
