package policy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Read returns the rules in /etc/strongroom/policy.json, which is one JSON
// object. They are only the administrator's if nobody else can have written
// them: the file and its folder have to belong to root, and neither their
// group nor everybody may write to them. Otherwise the file is ignored, and
// the user is told so.
func Read() Rules { return fromFile("/etc/strongroom/policy.json", 0) }

// fromFile takes the file to read and the user who has to own it, for tests.
func fromFile(path string, owner uint32) Rules {
	folder, err := os.Lstat(filepath.Dir(path))
	var file fs.FileInfo
	if err == nil {
		file, err = os.Lstat(path)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return Rules{}
	// A link is not followed: it could lead to where others write.
	case folder != nil && !(folder.IsDir() && only(folder, owner)), file != nil && !(file.Mode().IsRegular() && only(file, owner)):
		return Rules{Unclear: "Strongroom has ignored the rules in " + path + ". That has to be a plain file, not a link, a folder or anything else, in a folder that is no link. Both have to belong to root, and nobody else may be able to write to them."}
	case err != nil:
		return unreadable()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return unreadable()
	}
	return fromJSON(b)
}

// only tells whether nobody but owner can write to a file or a folder, as far
// as its mode says.
func only(info fs.FileInfo, owner uint32) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == owner && info.Mode().Perm()&0o022 == 0
}
