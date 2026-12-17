// Package zipx inspects and extracts untrusted zip archives safely.
package zipx

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Limits bound what Inspect accepts.
type Limits struct {
	MaxFiles      int
	MaxTotalBytes uint64
}

// DefaultLimits are the limits used for bot uploads.
var DefaultLimits = Limits{MaxFiles: 20000, MaxTotalBytes: 1 << 30}

var (
	ErrUnsafePath   = errors.New("o zip contém um caminho inseguro")
	ErrSymlink      = errors.New("o zip contém um link simbólico, que não é permitido")
	ErrTooManyFiles = errors.New("o zip contém arquivos demais")
	ErrTooLarge     = errors.New("o conteúdo do zip descompactado é grande demais")
	ErrEmpty        = errors.New("o zip não contém nenhum arquivo útil")
)

// Entry is one extractable file. Path is relative to Listing.Root, with "/" separators.
type Entry struct {
	Path string
	Size uint64
	file *zip.File
}

// Listing is the result of Inspect. The caller must keep the io.ReaderAt
// passed to Inspect open while using ReadFile or ExtractTo.
type Listing struct {
	Root       string
	Files      []Entry
	TotalBytes uint64
	zr         *zip.Reader
}

var ignoredSegments = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, ".git": true, "__MACOSX": true,
}

var ignoredBasenames = map[string]bool{".DS_Store": true, "Thumbs.db": true}

// IsIgnored reports whether a path is dependency/junk content that is never kept.
func IsIgnored(path string) bool {
	segs := strings.Split(strings.ReplaceAll(path, "\\", "/"), "/")
	for _, s := range segs {
		if ignoredSegments[s] {
			return true
		}
	}
	return ignoredBasenames[segs[len(segs)-1]]
}

func hasDriveLetter(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// normalize converts an entry name to a clean "/" path or reports it unsafe.
func normalize(name string) (string, error) {
	n := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(n, "/") || hasDriveLetter(n) || strings.ContainsRune(n, 0) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	var out []string
	for _, s := range strings.Split(n, "/") {
		switch s {
		case "", ".":
		case "..":
			return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
		default:
			out = append(out, s)
		}
	}
	return strings.Join(out, "/"), nil
}

// Inspect reads the zip directory and validates it without extracting anything.
func Inspect(r io.ReaderAt, size int64, lim Limits) (*Listing, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("zip inválido: %w", err)
	}
	type item struct {
		path string
		f    *zip.File
	}
	var items []item
	var total uint64
	for _, f := range zr.File {
		p, err := normalize(f.Name)
		if err != nil {
			return nil, err
		}
		if p == "" {
			continue
		}
		if IsIgnored(p) {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %q", ErrSymlink, f.Name)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(strings.ReplaceAll(f.Name, "\\", "/"), "/") {
			continue
		}
		if len(items)+1 > lim.MaxFiles {
			return nil, ErrTooManyFiles
		}
		if f.UncompressedSize64 > lim.MaxTotalBytes || total+f.UncompressedSize64 > lim.MaxTotalBytes {
			return nil, ErrTooLarge
		}
		total += f.UncompressedSize64
		items = append(items, item{p, f})
	}
	if len(items) == 0 {
		return nil, ErrEmpty
	}

	root := ""
	first := strings.SplitN(items[0].path, "/", 2)
	if len(first) == 2 {
		root = first[0]
		for _, it := range items {
			if !strings.HasPrefix(it.path, root+"/") {
				root = ""
				break
			}
		}
	}

	l := &Listing{Root: root, TotalBytes: total, zr: zr}
	for _, it := range items {
		p := it.path
		if root != "" {
			p = strings.TrimPrefix(p, root+"/")
		}
		l.Files = append(l.Files, Entry{Path: p, Size: it.f.UncompressedSize64, file: it.f})
	}
	return l, nil
}

// Paths returns all file paths, relative to Root.
func (l *Listing) Paths() []string {
	out := make([]string, len(l.Files))
	for i, e := range l.Files {
		out[i] = e.Path
	}
	return out
}

// Has reports whether path is in the listing.
func (l *Listing) Has(path string) bool {
	return l.find(path) != nil
}

func (l *Listing) find(path string) *Entry {
	for i := range l.Files {
		if l.Files[i].Path == path {
			return &l.Files[i]
		}
	}
	return nil
}

// ReadFile returns the content of path, failing if it exceeds max bytes.
func (l *Listing) ReadFile(path string, max int64) ([]byte, error) {
	e := l.find(path)
	if e == nil {
		return nil, fmt.Errorf("arquivo não encontrado no zip: %s", path)
	}
	rc, err := e.file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("arquivo %s excede o limite de %d bytes", path, max)
	}
	return b, nil
}

// ExtractTo writes the selected files under dest (all if only is nil) and
// returns the relative paths written.
//
// All filesystem access goes through an os.Root, so neither pre-existing
// symlinks in dest (e.g. planted by the bot's user) nor entry names can make
// it touch anything outside dest. A symlink found at a file's own path is
// removed and replaced by a regular file (never written through); a symlinked
// directory that leads outside dest makes ExtractTo return an error.
func ExtractTo(l *Listing, dest string, only func(path string) bool) (written []string, err error) {
	return extractAll(l, dest, only, false)
}

// ExtractToKeepExec is ExtractTo for archives the agent made itself (backups): files keep
// the execute bits recorded in the zip (mode 0644 plus the entry's x bits), so scripts and
// binaries still run after a restore. Uploads use ExtractTo, which always writes 0644.
func ExtractToKeepExec(l *Listing, dest string, only func(path string) bool) (written []string, err error) {
	return extractAll(l, dest, only, true)
}

func extractAll(l *Listing, dest string, only func(path string) bool, keepExec bool) (written []string, err error) {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, e := range l.Files {
		if only != nil && !only(e.Path) {
			continue
		}
		if err := extractOne(root, e); err != nil {
			return written, err
		}
		if x := e.file.Mode().Perm() & 0o111; keepExec && x != 0 {
			if err := root.Chmod(filepath.FromSlash(e.Path), 0o644|x); err != nil {
				return written, err
			}
		}
		written = append(written, e.Path)
	}
	return written, nil
}

func extractOne(root *os.Root, e Entry) (err error) {
	rel := filepath.FromSlash(e.Path)
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("%w: %q: %v", ErrUnsafePath, e.Path, err)
		}
	}
	if fi, lerr := root.Lstat(rel); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		if err := root.Remove(rel); err != nil {
			return err
		}
	}
	rc, err := e.file.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := root.OpenFile(rel, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("%w: %q: %v", ErrUnsafePath, e.Path, err)
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			root.Remove(rel)
		}
	}()
	n, err := io.Copy(out, io.LimitReader(rc, int64(e.Size)+1))
	if err != nil {
		return err
	}
	if uint64(n) > e.Size {
		return fmt.Errorf("%w: %q excede o tamanho declarado", ErrTooLarge, e.Path)
	}
	return nil
}
