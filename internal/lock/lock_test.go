package lock

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/unxed/sevenzip"
	"github.com/yeka/zip"
)

const pw = "correct horse"

// tree makes a folder with a few files, one in a subfolder, one with a
// name that is not ASCII and one empty folder.
func tree(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Taxes 2026")
	files := map[string]string{
		"report.txt":          "the numbers\n",
		"sub/invoice.txt":     strings.Repeat("invoice line\n", 5000),
		"sub/Überweisung.txt": "ü",
	}
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "empty"), 0o755)
	return dir
}

// contents reads a zip or 7z archive into name -> data, with the password
// if it has one. Folders end in a slash.
func contents(t *testing.T, path, password string) map[string]string {
	t.Helper()
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		return folder(t, path)
	}
	if in, _ := Inspect(path); in.Format == SevenZip {
		return contents7z(t, path, password)
	}
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		if f.IsEncrypted() {
			f.SetPassword(password)
		}
		if strings.HasSuffix(f.Name, "/") {
			out[f.Name] = ""
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func contents7z(t *testing.T, path, password string) map[string]string {
	t.Helper()
	r, err := sevenzip.OpenReaderWithPassword(path, password)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			out[strings.TrimSuffix(f.Name, "/")+"/"] = ""
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		out[f.Name] = string(b)
	}
	return out
}

// folder reads a folder as contents reads an archive, with the name of
// the folder on top.
func folder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	base := filepath.Base(dir)
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, p)
		name := base
		if rel != "." {
			name += "/" + filepath.ToSlash(rel)
		}
		if d.IsDir() {
			out[name+"/"] = ""
			return nil
		}
		b, _ := os.ReadFile(p)
		out[name] = string(b)
		return nil
	})
	return out
}

// extracted reads a folder that an archive was extracted to: name ->
// data, folders with a slash, without the folder itself.
func extracted(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, v := range folder(t, dir) {
		_, rest, _ := strings.Cut(k, "/")
		if rest != "" {
			out[rest] = v
		}
	}
	return out
}

func names(m map[string]string) string {
	var s []string
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return strings.Join(s, " ")
}

func run(t *testing.T, paths []string, o Options) (string, error) {
	t.Helper()
	j, err := job(paths)
	if err != nil {
		return "", err
	}
	return Run(context.Background(), j, o)
}

// job is the job for a drop, as the window makes it.
func job(paths []string) (Job, error) {
	mode, err := Detect(paths)
	if err != nil {
		return Job{}, err
	}
	if mode == Decrypt {
		return DecryptJob(paths[0])
	}
	return EncryptJob(paths)
}

func TestFolderRoundTrip(t *testing.T) {
	dir := tree(t)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(enc) != "Taxes 2026 (encrypted).7z" {
		t.Errorf("name %q", filepath.Base(enc))
	}
	in, _ := Inspect(enc)
	if in.Format != SevenZip || !in.Encrypted {
		t.Fatalf("inspect: %+v", in)
	}
	got := contents(t, enc, pw)
	want := "Taxes 2026/ Taxes 2026/empty/ Taxes 2026/report.txt Taxes 2026/sub/ Taxes 2026/sub/invoice.txt Taxes 2026/sub/Überweisung.txt"
	if names(got) != want {
		t.Errorf("names\n got %s\nwant %s", names(got), want)
	}

	dec, err := run(t, []string{enc}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	// The folder that was encrypted is still next to the archive.
	if filepath.Base(dec) != "Taxes 2026 (2)" || filepath.Dir(dec) != filepath.Dir(enc) {
		t.Errorf("extracted to %q", dec)
	}
	// Not "Taxes 2026 (2)/Taxes 2026/report.txt": the one folder at the
	// top of the archive is not repeated.
	g := extracted(t, dec)
	if n := names(g); n != "empty/ report.txt sub/ sub/invoice.txt sub/Überweisung.txt" || g["sub/Überweisung.txt"] != "ü" {
		t.Errorf("extracted: %v", n)
	}
}

func TestWrongPassword(t *testing.T) {
	{
		dir := tree(t)
		enc, err := run(t, []string{dir}, Options{Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		_, err = run(t, []string{enc}, Options{Password: "wrong"})
		if !errors.Is(err, ErrWrongPassword) {
			t.Errorf("got %v", err)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(enc), "*"))
		for _, p := range left {
			if strings.Contains(p, "decrypted") || strings.HasSuffix(p, ".tmp") {
				t.Errorf("left behind: %s", p)
			}
		}
	}
}

func TestNeverOverwrites(t *testing.T) {
	dir := tree(t)
	a, _ := run(t, []string{dir}, Options{Password: pw})
	b, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(b) != "Taxes 2026 (encrypted 2).7z" || a == b {
		t.Errorf("%s, %s", a, b)
	}
}

func TestSeveralFiles(t *testing.T) {
	dir := tree(t)
	paths := []string{filepath.Join(dir, "report.txt"), filepath.Join(dir, "sub")}
	enc, err := run(t, paths, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(enc) != "Taxes 2026 (encrypted).7z" || filepath.Dir(enc) != dir {
		t.Errorf("output %s", enc)
	}
	if n := names(contents(t, enc, pw)); n != "report.txt sub/ sub/invoice.txt sub/Überweisung.txt" {
		t.Errorf("names %s", n)
	}
}

// More than one archive with a password, or one with other things, is
// not one drop: they are decrypted one at a time.
func TestOneArchive(t *testing.T) {
	dir := tree(t)
	enc, _ := run(t, []string{dir}, Options{Password: pw})
	enc2, _ := run(t, []string{filepath.Join(dir, "report.txt")}, Options{Password: pw})
	for _, paths := range [][]string{{enc, enc2}, {enc, filepath.Join(dir, "report.txt")}} {
		if _, err := Detect(paths); !errors.Is(err, ErrOneArchive) {
			t.Errorf("%v: got %v", paths, err)
		}
	}
	if m, err := Detect([]string{enc}); m != Decrypt || err != nil {
		t.Errorf("one archive: %v %v", m, err)
	}
	if m, err := Detect([]string{dir, filepath.Join(dir, "report.txt")}); m != Encrypt || err != nil {
		t.Errorf("files: %v %v", m, err)
	}
	if _, err := DecryptJob(dir); !errors.Is(err, ErrNotArchive) {
		t.Errorf("folder: got %v", err)
	}
}

func TestCancel(t *testing.T) {
	dir := tree(t)
	j, _ := job([]string{dir})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, j, Options{Password: pw}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*.*"))
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.txt":            "a/b.txt",
		`a\b.txt`:            "a/b.txt",
		"/etc/passwd":        "etc/passwd",
		"../../evil.txt":     "evil.txt",
		`C:\Windows\win.ini`: "Windows/win.ini",
		"./a/./b/":           "a/b",
		"..":                 "",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{
		"photos.zip":               "photos",
		"photos (encrypted).zip":   "photos",
		"photos (encrypted 3).zip": "photos",
		"backup.7z.001":            "backup",
		"backup.part1.rar":         "backup",
		"backup.part01.rar":        "backup",
		"Report.RAR":               "Report",
	} {
		format := Zip
		if strings.Contains(in, "7z") {
			format = SevenZip
		} else if strings.Contains(strings.ToLower(in), "rar") {
			format = Rar
		}
		if got := baseName(Input{Path: in, Format: format}); got != want {
			t.Errorf("baseName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := baseName(Input{Path: "notes.txt"}); got != "notes" {
		t.Errorf("plain file: %q", got)
	}
}

// --- against 7-Zip, when it is installed ---

// sevenZip finds the full 7-Zip that is installed on this computer, which the
// tests check lock4win against: what 7-Zip makes, lock4win reads, and
// what lock4win makes, 7-Zip reads. lock4win itself never runs 7-Zip and
// does not come with it. Without 7-Zip the tests fail: a release is only
// made when they ran.
func sevenZip(t *testing.T) string {
	t.Helper()
	// The full 7-Zip, with all its formats: not 7za, which has a few.
	for _, name := range []string{"7zz", "7z"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Fatal("the full 7-Zip is not installed: sudo apt install 7zip")
	return ""
}

func run7z(t *testing.T, bin, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("7z %v: %v\n%s", args, err, out)
	}
}

// What lock4win writes, 7-Zip reads with the password, and only with it.
func TestSevenZipReadsOurs(t *testing.T) {
	bin := sevenZip(t)
	dir := tree(t)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	run7z(t, bin, filepath.Dir(enc), "t", "-p"+pw, enc)
	cmd := exec.Command(bin, "t", "-pwrong", enc)
	if err := cmd.Run(); err == nil {
		t.Error("7-Zip accepted the wrong password")
	}
}

// Archives that 7-Zip made with a password are decrypted.
func TestDecryptSevenZipArchives(t *testing.T) {
	bin := sevenZip(t)
	for _, c := range []struct {
		file string
		args []string
	}{
		{"aes.zip", []string{"-tzip", "-mem=AES256"}},
		{"zipcrypto.zip", []string{"-tzip", "-mem=ZipCrypto"}},
		{"contents.7z", []string{"-t7z"}},
		{"names.7z", []string{"-t7z", "-mhe=on"}},
		{"split.7z", []string{"-t7z", "-mhe=on", "-v20k", "-mx=0"}},
	} {
		t.Run(c.file, func(t *testing.T) {
			dir := tree(t)
			parent := filepath.Dir(dir)
			args := append([]string{"a", "-p" + pw}, c.args...)
			run7z(t, bin, parent, append(args, c.file, "Taxes 2026")...)
			path := filepath.Join(parent, c.file)
			if strings.HasPrefix(c.file, "split") {
				path += ".001"
			}
			in, err := Inspect(path)
			if err != nil || !in.Encrypted {
				t.Fatalf("inspect: %+v %v", in, err)
			}
			if _, err := run(t, []string{path}, Options{Password: "wrong"}); !errors.Is(err, ErrWrongPassword) {
				t.Errorf("wrong password: %v", err)
			}
			dec, err := run(t, []string{path}, Options{Password: pw})
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.TrimSuffix(c.file, filepath.Ext(c.file)); filepath.Base(dec) != want {
				t.Errorf("extracted to %s, want %s", filepath.Base(dec), want)
			}
			got := extracted(t, dec)
			if got["sub/invoice.txt"] != strings.Repeat("invoice line\n", 5000) {
				t.Errorf("contents: %s", names(got))
			}
			if _, ok := got["empty/"]; !ok {
				t.Errorf("empty folder missing: %s", names(got))
			}
		})
	}
}

// A 7z without a password is encrypted as it is, as a file.
func TestEncryptPlainSevenZip(t *testing.T) {
	bin := sevenZip(t)
	dir := tree(t)
	parent := filepath.Dir(dir)
	run7z(t, bin, parent, "a", "-t7z", "plain.7z", "Taxes 2026")
	path := filepath.Join(parent, "plain.7z")
	in, _ := Inspect(path)
	if in.Format != SevenZip || in.Encrypted {
		t.Fatalf("inspect: %+v", in)
	}
	enc, err := run(t, []string{path}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(enc) != "plain (encrypted).7z" {
		t.Errorf("name %s", enc)
	}
	if n := names(contents(t, enc, pw)); n != "plain.7z" {
		t.Errorf("names %s", n)
	}
}

// sum is the SHA-256 of a file, with its size and time of change.
func sum(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	h := sha256.Sum256(b)
	return fmt.Sprintf("%x %d %v %v", h, st.Size(), st.ModTime(), st.Mode())
}

// Decrypting reads the archive with a password and nothing else: it is
// the same afterwards, byte for byte, also after a wrong password, a
// cancel, and when its name is close to the name of the folder it is extracted to.
func TestOriginalUntouched(t *testing.T) {
	dir := tree(t)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	// An archive called like the folder it is extracted to, without
	// an extension.
	tricky := filepath.Join(filepath.Dir(enc), "Taxes 2026 (encrypted)")
	b, _ := os.ReadFile(enc)
	os.WriteFile(tricky, b, 0o444)

	for _, path := range []string{enc, tricky} {
		before := sum(t, path)
		if _, err := run(t, []string{path}, Options{Password: "wrong"}); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password: %v", err)
		}
		j, _ := job([]string{path})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		Run(ctx, j, Options{Password: pw})
		out, err := run(t, []string{path}, Options{Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		if out == path {
			t.Fatalf("wrote over the original %s", path)
		}
		if after := sum(t, path); after != before {
			t.Errorf("%s changed:\n before %s\n  after %s", filepath.Base(path), before, after)
		}
		if in, _ := Inspect(path); !in.Encrypted {
			t.Errorf("%s lost its password", filepath.Base(path))
		}
	}
}

// The same for 7z archives, which the library opens in another way.
func TestOriginalSevenZipUntouched(t *testing.T) {
	bin := sevenZip(t)
	dir := tree(t)
	parent := filepath.Dir(dir)
	run7z(t, bin, parent, "a", "-p"+pw, "-mhe=on", "locked.7z", "Taxes 2026")
	path := filepath.Join(parent, "locked.7z")
	before := sum(t, path)
	run(t, []string{path}, Options{Password: "wrong"})
	if _, err := run(t, []string{path}, Options{Password: pw}); err != nil {
		t.Fatal(err)
	}
	if after := sum(t, path); after != before {
		t.Errorf("changed:\n before %s\n  after %s", before, after)
	}
}

func TestRenameNoReplace(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, []byte("new"), 0o644)
	os.WriteFile(b, []byte("original"), 0o644)
	if err := renameNoReplace(a, b); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(b); string(got) != "original" {
		t.Errorf("replaced: %q", got)
	}
}

// sums is sum of every file in a folder, by its path.
func sums(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[p] = sum(t, p)
		}
		return err
	})
	return out
}

// Encrypting reads the files and folders that were dropped, and leaves
// them as they were: after a cancel, after an error and after the zip is
// written, also when the zip goes into a folder that was dropped.
func TestLockLeavesOriginals(t *testing.T) {
	dir := tree(t)
	before := sums(t, dir)

	j, _ := job([]string{dir})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Run(ctx, j, Options{Password: pw})
	if _, err := Run(context.Background(), j, Options{}); err == nil {
		t.Fatal("no error without a password")
	}
	if _, err := run(t, []string{dir}, Options{Password: pw}); err != nil {
		t.Fatal(err)
	}
	// A file and the folder it is in, dropped together: the zip is written
	// next to the file, inside the dropped folder.
	file := filepath.Join(dir, "sub", "invoice.txt")
	out, err := run(t, []string{file, filepath.Join(dir, "sub")}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(out) != filepath.Join(dir, "sub") {
		t.Fatalf("zip not in the dropped folder: %s", out)
	}
	for name := range contents(t, out, pw) {
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".7z") {
			t.Errorf("the zip packed itself: %s", name)
		}
	}

	after := sums(t, dir)
	delete(after, out)
	for p, s := range before {
		if after[p] != s {
			t.Errorf("%s changed:\n before %s\n  after %s", p, s, after[p])
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files before, %d after (besides the zip)", len(before), len(after))
	}
}

// An archive without a password that is encrypted stays as it was.
func TestLockLeavesArchive(t *testing.T) {
	bin := sevenZip(t)
	dir := tree(t)
	parent := filepath.Dir(dir)
	run7z(t, bin, parent, "a", "-tzip", "plain.zip", "Taxes 2026")
	path := filepath.Join(parent, "plain.zip")
	before := sum(t, path)
	if _, err := run(t, []string{path}, Options{Password: pw}); err != nil {
		t.Fatal(err)
	}
	if after := sum(t, path); after != before {
		t.Errorf("changed:\n before %s\n  after %s", before, after)
	}
	if in, _ := Inspect(path); in.Encrypted {
		t.Error("the original got a password")
	}
}

// What lock4win writes hides the names of the files: they are in the
// encrypted header. Not in the bytes of the archive, and 7-Zip cannot
// list them without the password.
func TestNamesHidden(t *testing.T) {
	enc, err := run(t, []string{tree(t)}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(enc)
	for _, name := range []string{"report", "invoice", "Taxes", "sub"} {
		for _, enc := range [][]byte{[]byte(name), utf16le(name)} {
			if bytes.Contains(b, enc) {
				t.Errorf("%q is readable in the archive", name)
			}
		}
	}
	if _, err := sevenzip.OpenReader(enc); err == nil {
		t.Error("the list of files opens without a password")
	}
	bin := sevenZip(t)
	out, err := exec.Command(bin, "l", "-p", enc).CombinedOutput()
	if err == nil || bytes.Contains(out, []byte("invoice")) {
		t.Errorf("7-Zip lists the files without the password:\n%s", out)
	}
	out, err = exec.Command(bin, "l", "-p"+pw, enc).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("invoice.txt")) {
		t.Errorf("7-Zip does not list the files with the password: %v\n%s", err, out)
	}
}

// utf16le is how 7z stores names.
func utf16le(s string) []byte {
	var b []byte
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8))
	}
	return b
}

// Split: parts of the size, called .7z.001 and on, that 7-Zip and lock4win
// open from the first. An archive that fits in one part is not split.
func TestSplit(t *testing.T) {
	bin := sevenZip(t)
	dir := tree(t)
	noise := make([]byte, 300_000) // does not compress
	rand.Read(noise)
	os.WriteFile(filepath.Join(dir, "noise.bin"), noise, 0o644)

	const part = 100_000
	enc, err := run(t, []string{dir}, Options{Password: pw, Split: part})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(enc) != "Taxes 2026 (encrypted).7z.001" {
		t.Fatalf("name %s", filepath.Base(enc))
	}
	parts, _ := filepath.Glob(strings.TrimSuffix(enc, ".001") + ".*")
	if len(parts) != 4 {
		t.Errorf("%d parts: %v", len(parts), parts)
	}
	for _, p := range parts[:len(parts)-1] {
		if st, _ := os.Stat(p); st.Size() != part {
			t.Errorf("%s: %d bytes", filepath.Base(p), st.Size())
		}
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*.tmp"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	run7z(t, bin, filepath.Dir(enc), "t", "-p"+pw, enc)
	dec, err := run(t, []string{enc}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dec) != "Taxes 2026 (2)" {
		t.Errorf("name %s", filepath.Base(dec))
	}
	if got := extracted(t, dec); got["noise.bin"] != string(noise) {
		t.Errorf("noise.bin differs: %s", names(got))
	}

	// Small enough for one part: no number.
	small, err := run(t, []string{filepath.Join(dir, "report.txt")}, Options{Password: pw, Split: part})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(small) != "report (encrypted).7z" {
		t.Errorf("name %s", filepath.Base(small))
	}
}

// Empty files, and a folder with nothing but empty files, come through.
func TestEmptyFiles(t *testing.T) {
	bin := sevenZip(t)
	dir := filepath.Join(t.TempDir(), "Empty")
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "sub", "b.txt"), nil, 0o644)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	run7z(t, bin, filepath.Dir(enc), "t", "-p"+pw, enc)
	dec, err := run(t, []string{enc}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if n := names(extracted(t, dec)); n != "a.txt sub/ sub/b.txt" {
		t.Errorf("names %s", n)
	}
}

// 7-Zip extracts what lock4win wrote to the same bytes, names and folders:
// a tree with deep folders, many files, names in other scripts, empty
// files and data that does not compress, whole and split.
func TestSevenZipExtractsOurs(t *testing.T) {
	bin := sevenZip(t)
	dir := filepath.Join(t.TempDir(), "Mixed")
	want := map[string]string{}
	add := func(name string, data []byte) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		want["Mixed/"+name] = string(data)
	}
	for i := 0; i < 200; i++ {
		add(fmt.Sprintf("many/file %03d.txt", i), bytes.Repeat([]byte(fmt.Sprintf("line %d\n", i)), i))
	}
	add("a/b/c/d/e/f/g/deep.txt", []byte("deep"))
	add("日本語/ファイル.txt", []byte("names in another script"))
	add("Ελληνικά/αρχείο.txt", []byte("and another"))
	add("spaces and (brackets) [x].txt", []byte("odd name"))
	add("empty.txt", nil)
	noise := make([]byte, 700_000)
	rand.Read(noise)
	add("noise.bin", noise)

	for _, split := range []int64{0, 128 << 10} {
		enc, err := run(t, []string{dir}, Options{Password: pw, Split: split})
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "out")
		run7z(t, bin, filepath.Dir(enc), "x", "-p"+pw, "-o"+out, enc)
		got := map[string]string{}
		filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(out, p)
				got[filepath.ToSlash(rel)] = string(b)
			}
			return nil
		})
		if len(got) != len(want) {
			t.Errorf("split %d: %d files, want %d", split, len(got), len(want))
		}
		for name, data := range want {
			if g, ok := got[name]; !ok || g != data {
				t.Errorf("split %d: %s differs or is missing", split, name)
			}
		}
		if out, err := exec.Command(bin, "t", "-pwrong password", enc).CombinedOutput(); err == nil {
			t.Errorf("split %d: 7-Zip accepts a wrong password:\n%s", split, out)
		}
	}
}

// An archive with more than one thing at the top is extracted as it is,
// into a folder called after the archive, numbered when that is taken.
// A wrong password and a stop leave nothing behind.
func TestExtract(t *testing.T) {
	dir := tree(t)
	paths := []string{filepath.Join(dir, "report.txt"), filepath.Join(dir, "sub")}
	enc, err := run(t, paths, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "Taxes 2026 (encrypted).7z")
	if err := os.Rename(enc, moved); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(moved)
	os.WriteFile(filepath.Join(parent, "Taxes 2026"), []byte("a file with the name"), 0o644)

	j, _ := job([]string{moved})
	if _, err := Run(context.Background(), j, Options{Password: "wrong"}); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong password: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, j, Options{Password: pw}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(parent, "~lock4win-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	var files []string
	o := Options{Password: pw, File: func(name string) { files = append(files, name) }}
	dec, err := Run(context.Background(), j, o)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dec) != "Taxes 2026 (2)" {
		t.Errorf("extracted to %s", filepath.Base(dec))
	}
	if n := names(extracted(t, dec)); n != "report.txt sub/ sub/invoice.txt sub/Überweisung.txt" {
		t.Errorf("names %s", n)
	}
	if len(files) != 3 {
		t.Errorf("File called for %v", files)
	}
	dec2, err := Run(context.Background(), j, o)
	if err != nil || filepath.Base(dec2) != "Taxes 2026 (3)" {
		t.Errorf("again: %s %v", dec2, err)
	}
	if b, _ := os.ReadFile(filepath.Join(parent, "Taxes 2026")); string(b) != "a file with the name" {
		t.Error("the file with the name changed")
	}
}

func TestRenameDirNoReplace(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.MkdirAll(filepath.Join(a, "x"), 0o755)
	os.MkdirAll(b, 0o755) // empty: still taken
	if err := renameDirNoReplace(a, b); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(a, "x")); err != nil {
		t.Error("the folder moved")
	}
	if err := renameDirNoReplace(a, filepath.Join(dir, "c")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "c", "x")); err != nil {
		t.Error("not renamed")
	}
}
