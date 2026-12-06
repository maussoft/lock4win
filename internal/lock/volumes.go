package lock

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// volumes is where a 7z archive is written: one temporary file, or with a
// size to split at, a temporary file for every part of that size. 7-Zip
// splits an archive the same way: the bytes of the archive cut in pieces,
// called .7z.001, .7z.002 and so on, which it opens from the first one.
// The writer of the archive seeks back to the start at the end, so the
// parts stay open until Close.
type volumes struct {
	dir   string
	split int64 // 0: one file
	files []*os.File
	pos   int64
}

func newVolumes(dir string, split int64) *volumes {
	return &volumes{dir: dir, split: split}
}

// file returns part i, made when it is not there yet.
func (v *volumes) file(i int) (*os.File, error) {
	for len(v.files) <= i {
		f, err := os.CreateTemp(v.dir, "~lock4win-*.tmp")
		if err != nil {
			return nil, err
		}
		v.files = append(v.files, f)
	}
	return v.files[i], nil
}

func (v *volumes) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		i, off, room := 0, v.pos, int64(len(p))
		if v.split > 0 {
			i, off = int(v.pos/v.split), v.pos%v.split
			room = v.split - off
		}
		chunk := p
		if int64(len(chunk)) > room {
			chunk = chunk[:room]
		}
		f, err := v.file(i)
		if err != nil {
			return n, err
		}
		m, err := f.WriteAt(chunk, off)
		n += m
		v.pos += int64(m)
		if err != nil {
			return n, err
		}
		p = p[m:]
	}
	return n, nil
}

func (v *volumes) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		v.pos = offset
	case io.SeekCurrent:
		v.pos += offset
	default:
		return 0, errors.New("volumes: cannot seek from the end")
	}
	if v.pos < 0 {
		return 0, errors.New("volumes: seek before the start")
	}
	return v.pos, nil
}

// Close closes the parts. They stay where they are, under their
// temporary names, until rename gives them their names.
func (v *volumes) Close() error {
	var first error
	for _, f := range v.files {
		if err := f.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// remove deletes the parts, after an error or a cancel.
func (v *volumes) remove() {
	v.Close()
	for _, f := range v.files {
		os.Remove(f.Name())
	}
}

// partNames are the names of the parts for the archive name: the name
// itself for one part, and name.001, name.002 and so on for more.
func partNames(name string, n int) []string {
	if n <= 1 {
		return []string{name}
	}
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s.%03d", name, i+1)
	}
	return names
}

// rename gives the parts their names, next is called for the name of the
// archive until all of its parts are free. A part that got its name is
// never replaced: when a name is taken while they get theirs, the parts
// that got one go back and the next name is tried.
func (v *volumes) rename(next func() string) (string, error) {
	for {
		name := next()
		names := partNames(name, len(v.files))
		free := true
		for _, n := range names {
			if _, err := os.Lstat(filepath.Join(v.dir, n)); !errors.Is(err, fs.ErrNotExist) {
				free = false
				break
			}
		}
		if !free {
			continue
		}
		done := 0
		var err error
		for i, f := range v.files {
			if err = renameNoReplace(f.Name(), filepath.Join(v.dir, names[i])); err != nil {
				break
			}
			done++
		}
		if err == nil {
			return filepath.Join(v.dir, names[0]), nil
		}
		for i := 0; i < done; i++ {
			renameNoReplace(filepath.Join(v.dir, names[i]), v.files[i].Name())
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
}
