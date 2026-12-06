package lock

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/yeka/zip"
)

// ErrWrongPassword is returned when an archive cannot be read with the
// password that was given. For a zip with the old encryption and for some
// rar and 7z archives this can also mean that the archive is damaged:
// those formats cannot tell the two apart.
var ErrWrongPassword = errors.New("the password is wrong, or the archive is damaged")

// entry is one file or folder that goes into the zip that is written.
type entry struct {
	name string // with forward slashes, made safe by cleanName
	dir  bool
	size int64 // of the contents, for the progress

	// The time of the last change. dos is set instead when it comes from
	// another zip: the time as it was stored, which is the local time of
	// the computer that made it, without a time zone.
	mod time.Time
	dos *[2]uint16

	open func() (io.ReadCloser, error)
}

// source is what a conversion reads from. list gives the entries with
// their sizes before anything is read; each walks them in that order and
// calls fn for every one. A source that can only be read from start to end
// (rar) gives each entry its contents in that order.
type source interface {
	list() ([]entry, error)
	each(fn func(entry) error) error
	close() error
}

// cleanName makes the name of a file in an archive safe to write into a
// zip that Explorer extracts: forward slashes, no drive, no leading slash,
// no "." or ".." parts. It returns "" when nothing is left.
func cleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if len(name) >= 2 && name[1] == ':' {
		name = name[2:]
	}
	var parts []string
	for _, p := range strings.Split(name, "/") {
		if p == "" || p == "." || p == ".." {
			continue
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "/")
}

// --- files and folders from disk ---

type diskSource struct {
	paths []string
	found []entry // what list found, the first time
}

// list walks the paths once. Run calls it before it makes its temporary
// file, and each packs what this found: the zip that is being written can
// be inside a dropped folder, and must not go into itself.
func (s *diskSource) list() ([]entry, error) {
	if s.found != nil {
		return s.found, nil
	}
	out := []entry{}
	for _, p := range s.paths {
		base := filepath.Dir(p)
		st, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			if st.Mode().IsRegular() {
				out = append(out, diskEntry(p, filepath.Base(p), st))
			}
			continue
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			// Links and junctions are not followed, and not packed:
			// they point at something outside of what was dropped.
			switch {
			case d.IsDir():
				out = append(out, entry{name: cleanName(filepath.ToSlash(rel)), dir: true, mod: info.ModTime()})
			case info.Mode().IsRegular():
				out = append(out, diskEntry(path, filepath.ToSlash(rel), info))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	s.found = out
	return out, nil
}

func diskEntry(path, name string, info fs.FileInfo) entry {
	return entry{
		name: cleanName(name),
		size: info.Size(),
		mod:  info.ModTime(),
		open: func() (io.ReadCloser, error) { return os.Open(path) },
	}
}

func (s *diskSource) each(fn func(entry) error) error {
	es, err := s.list()
	if err != nil {
		return err
	}
	for _, e := range es {
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (s *diskSource) close() error { return nil }

// --- zip ---

type zipSource struct {
	r *zip.ReadCloser
}

func openZip(path, password string) (*zipSource, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	for _, f := range r.File {
		if f.IsEncrypted() {
			f.SetPassword(password)
		}
	}
	return &zipSource{r: r}, nil
}

func (s *zipSource) list() ([]entry, error) {
	var out []entry
	for _, f := range s.r.File {
		name := cleanName(f.Name)
		if name == "" {
			continue
		}
		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 {
			continue
		}
		dos := [2]uint16{f.ModifiedDate, f.ModifiedTime}
		e := entry{name: name, dir: mode.IsDir(), dos: &dos}
		if !e.dir {
			f := f
			e.size = int64(f.UncompressedSize64)
			e.open = func() (io.ReadCloser, error) {
				rc, err := f.Open()
				if err != nil {
					return nil, zipErr(f, err)
				}
				return &zipReader{rc: rc, f: f}, nil
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *zipSource) each(fn func(entry) error) error {
	es, _ := s.list()
	for _, e := range es {
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (s *zipSource) close() error { return s.r.Close() }

// zipErr turns the errors that a wrong password gives into
// ErrWrongPassword. AES checks the password with two bytes before the
// contents and with a code after them; the old encryption checks one byte,
// so a wrong password can get through and then fails the checksum.
func zipErr(f *zip.File, err error) error {
	if err == nil || errors.Is(err, io.EOF) || !f.IsEncrypted() {
		return err
	}
	if errors.Is(err, zip.ErrPassword) || errors.Is(err, zip.ErrAuthentication) ||
		errors.Is(err, zip.ErrDecryption) || errors.Is(err, zip.ErrChecksum) ||
		errors.Is(err, zip.ErrFormat) || strings.Contains(err.Error(), "flate") {
		return ErrWrongPassword
	}
	return err
}

type zipReader struct {
	rc io.ReadCloser
	f  *zip.File
}

func (z *zipReader) Read(p []byte) (int, error) {
	n, err := z.rc.Read(p)
	return n, zipErr(z.f, err)
}

func (z *zipReader) Close() error { return z.rc.Close() }

// --- 7z ---

type sevenZipSource struct {
	r *sevenzip.ReadCloser
}

func openSevenZip(path, password string) (*sevenZipSource, error) {
	r, err := sevenzip.OpenReaderWithPassword(path, password)
	if err != nil {
		if password != "" {
			// With encrypted names, a wrong password makes the list of
			// files unreadable.
			return nil, fmt.Errorf("%w (%v)", ErrWrongPassword, err)
		}
		return nil, err
	}
	return &sevenZipSource{r: r}, nil
}

func (s *sevenZipSource) list() ([]entry, error) {
	var out []entry
	for _, f := range s.r.File {
		name := cleanName(f.Name)
		if name == "" {
			continue
		}
		info := f.FileInfo()
		if info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		e := entry{name: name, dir: info.IsDir(), mod: f.Modified}
		if !e.dir {
			f := f
			e.size = int64(f.UncompressedSize)
			e.open = func() (io.ReadCloser, error) {
				rc, err := f.Open()
				if err != nil {
					return nil, sevenZipErr(err)
				}
				return &errReader{rc: rc, conv: sevenZipErr}, nil
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *sevenZipSource) each(fn func(entry) error) error {
	es, _ := s.list()
	for _, e := range es {
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (s *sevenZipSource) close() error { return s.r.Close() }

// sevenZipErr: 7z checks the password only through the checksum of what
// was unpacked with it, or by failing to unpack at all.
func sevenZipErr(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	var re *sevenzip.ReadError
	if errors.As(err, &re) && re.Encrypted {
		return fmt.Errorf("%w (%v)", ErrWrongPassword, err)
	}
	if strings.Contains(err.Error(), "checksum") || strings.Contains(err.Error(), "aes7z") {
		return fmt.Errorf("%w (%v)", ErrWrongPassword, err)
	}
	return err
}

type errReader struct {
	rc   io.ReadCloser
	conv func(error) error
}

func (r *errReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	return n, r.conv(err)
}

func (r *errReader) Close() error { return r.rc.Close() }

// --- rar ---

// rarSource reads a rar archive from start to end: in a solid archive a
// file can only be unpacked after the ones before it.
type rarSource struct {
	path     string
	password string
}

func (s *rarSource) opts() []rardecode.Option {
	if s.password == "" {
		return nil
	}
	return []rardecode.Option{rardecode.Password(s.password)}
}

func (s *rarSource) list() ([]entry, error) {
	files, err := rardecode.List(s.path, s.opts()...)
	if err != nil {
		return nil, rarErr(err)
	}
	var out []entry
	for _, f := range files {
		if e, ok := rarEntry(&f.FileHeader); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

func rarEntry(h *rardecode.FileHeader) (entry, bool) {
	name := cleanName(h.Name)
	if name == "" || h.LinkType != 0 {
		return entry{}, false
	}
	return entry{name: name, dir: h.IsDir, size: h.UnPackedSize, mod: h.ModificationTime}, true
}

func (s *rarSource) each(fn func(entry) error) error {
	r, err := rardecode.OpenReader(s.path, s.opts()...)
	if err != nil {
		return rarErr(err)
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return rarErr(err)
		}
		e, ok := rarEntry(h)
		if !ok {
			continue
		}
		if !e.dir {
			e.open = func() (io.ReadCloser, error) {
				return &errReader{rc: io.NopCloser(r), conv: rarErr}, nil
			}
		}
		if err := fn(e); err != nil {
			return err
		}
	}
}

func (s *rarSource) close() error { return nil }

func rarErr(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	if errors.Is(err, rardecode.ErrBadPassword) || errors.Is(err, rardecode.ErrBadFileChecksum) ||
		errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
		return fmt.Errorf("%w (%v)", ErrWrongPassword, err)
	}
	return err
}
