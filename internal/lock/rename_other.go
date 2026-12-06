//go:build !windows

package lock

import (
	"errors"
	"io/fs"
	"os"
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
