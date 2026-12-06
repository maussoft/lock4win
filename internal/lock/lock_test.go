package lock

import (
	"bytes"
	"context"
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

// contents reads a zip into name -> data, with the password if it has one.
func contents(t *testing.T, path, password string) map[string]string {
	t.Helper()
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
	jobs, err := Plan(paths)
	if err != nil {
		return "", err
	}
	if len(jobs) != 1 {
		t.Fatalf("%d jobs", len(jobs))
	}
	return Run(context.Background(), jobs[0], o)
}

func TestFolderRoundTrip(t *testing.T) {
	dir := tree(t)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(enc) != "Taxes 2026 (encrypted).zip" {
		t.Errorf("name %q", filepath.Base(enc))
	}
	in, _ := Inspect(enc)
	if in.Format != Zip || !in.Encrypted {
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
	if filepath.Base(dec) != "Taxes 2026 (decrypted).zip" {
		t.Errorf("name %q", filepath.Base(dec))
	}
	in, _ = Inspect(dec)
	if in.Encrypted {
		t.Error("still encrypted")
	}
	if g := contents(t, dec, ""); names(g) != want || g["Taxes 2026/sub/Überweisung.txt"] != "ü" {
		t.Errorf("decrypted: %v", names(g))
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
	if filepath.Base(b) != "Taxes 2026 (encrypted 2).zip" || a == b {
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
	if filepath.Base(enc) != "Taxes 2026 (encrypted).zip" || filepath.Dir(enc) != dir {
		t.Errorf("output %s", enc)
	}
	if n := names(contents(t, enc, pw)); n != "report.txt sub/ sub/invoice.txt sub/Überweisung.txt" {
		t.Errorf("names %s", n)
	}
}

func TestMixed(t *testing.T) {
	dir := tree(t)
	enc, _ := run(t, []string{dir}, Options{Password: pw})
	_, err := Plan([]string{enc, filepath.Join(dir, "report.txt")})
	if !errors.Is(err, ErrMixed) {
		t.Errorf("got %v", err)
	}
}

func TestCancel(t *testing.T) {
	dir := tree(t)
	jobs, _ := Plan([]string{dir})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, jobs[0], Options{Password: pw}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*.zip"))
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

func sevenZip(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"7zz", "7z", "7za"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("7-Zip is not installed")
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
			got := contents(t, dec, "")
			if got["Taxes 2026/sub/invoice.txt"] != strings.Repeat("invoice line\n", 5000) {
				t.Errorf("contents: %s", names(got))
			}
			if _, ok := got["Taxes 2026/empty/"]; !ok {
				t.Errorf("empty folder missing: %s", names(got))
			}
		})
	}
}

// A 7z without a password, dropped on its own, has its contents encrypted.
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
	if filepath.Base(enc) != "plain (encrypted).zip" {
		t.Errorf("name %s", enc)
	}
	if !bytes.Contains([]byte(names(contents(t, enc, pw))), []byte("Taxes 2026/sub/invoice.txt")) {
		t.Error("contents missing")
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
// cancel, and when its own name is the name the new zip would get.
func TestOriginalUntouched(t *testing.T) {
	dir := tree(t)
	enc, err := run(t, []string{dir}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	// An encrypted zip called like the result of decrypting it.
	tricky := filepath.Join(filepath.Dir(enc), "Taxes 2026 (decrypted).zip")
	b, _ := os.ReadFile(enc)
	os.WriteFile(tricky, b, 0o444)

	for _, path := range []string{enc, tricky} {
		before := sum(t, path)
		if _, err := run(t, []string{path}, Options{Password: "wrong"}); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password: %v", err)
		}
		jobs, _ := Plan([]string{path})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		Run(ctx, jobs[0], Options{Password: pw})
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

	jobs, _ := Plan([]string{dir})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Run(ctx, jobs[0], Options{Password: pw})
	if _, err := Run(context.Background(), jobs[0], Options{}); err == nil {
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
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".zip") {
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

// Every file in a zip that lock4win writes has AES-256: the WinZip AES
// field (0x9901, AE-2) with strength 3. Never ZipCrypto. The reader
// reports the method inside the AES field, so the 99 of the file is not
// seen.
func TestOnlyAES(t *testing.T) {
	enc, err := run(t, []string{tree(t)}, Options{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(enc)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, f := range r.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		aes := bytes.Contains(f.Extra, []byte{0x01, 0x99, 0x07, 0x00, 0x02, 0x00, 'A', 'E', 0x03})
		if !f.IsEncrypted() || !aes {
			t.Errorf("%s: not AES-256", f.Name)
		}
	}
}
