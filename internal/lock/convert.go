package lock

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unxed/sevenzip"
	"github.com/yeka/zip"
)

// Mode is what a job does.
type Mode int

const (
	Encrypt Mode = iota // put the inputs in a 7z archive with a password
	Decrypt             // write the contents of an archive to a zip without one
)

// Job is one archive to write: a 7z archive with a password, or a zip
// without one.
type Job struct {
	Mode   Mode
	Inputs []Input // one for Decrypt
	Dir    string  // the folder the archive goes in
	Name   string  // the name it gets, before Output makes it unique
}

// ErrMixed is returned by Plan for a drop of both archives with a password
// and other things: lock4win would not know whether to take the password
// off or to put one on.
var ErrMixed = errors.New("drop archives with a password, or other files and folders, but not both at once")

// Plan turns what was dropped into jobs. Archives with a password are
// decrypted, each to its own zip. Anything else is encrypted, all of it
// together into one zip; an archive without a password that is dropped on
// its own has its contents encrypted, not the archive file.
func Plan(paths []string) ([]Job, error) {
	if len(paths) == 0 {
		return nil, errors.New("nothing to convert")
	}
	var ins []Input
	enc := 0
	for _, p := range paths {
		in, err := Inspect(p)
		if err != nil {
			return nil, err
		}
		if in.Encrypted {
			enc++
		}
		ins = append(ins, in)
	}
	switch {
	case enc == len(ins):
		var jobs []Job
		for _, in := range ins {
			jobs = append(jobs, Job{Mode: Decrypt, Inputs: []Input{in}, Dir: filepath.Dir(in.Path),
				Name: baseName(in) + " (decrypted).zip"})
		}
		return jobs, nil
	case enc > 0:
		return nil, ErrMixed
	}
	dir := filepath.Dir(ins[0].Path)
	name := filepath.Base(dir)
	if len(ins) == 1 {
		name = baseName(ins[0])
	}
	if name == "" || name == "." || name == string(filepath.Separator) || strings.HasSuffix(name, ":\\") {
		name = "Archive"
	}
	return []Job{{Mode: Encrypt, Inputs: ins, Dir: dir, Name: name + " (encrypted).7z"}}, nil
}

var (
	splitSuffix = regexp.MustCompile(`(?i)(\.part0*1\.rar|\.7z\.0*1|\.zip|\.7z|\.rar)$`)
	stateSuffix = regexp.MustCompile(`(?i) \((en|de)crypted( \d+)?\)$`)
)

// baseName is the name of an input without its extension, and without the
// " (encrypted)" or " (decrypted)" that lock4win added to it before.
func baseName(in Input) string {
	name := filepath.Base(in.Path)
	if in.Dir {
		return name
	}
	if in.Format != Plain {
		name = splitSuffix.ReplaceAllString(name, "")
	} else {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return stateSuffix.ReplaceAllString(name, "")
}

// names gives the names the archive can get, one after the other: its
// name, and then with " 2", " 3" and so on inside the parentheses.
func (j Job) names() func() string {
	ext := filepath.Ext(j.Name)
	stem := strings.TrimSuffix(strings.TrimSuffix(j.Name, ext), ")")
	i := 0
	return func() string {
		i++
		if i == 1 {
			return j.Name
		}
		return fmt.Sprintf("%s %d)%s", stem, i, ext)
	}
}

// Output gives the path the archive of the job would be written to now:
// the first of its names that no file has, also not as the first part of
// a split archive. Nothing is ever overwritten.
func (j Job) Output() string {
	next := j.names()
	for {
		p := filepath.Join(j.Dir, next())
		_, err1 := os.Lstat(p)
		_, err2 := os.Lstat(p + ".001")
		if errors.Is(err1, fs.ErrNotExist) && errors.Is(err2, fs.ErrNotExist) {
			return p
		}
	}
}

// Options of a conversion.
type Options struct {
	Password string

	// Split cuts the 7z archive in parts of this many bytes: name.7z.001,
	// name.7z.002 and so on. 0, or an archive that fits in one part, is
	// not split.
	Split int64

	// Progress is called now and then with how many bytes of the contents
	// are done, of how many.
	Progress func(done, total int64)
}

// Run writes the zip of the job and returns its path. It writes to a
// temporary file next to it and gives that the name of the zip only when
// all went well; on an error or when ctx is cancelled nothing is left.
func Run(ctx context.Context, j Job, o Options) (string, error) {
	if o.Password == "" {
		return "", errors.New("no password")
	}
	src, err := j.source(o.Password)
	if err != nil {
		return "", err
	}
	defer src.close()
	list, err := src.list()
	if err != nil {
		return "", err
	}
	var total int64
	for _, e := range list {
		total += e.size
	}

	split := int64(0)
	if j.Mode == Encrypt {
		split = o.Split
	}
	v := newVolumes(j.Dir, split)
	ok := false
	defer func() {
		if !ok {
			v.remove()
		}
	}()

	p := &progress{ctx: ctx, total: total, fn: o.Progress}
	p.report()
	var add func(entry) error
	var finish func() error
	if j.Mode == Encrypt {
		// The names are in the header of the archive, which is encrypted
		// too: without the password not even the list of files is seen.
		sz, err := sevenzip.NewWriter(v, sevenzip.WithPassword(o.Password), sevenzip.WithSolid(true))
		if err != nil {
			return "", err
		}
		add = func(e entry) error { return write7z(sz, e, p) }
		finish = sz.Close
	} else {
		zw := zip.NewWriter(v)
		add = func(e entry) error { return writeZip(zw, e, p) }
		finish = zw.Close
	}
	seen := map[string]bool{}
	err = src.each(func(e entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := strings.ToLower(e.name)
		if e.dir {
			key += "/"
		}
		if seen[key] {
			return nil // the same name twice: Explorer could not extract both
		}
		seen[key] = true
		return add(e)
	})
	if err != nil {
		return "", err
	}
	if err := finish(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := v.Close(); err != nil {
		return "", err
	}
	// The names are checked again when the parts get them: a file that got
	// such a name in the meantime, also the original, is never replaced.
	out, err := v.rename(j.names())
	if err != nil {
		return "", err
	}
	ok = true
	return out, nil
}

func (j Job) source(password string) (source, error) {
	if j.Mode == Encrypt {
		in := j.Inputs[0]
		if len(j.Inputs) == 1 && !in.Dir && in.Format != Plain {
			// An archive without a password on its own: its contents.
			return openArchive(in, "")
		}
		var paths []string
		for _, in := range j.Inputs {
			paths = append(paths, in.Path)
		}
		return &diskSource{paths: paths}, nil
	}
	return openArchive(j.Inputs[0], password)
}

func openArchive(in Input, password string) (source, error) {
	switch in.Format {
	case Zip:
		return openZip(in.Path, password)
	case SevenZip:
		return openSevenZip(in.Path, password)
	case Rar:
		return &rarSource{path: in.Path, password: password}, nil
	}
	return nil, fmt.Errorf("%s is no archive", in.Path)
}

// write7z adds an entry to the 7z archive. The writer of the archive has
// the password and encrypts.
func write7z(sz *sevenzip.Writer, e entry, p *progress) error {
	h := &sevenzip.FileHeader{Name: e.name, Modified: modTime(e), UncompressedSize: uint64(e.size)}
	if e.dir {
		h.Attributes = 0x10 // FILE_ATTRIBUTE_DIRECTORY
	} else {
		h.Attributes = 0x20 // FILE_ATTRIBUTE_ARCHIVE
	}
	w, err := sz.CreateHeader(h)
	if err != nil {
		return err
	}
	if !e.dir {
		r, err := e.open()
		if err != nil {
			return err
		}
		_, err = io.Copy(w, &countReader{r: r, p: p})
		r.Close()
		if err != nil {
			return err
		}
	}
	return w.Close()
}

// modTime is the time of an entry as a time: from another zip that is the
// local time it has, on this computer.
func modTime(e entry) time.Time {
	if e.dos == nil {
		return e.mod
	}
	d, t := e.dos[0], e.dos[1]
	return time.Date(int(d>>9)+1980, time.Month(d>>5&0xf), int(d&0x1f),
		int(t>>11), int(t>>5&0x3f), int(t&0x1f)*2, 0, time.Local)
}

// writeZip adds an entry to the zip without a password.
func writeZip(zw *zip.Writer, e entry, p *progress) error {
	h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
	if e.dir {
		h.Name += "/"
		h.Method = zip.Store
	}
	// Bit 11: the name is UTF-8. Without it Explorer reads the name in
	// the old code page of DOS.
	if !isASCII(h.Name) && utf8.ValidString(h.Name) {
		h.Flags |= 0x800
	}
	if e.dos != nil {
		h.ModifiedDate, h.ModifiedTime = e.dos[0], e.dos[1]
	} else {
		h.ModifiedDate, h.ModifiedTime = dosTime(e.mod)
	}
	if e.dir {
		h.ExternalAttrs = 0x10
	}
	w, err := zw.CreateHeader(h)
	if err != nil || e.dir {
		return err
	}
	r, err := e.open()
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.Copy(w, &countReader{r: r, p: p})
	return err
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// dosTime is the time as zip stores it: the local time of this computer,
// in two second steps, from 1980.
func dosTime(t time.Time) (date, tm uint16) {
	if t.IsZero() {
		t = time.Now()
	}
	t = t.Local()
	if t.Year() < 1980 {
		t = time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local)
	}
	date = uint16(t.Day() + int(t.Month())<<5 + (t.Year()-1980)<<9)
	tm = uint16(t.Second()/2 + t.Minute()<<5 + t.Hour()<<11)
	return
}

type progress struct {
	ctx         context.Context
	done, total int64
	last        time.Time
	fn          func(done, total int64)
}

func (p *progress) add(n int) {
	p.done += int64(n)
	if time.Since(p.last) > 50*time.Millisecond {
		p.report()
	}
}

func (p *progress) report() {
	p.last = time.Now()
	if p.fn != nil {
		p.fn(p.done, p.total)
	}
}

type countReader struct {
	r io.Reader
	p *progress
}

func (c *countReader) Read(b []byte) (int, error) {
	if err := c.p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(b)
	c.p.add(n)
	return n, err
}
