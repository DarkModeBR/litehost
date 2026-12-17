package agent

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"litehost/internal/zipx"
)

// Backup replaces prevDir with a copy of appDir minus ignored paths.
// Symlinks are skipped, never followed.
func Backup(appDir, prevDir string) error {
	if err := os.RemoveAll(prevDir); err != nil {
		return err
	}
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		return err
	}
	sroot, err := os.OpenRoot(appDir)
	if err != nil {
		return err
	}
	defer sroot.Close()
	return copyTree(sroot, appDir, prevDir)
}

// Restore deletes the non-ignored content of appDir and copies prevDir in.
// Ignored paths (node_modules, .venv, ...) stay untouched; links are removed
// as links, never dereferenced.
func Restore(prevDir, appDir string) error {
	// Validate prevDir before touching appDir: a failure must delete nothing.
	fi, err := os.Lstat(prevDir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("prev %q is not a real directory", prevDir)
	}
	proot, err := os.OpenRoot(prevDir)
	if err != nil {
		return err
	}
	defer proot.Close()
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(appDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := clearDir(root, "."); err != nil {
		return err
	}
	return copyTree(proot, prevDir, appDir)
}

// clearDir removes every non-ignored entry below rel (a directory in root).
func clearDir(root *os.Root, rel string) error {
	d, err := root.Open(rel)
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if rel == "." {
			child = e.Name()
		}
		if zipx.IsIgnored(filepath.ToSlash(child)) {
			continue
		}
		if e.Type().IsDir() {
			if err := clearDir(root, child); err != nil {
				return err
			}
			// May stay non-empty if it holds ignored paths; that is fine.
			_ = root.Remove(child)
			continue
		}
		if err := root.Remove(child); err != nil { // removes a link itself
			return err
		}
	}
	return nil
}

// copyTree copies regular files and dirs from src to dst, skipping ignored
// paths and anything that is not a regular file or directory (symlinks).
func copyTree(sroot *os.Root, src, dst string) error {
	droot, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer droot.Close()
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if zipx.IsIgnored(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				return err
			}
			if err := droot.MkdirAll(rel, 0o755); err != nil {
				return err
			}
			return droot.Chmod(rel, info.Mode().Perm())
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return copyFile(sroot, droot, rel, info.Mode().Perm())
		}
		return nil
	})
}

func copyFile(sroot, droot *os.Root, rel string, mode fs.FileMode) error {
	in, err := sroot.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	if dir := filepath.Dir(rel); dir != "." {
		if err := droot.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	out, err := droot.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return droot.Chmod(rel, mode)
}
