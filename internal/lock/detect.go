// Package lock converts what is dropped on lock4win: it puts files and
// folders in a zip with a password, and takes the password off a zip, 7z
// or rar archive by writing its contents to a zip without one. It has no
// user interface and is tested on any platform.
package lock

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/yeka/zip"
)

// Format is what kind of file an input is.
type Format int

const (
	Plain    Format = iota // a file that is no archive, or a folder
	Zip                    // a zip archive
	SevenZip               // a 7z archive, or the first part of a split one
	Rar                    // a rar archive, or the first part of a split one
)

func (f Format) String() string {
	switch f {
	case Zip:
		return "zip"
	case SevenZip:
		return "7z"
	case Rar:
		return "rar"
	}
	return "file"
}

var (
	sigZip      = []byte("PK\x03\x04")
	sigZipEmpty = []byte("PK\x05\x06")
	sigSevenZip = []byte("7z\xbc\xaf\x27\x1c")
	sigRar      = []byte("Rar!\x1a\x07")
)

// Input is a file or folder that was dropped, and what it is.
type Input struct {
	Path      string
	Dir       bool   // a folder
	Format    Format // Plain for a folder
	Encrypted bool   // an archive that needs a password to read
}

// Inspect finds out what the file or folder at path is. It reads the start
// of an archive, and for a 7z or rar archive also the list of files, but
// never the contents.
func Inspect(path string) (Input, error) {
	in := Input{Path: path}
	st, err := os.Stat(path)
	if err != nil {
		return in, err
	}
	if st.IsDir() {
		in.Dir = true
		return in, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return in, err
	}
	head := make([]byte, 8)
	n, _ := io.ReadFull(f, head)
	f.Close()
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, sigZip), bytes.HasPrefix(head, sigZipEmpty):
		in.Format = Zip
		in.Encrypted, err = zipEncrypted(path)
	case bytes.HasPrefix(head, sigSevenZip):
		in.Format = SevenZip
		in.Encrypted, err = sevenZipEncrypted(path)
	case bytes.HasPrefix(head, sigRar):
		in.Format = Rar
		in.Encrypted, err = rarEncrypted(path)
	}
	if err != nil {
		// A file that starts like an archive but cannot be read as one
		// is packed as it is, like any other file.
		in.Format, in.Encrypted = Plain, false
	}
	return in, nil
}

// zipEncrypted tells whether any file in the zip has a password: bit 0 of
// its flags.
func zipEncrypted(path string) (bool, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return false, err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.IsEncrypted() {
			return true, nil
		}
	}
	return false, nil
}

// sevenZipEncrypted tells whether a 7z archive needs a password. With
// encrypted names even the list of files cannot be read without it; with
// only the contents encrypted, opening a file says so.
func sevenZipEncrypted(path string) (bool, error) {
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		var re *sevenzip.ReadError
		if errors.As(err, &re) && re.Encrypted {
			return true, nil
		}
		// The list of files is itself compressed with AES when the names
		// are encrypted; the library does not always say so.
		if strings.Contains(err.Error(), "aes7z") {
			return true, nil
		}
		return false, err
	}
	defer r.Close()
	streams := map[int]bool{}
	for _, f := range r.File {
		if f.UncompressedSize == 0 || streams[f.Stream] {
			continue
		}
		streams[f.Stream] = true
		// Opening is lazy: the missing password shows when the first
		// byte is unpacked.
		rc, err := f.Open()
		if err == nil {
			_, err = rc.Read(make([]byte, 1))
			rc.Close()
		}
		if err != nil && !errors.Is(err, io.EOF) {
			var re *sevenzip.ReadError
			if errors.As(err, &re) && re.Encrypted || strings.Contains(err.Error(), "aes7z") {
				return true, nil
			}
			return false, err
		}
	}
	return false, nil
}

// rarEncrypted tells whether a rar archive needs a password, from the
// headers of its files.
func rarEncrypted(path string) (bool, error) {
	r, err := rardecode.OpenReader(path)
	if err != nil {
		return false, err
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if h.Encrypted || h.HeaderEncrypted {
			return true, nil
		}
	}
}
