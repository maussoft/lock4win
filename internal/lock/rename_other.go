//go:build !windows

package lock

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// renameNoReplace gives the file from the name to, but only when no file
// has that name; see rename_windows.go. A hard link fails when the name
// is taken, where os.Rename would replace the file.
func renameNoReplace(from, to string) error {
	if err := os.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fs.ErrExist
		}
		return err
	}
	return os.Remove(from)
}

// renameDirNoReplace gives a folder the name, but only when nothing has
// that name. Mkdir takes the name, or fails when it is taken; rename(2)
// then replaces that empty folder (os.Rename refuses to).
func renameDirNoReplace(from, to string) error {
	if err := os.Mkdir(to, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fs.ErrExist
		}
		return err
	}
	if err := syscall.Rename(from, to); err != nil {
		os.Remove(to)
		return err
	}
	return nil
}
