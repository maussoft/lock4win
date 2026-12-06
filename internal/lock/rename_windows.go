package lock

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/windows"
)

// renameNoReplace gives the file from the name to, but only when no file
// has that name: os.Rename on Windows replaces it, which could be the
// original that was dropped. It returns fs.ErrExist when the name is
// taken.
func renameNoReplace(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// No MOVEFILE_REPLACE_EXISTING.
	err = windows.MoveFileEx(f, t, windows.MOVEFILE_WRITE_THROUGH)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return fs.ErrExist
	}
	return err
}

// renameDirNoReplace gives a folder the name, but only when nothing has
// that name. MoveFileEx does that for folders too.
func renameDirNoReplace(from, to string) error { return renameNoReplace(from, to) }
