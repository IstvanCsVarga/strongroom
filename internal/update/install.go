package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	// packageSize is far more than a package has.
	packageSize = 200 << 20
	// longest is how long it may take to get a new version ready.
	longest = 20 * time.Minute
	prefix  = ".strongroom-update-"
)

// terminal is for what an update has to say on the terminal. The standard
// logger writes nothing in Strongroom: see internal/egress.
var terminal = log.New(os.Stderr, "", 0)

// asset is the file of a release for this system, if it can be installed here.
func asset(version string) string {
	return "Strongroom-" + version + map[string]string{"darwin": ".dmg", "windows": "-setup.exe"}[runtime.GOOS]
}

// CanInstall reports whether this copy of the app can replace itself. Packages
// for Linux belong to the system, and so may an app that somebody else has
// installed.
func (u *Updater) CanInstall() bool { return u.place != "" }

// UnfitError is about a release that cannot be installed here, so getting it once
// more would not help.
type UnfitError struct{ Err error }

func (e *UnfitError) Error() string { return e.Err.Error() }
func (e *UnfitError) Unwrap() error { return e.Err }

// Prepare downloads r and gets it ready for Finish. Until then, the app stays as
// it is.
func (u *Updater) Prepare(ctx context.Context, r *Release) error {
	if !u.CanInstall() {
		return errors.New("this copy of Strongroom cannot replace itself")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ready == r.Version {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	u.quitting.Store(&cancel)
	if u.over.Load() { // Finish may have been faster
		return errors.New("Strongroom is quitting")
	}
	u.clear()
	err := os.MkdirAll(u.folder, 0o700)
	if err == nil {
		u.work, err = os.MkdirTemp(u.folder, prefix) // only for this user
	}
	if err == nil {
		name := asset(r.Version)
		file := filepath.Join(u.work, name)
		if err = u.download(ctx, r, name, file); err == nil {
			if err = unpack(ctx, u.work, file); err != nil {
				err = &UnfitError{err}
			}
		}
	}
	if err = errors.Join(err, ctx.Err()); err != nil {
		u.clear()
		return err
	}
	u.ready = r.Version
	return nil
}

// download saves a file of r, if it is the one that the owner has signed.
func (u *Updater) download(ctx context.Context, r *Release, name, to string) error {
	want, ok := r.files[name]
	if !ok {
		return &UnfitError{errors.New("the release has nothing for this computer")}
	}
	file, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(u.get(ctx, "download/v"+r.Version+"/"+name, file, packageSize), file.Close()); err != nil {
		return err
	}
	// Reads it again, so that this is about what the disk has.
	if got, err := checksum(to); err != nil || got != want {
		return &UnfitError{errors.Join(fmt.Errorf("%s is not the file that was signed", name), err)}
	}
	return nil
}

// tidy removes what is left of the last update, or of one that was cut short. It
// must not run before this is the only copy of the app, and needs u.mu.
func (u *Updater) tidy() {
	if u.folder == "" || u.work != "" {
		return
	}
	old, _ := filepath.Glob(filepath.Join(u.folder, prefix+"*"))
	for _, folder := range old {
		_ = os.RemoveAll(folder)
	}
}

// clear needs u.mu.
func (u *Updater) clear() {
	if u.work != "" {
		_ = os.RemoveAll(u.work)
	}
	u.work, u.ready = "", ""
}

// Discard has the app stay as it is.
func (u *Updater) Discard() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.clear()
	u.tidy()
}

// StartAgain tells whether Finish is to start the app once more.
func (u *Updater) StartAgain(again bool) { u.again.Store(again) }

// Finish is the last thing that the app does. It installs what Prepare has got
// ready, and gives up on what is not. It returns the version that it has tried
// to install, if any.
func (u *Updater) Finish() string {
	u.over.Store(true)
	if cancel := u.quitting.Load(); cancel != nil {
		(*cancel)()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ready == "" || shuttingDown() {
		return ""
	}
	version := u.ready
	if err := u.replace(u.again.Load()); err != nil {
		terminal.Printf("could not change to %s: %v", version, err)
	}
	return version
}

func checksum(path string) (sum [sha256.Size]byte, err error) {
	b, err := os.ReadFile(path)
	return sha256.Sum256(b), err
}
