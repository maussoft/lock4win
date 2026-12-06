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

	"github.com/unxed/sevenzip"
)

// Mode is what a job does.
type Mode int

const (
	Encrypt Mode = iota // put files and folders in a 7z archive with a password
	Decrypt             // extract an archive to a folder
)

// Job is one thing to write: a 7z archive with a password, or the folder
// an archive is extracted to.
type Job struct {
	Mode   Mode
	Inputs []Input // one for Decrypt
	Dir    string  // the folder the result goes in
	Name   string  // the name it gets, before Output makes it unique
}

var (
	// ErrOneArchive is returned by Detect for a drop of more than one
	// archive with a password: they are decrypted one at a time.
	ErrOneArchive = errors.New("decrypt one archive at a time")

	// ErrNotArchive is returned by DecryptJob for a file that is no zip,
	// 7z or rar archive, or a folder.
	ErrNotArchive = errors.New("this is no zip, 7z or rar archive")
)

// Detect tells what a drop is for: one archive with a password is to be
// decrypted, anything else to be encrypted. More than one archive with a
// password cannot be dropped at once.
func Detect(paths []string) (Mode, error) {
	if len(paths) == 0 {
		return Encrypt, errors.New("nothing was dropped")
	}
	enc := 0
	for _, p := range paths {
		in, err := Inspect(p)
		if err != nil {
			return Encrypt, err
		}
		if in.Encrypted {
			enc++
		}
	}
	switch {
	case enc == 1 && len(paths) == 1:
		return Decrypt, nil
	case enc > 0:
		return Encrypt, ErrOneArchive
	}
	return Encrypt, nil
}

// EncryptJob puts files and folders together in one 7z archive. Archives
// among them go in as they are, as files. The archive is called after
// what is in it when that is one thing, or else after the folder they are
// in, and goes in that folder.
func EncryptJob(paths []string) (Job, error) {
	if len(paths) == 0 {
		return Job{}, errors.New("nothing to encrypt")
	}
	var ins []Input
	for _, p := range paths {
		in, err := Inspect(p)
		if err != nil {
			return Job{}, err
		}
		ins = append(ins, in)
	}
	dir := filepath.Dir(ins[0].Path)
	name := filepath.Base(dir)
	if len(ins) == 1 {
		name = baseName(ins[0])
	}
	if name == "" || name == "." || name == string(filepath.Separator) || strings.HasSuffix(name, ":\\") {
		name = "Archive"
	}
	return Job{Mode: Encrypt, Inputs: ins, Dir: dir, Name: name + " (encrypted).7z"}, nil
}

// DecryptJob extracts an archive to a folder next to it, called after the
// archive without its extension and without the " (encrypted)" that
// lock4win added.
func DecryptJob(path string) (Job, error) {
	in, err := Inspect(path)
	if err != nil {
		return Job{}, err
	}
	if in.Dir || in.Format == Plain {
		return Job{}, ErrNotArchive
	}
	name := baseName(in)
	if name == "" {
		name = "Archive"
	}
	return Job{Mode: Decrypt, Inputs: []Input{in}, Dir: filepath.Dir(in.Path), Name: name}, nil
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

// names gives the names the result can get, one after the other: its
// name, and then numbered: "X (encrypted 2).7z" for an archive, "X (2)"
// for a folder, as Explorer numbers them.
func (j Job) names() func() string {
	i := 0
	return func() string {
		i++
		switch {
		case i == 1:
			return j.Name
		case j.Mode == Decrypt:
			return fmt.Sprintf("%s (%d)", j.Name, i)
		}
		ext := filepath.Ext(j.Name)
		stem := strings.TrimSuffix(strings.TrimSuffix(j.Name, ext), ")")
		return fmt.Sprintf("%s %d)%s", stem, i, ext)
	}
}

// Output gives the path the result of the job would get now: the first of
// its names that nothing has, also not as the first part of a split
// archive. Nothing is ever overwritten.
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

	// File is called with the name of each file when its turn comes.
	File func(name string)
}

// Run does the job and returns the path of what it wrote. It writes to a
// temporary file or folder next to it and gives that its name only when
// all went well; on an error or when ctx is cancelled nothing is left.
func Run(ctx context.Context, j Job, o Options) (string, error) {
	if j.Mode == Encrypt && o.Password == "" {
		return "", errors.New("no password")
	}
	var src source
	var err error
	if j.Mode == Encrypt {
		var paths []string
		for _, in := range j.Inputs {
			paths = append(paths, in.Path)
		}
		src = &diskSource{paths: paths}
	} else {
		src, err = openArchive(j.Inputs[0], o.Password)
		if err != nil {
			return "", err
		}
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
	p := &progress{ctx: ctx, total: total, fn: o.Progress}
	p.report()
	if j.Mode == Encrypt {
		return encrypt(ctx, j, o, src, p)
	}
	return extract(ctx, j, o, src, list, p)
}

// each calls fn for the entries of src, without a name that came before:
// Windows has one file for names that differ in case only.
func each(ctx context.Context, src source, o Options, fn func(entry) error) error {
	seen := map[string]bool{}
	return src.each(func(e entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := strings.ToLower(e.name)
		if e.dir {
			key += "/"
		}
		if seen[key] {
			return nil
		}
		seen[key] = true
		if !e.dir && o.File != nil {
			o.File(e.name)
		}
		return fn(e)
	})
}

func encrypt(ctx context.Context, j Job, o Options, src source, p *progress) (string, error) {
	v := newVolumes(j.Dir, o.Split)
	ok := false
	defer func() {
		if !ok {
			v.remove()
		}
	}()
	// The names are in the header of the archive, which is encrypted too:
	// without the password not even the list of files is seen.
	sz, err := sevenzip.NewWriter(v, sevenzip.WithPassword(o.Password), sevenzip.WithSolid(true))
	if err != nil {
		return "", err
	}
	if err := each(ctx, src, o, func(e entry) error { return write7z(sz, e, p) }); err != nil {
		return "", err
	}
	if err := sz.Close(); err != nil {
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

// extract writes the contents of the archive to a temporary folder next
// to it, which gets the name of the job when all is there. When all of
// the archive is in one folder, as in what lock4win encrypted from a
// folder, that folder is not repeated inside.
func extract(ctx context.Context, j Job, o Options, src source, list []entry, p *progress) (string, error) {
	tmp, err := os.MkdirTemp(j.Dir, "~lock4win-*.tmp")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()
	top := topFolder(list)
	type dirTime struct {
		path string
		mod  time.Time
	}
	var dirs []dirTime
	err = each(ctx, src, o, func(e entry) error {
		name := e.name
		if top != "" {
			name = strings.TrimPrefix(strings.TrimPrefix(name, top), "/")
			if name == "" {
				return nil
			}
		}
		path := filepath.Join(tmp, filepath.FromSlash(name))
		if e.dir {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			dirs = append(dirs, dirTime{path, modTime(e)})
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return writeFile(path, e, p)
	})
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// The times of the folders last: a file written in one changes it.
	for i := len(dirs) - 1; i >= 0; i-- {
		if t := dirs[i].mod; !t.IsZero() {
			os.Chtimes(dirs[i].path, t, t)
		}
	}
	next := j.names()
	for {
		out := filepath.Join(j.Dir, next())
		err := renameDirNoReplace(tmp, out)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		ok = true
		return out, nil
	}
}

// topFolder is the folder that all of the list is in, or "" when there is
// none: more than one thing at the top, or one file.
func topFolder(list []entry) string {
	top := ""
	for _, e := range list {
		first, rest, more := strings.Cut(e.name, "/")
		if top == "" {
			top = first
		} else if !strings.EqualFold(first, top) {
			return ""
		}
		if !more && !e.dir {
			return "" // a file at the top
		}
		_ = rest
	}
	return top
}

// writeFile writes the contents of an entry to a new file.
func writeFile(path string, e entry, p *progress) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	r, err := e.open()
	if err != nil {
		f.Close()
		return err
	}
	_, err = io.Copy(f, &countReader{r: r, p: p})
	r.Close()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if t := modTime(e); !t.IsZero() {
		os.Chtimes(path, t, t)
	}
	return nil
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
