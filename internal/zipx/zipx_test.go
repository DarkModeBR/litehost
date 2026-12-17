package zipx

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

type zopt func(w *zip.Writer)

// withSymlink adds a symlink entry.
func withSymlink(name, target string) zopt {
	return func(w *zip.Writer) {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(os.ModeSymlink | 0o777)
		f, _ := w.CreateHeader(h)
		f.Write([]byte(target))
	}
}

func makeZip(t *testing.T, files map[string]string, opts ...zopt) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range opts {
		o(w)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func inspect(t *testing.T, r *bytes.Reader, lim Limits) (*Listing, error) {
	t.Helper()
	return Inspect(r, r.Size(), lim)
}

func sorted(s []string) []string {
	sort.Strings(s)
	return s
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestInspectStripsSingleRootFolder(t *testing.T) {
	r := makeZip(t, map[string]string{
		"meubot/index.js":            "a",
		"meubot/package.json":        "{}",
		"__MACOSX/meubot/._index.js": "x",
	})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if l.Root != "meubot" {
		t.Fatalf("Root = %q", l.Root)
	}
	if got := sorted(l.Paths()); !eq(got, []string{"index.js", "package.json"}) {
		t.Fatalf("Paths = %v", got)
	}
}

func TestInspectBackslashPaths(t *testing.T) {
	r := makeZip(t, map[string]string{
		"meubot\\src\\a.js":    "a",
		"meubot\\package.json": "{}",
	})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if !l.Has("src/a.js") || !l.Has("package.json") {
		t.Fatalf("Paths = %v", l.Paths())
	}
}

func TestInspectNoRootWhenMultipleTopLevel(t *testing.T) {
	r := makeZip(t, map[string]string{"a.js": "a", "lib/b.js": "b"})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if l.Root != "" {
		t.Fatalf("Root = %q", l.Root)
	}
}

func TestInspectRejectsTraversal(t *testing.T) {
	for _, name := range []string{"../evil.sh", "/etc/x", "C:/x", "C:\\x", "a/../../b"} {
		r := makeZip(t, map[string]string{name: "x", "ok.js": "y"})
		_, err := inspect(t, r, DefaultLimits)
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("%q: err = %v", name, err)
		}
	}
}

func TestInspectRejectsSymlink(t *testing.T) {
	r := makeZip(t, map[string]string{"a.js": "x"}, withSymlink("link", "/etc/passwd"))
	_, err := inspect(t, r, DefaultLimits)
	if !errors.Is(err, ErrSymlink) {
		t.Fatalf("err = %v", err)
	}
}

func TestInspectLimits(t *testing.T) {
	r := makeZip(t, map[string]string{"a": "1", "b": "2", "c": "3"})
	if _, err := inspect(t, r, Limits{MaxFiles: 2, MaxTotalBytes: 1 << 20}); !errors.Is(err, ErrTooManyFiles) {
		t.Fatalf("files: err = %v", err)
	}
	r = makeZip(t, map[string]string{"a": "12345678901"})
	if _, err := inspect(t, r, Limits{MaxFiles: 10, MaxTotalBytes: 10}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bytes: err = %v", err)
	}
}

func TestInspectIgnoresDeps(t *testing.T) {
	r := makeZip(t, map[string]string{
		"index.js":                "a",
		"node_modules/x/index.js": "b",
		".venv/bin/python":        "c",
		"src/__pycache__/a.pyc":   "d",
		".git/HEAD":               "e",
		"src/.DS_Store":           "f",
		"Thumbs.db":               "g",
	})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Paths(); !eq(got, []string{"index.js"}) {
		t.Fatalf("Paths = %v", got)
	}
}

func TestInspectEmpty(t *testing.T) {
	r := makeZip(t, map[string]string{"node_modules/x.js": "a", ".git/HEAD": "b"})
	if _, err := inspect(t, r, DefaultLimits); !errors.Is(err, ErrEmpty) {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractToOnly(t *testing.T) {
	r := makeZip(t, map[string]string{"meubot/a.js": "AAA", "meubot/b.js": "BBB"})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	written, err := ExtractTo(l, dest, func(p string) bool { return p == "a.js" })
	if err != nil {
		t.Fatal(err)
	}
	if !eq(written, []string{"a.js"}) {
		t.Fatalf("written = %v", written)
	}
	b, err := os.ReadFile(filepath.Join(dest, "a.js"))
	if err != nil || string(b) != "AAA" {
		t.Fatalf("a.js = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "b.js")); !os.IsNotExist(err) {
		t.Fatalf("b.js should not exist: %v", err)
	}
}

func TestExtractNestedAndAll(t *testing.T) {
	r := makeZip(t, map[string]string{"src/deep/a.js": "A", "b.js": "B"})
	l, _ := inspect(t, r, DefaultLimits)
	dest := t.TempDir()
	written, err := ExtractTo(l, dest, nil)
	if err != nil || len(written) != 2 {
		t.Fatalf("written=%v err=%v", written, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "src", "deep", "a.js")); string(b) != "A" {
		t.Fatalf("nested content %q", b)
	}
}

func TestReadFile(t *testing.T) {
	r := makeZip(t, map[string]string{"meubot/package.json": "0123456789"})
	l, _ := inspect(t, r, DefaultLimits)
	b, err := l.ReadFile("package.json", 100)
	if err != nil || string(b) != "0123456789" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := l.ReadFile("package.json", 5); err == nil {
		t.Fatal("expected error for oversize")
	}
	if _, err := l.ReadFile("nope", 5); err == nil {
		t.Fatal("expected error for missing")
	}
}

func TestIsIgnored(t *testing.T) {
	if !IsIgnored("a/node_modules/b") || !IsIgnored("x/Thumbs.db") || IsIgnored("src/a.js") {
		t.Fatal("IsIgnored wrong")
	}
}

func TestExtractDoesNotFollowSymlinks(t *testing.T) {
	base := t.TempDir()
	dest := filepath.Join(base, "dest")
	outside := filepath.Join(base, "outside")
	outsideDir := filepath.Join(base, "outdir")
	for _, d := range []string{dest, outside, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dest, "index.js")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(dest, "src")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	r := makeZip(t, map[string]string{"index.js": "PWNED", "src/a.js": "PWNED", "ok.js": "fine"})
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	ExtractTo(l, dest, nil) // may error on the symlinked dir; must not escape
	if b, _ := os.ReadFile(secret); string(b) != "ORIGINAL" {
		t.Fatalf("outside file modified: %q", b)
	}
	if ents, _ := os.ReadDir(outsideDir); len(ents) != 0 {
		t.Fatalf("files created outside dest: %v", ents)
	}
}

// withMode adds a file entry with the given permission bits.
func withMode(name, content string, mode os.FileMode) zopt {
	return func(w *zip.Writer) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		f, _ := w.CreateHeader(h)
		f.Write([]byte(content))
	}
}

func TestExtractKeepExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permission bits on Windows")
	}
	r := makeZip(t, nil, withMode("run.sh", "#!/bin/sh", 0o750), withMode("data.txt", "d", 0o666), withMode("ro.txt", "r", 0o400))
	l, err := inspect(t, r, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	keep := t.TempDir()
	if _, err := ExtractToKeepExec(l, keep, nil); err != nil {
		t.Fatal(err)
	}
	plain := t.TempDir()
	if _, err := ExtractTo(l, plain, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, name string
		want      os.FileMode
	}{
		{keep, "run.sh", 0o754}, {keep, "data.txt", 0o644}, {keep, "ro.txt", 0o644},
		{plain, "run.sh", 0o644}, {plain, "data.txt", 0o644},
	} {
		fi, err := os.Stat(filepath.Join(c.dir, c.name))
		if err != nil || fi.Mode().Perm() != c.want {
			t.Errorf("%s in %s: %v %v, want %v", c.name, c.dir, fi.Mode(), err, c.want)
		}
	}
}
