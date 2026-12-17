package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"litehost/internal/zipx"
)

// Backup replaces prevDir with a copy of appDir minus ignored paths. The copy
// goes to a sibling temp dir first; prevDir is replaced only after it fully
// succeeded, so a failed backup leaves the old prevDir untouched.
// Symlinks are skipped, never followed.
func Backup(appDir, prevDir string) error {
	sroot, err := os.OpenRoot(appDir)
	if err != nil {
		return err
	}
	defer sroot.Close()
	tmp, err := os.MkdirTemp(filepath.Dir(prevDir), filepath.Base(prevDir)+".tmp-")
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o700); err != nil { // root-only: the bots never read prev/ (M3)
		os.RemoveAll(tmp)
		return err
	}
	if err := copyTree(sroot, appDir, tmp); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	// Swap: move the old prev aside, put the new one in place, then drop the
	// old one. A failure puts the old rollback point back.
	aside := ""
	if _, err := os.Lstat(prevDir); err == nil {
		aside = prevDir + ".old-" + filepath.Base(tmp)[len(filepath.Base(prevDir))+5:]
		if err := os.Rename(prevDir, aside); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, prevDir); err != nil {
		if aside != "" {
			_ = os.Rename(aside, prevDir)
		}
		os.RemoveAll(tmp)
		return err
	}
	if aside != "" {
		_ = os.RemoveAll(aside)
	}
	return nil
}

// ErrRestorePreflight marks a RestoreCode failure that happened before app was touched.
var ErrRestorePreflight = errors.New("restore preflight failed")

// RestoreCode puts the previous CODE back and never rolls back bot data.
// Code = paths of prevM (found in prevDir). Data = files currently in appDir
// that are absent from curM or whose hash differs. Unchanged current code
// that is not in prevM is removed; every prevM path is copied unless it is
// currently a data file. All access goes through os.Root, never following links.
func RestoreCode(prevDir, appDir string, prevM, curM Manifest) error {
	pre := func(err error) error { return fmt.Errorf("%w: %v", ErrRestorePreflight, err) }
	fi, err := os.Lstat(prevDir)
	if err != nil {
		return pre(err)
	}
	if !fi.IsDir() {
		return pre(fmt.Errorf("prev %q is not a real directory", prevDir))
	}
	proot, err := os.OpenRoot(prevDir)
	if err != nil {
		return pre(err)
	}
	defer proot.Close()
	cur, err := HashTree(appDir)
	if err != nil {
		return pre(err)
	}
	modes := map[string]fs.FileMode{}
	for p := range prevM {
		st, err := proot.Lstat(filepath.FromSlash(p))
		if err != nil || !st.Mode().IsRegular() {
			return pre(fmt.Errorf("arquivo %q ausente em prev", p))
		}
		modes[p] = st.Mode().Perm()
	}
	root, err := os.OpenRoot(appDir)
	if err != nil {
		return pre(err)
	}
	defer root.Close()
	isData := func(p string) bool {
		h, ok := cur[p]
		return ok && curM[p] != h
	}
	for p, h := range curM {
		if _, inPrev := prevM[p]; inPrev {
			continue
		}
		if ch, ok := cur[p]; ok && ch == h {
			if err := root.Remove(filepath.FromSlash(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for p := range prevM {
		if isData(p) {
			continue
		}
		rel := filepath.FromSlash(p)
		if st, err := root.Lstat(rel); err == nil && st.Mode()&os.ModeSymlink != 0 {
			if err := root.Remove(rel); err != nil {
				return err
			}
		}
		if err := copyFile(proot, root, rel, modes[p]); err != nil {
			return err
		}
	}
	return nil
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
