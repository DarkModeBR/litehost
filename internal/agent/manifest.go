package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"litehost/internal/zipx"
)

const maxManifestSize = 8 << 20

// Manifest maps a relative "/" path to the sha256 hex of the file.
type Manifest map[string]string

// HashTree hashes every regular file under dir, skipping ignored paths and
// symlinks (never dereferenced: the agent runs as root over bot-writable dirs).
func HashTree(dir string) (Manifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	m := Manifest{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if zipx.IsIgnored(slash) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // dirs, symlinks, devices, ...
		}
		sum, err := hashRootFile(root, rel)
		if err != nil {
			return err
		}
		m[slash] = sum
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// HashFiles hashes only the given "/" paths under dir (M17: an update must not re-read the
// data it kept). Missing, ignored and non-regular paths are left out; a path that leaves dir
// is an error. Symlinks are never followed out of dir (os.Root).
func HashFiles(dir string, paths []string) (Manifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	m := Manifest{}
	for _, p := range paths {
		if zipx.IsIgnored(p) {
			continue
		}
		rel := filepath.FromSlash(p)
		fi, err := root.Lstat(rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		sum, err := hashRootFile(root, rel)
		if err != nil {
			return nil, err
		}
		m[p] = sum
	}
	return m, nil
}

func hashRootFile(root *os.Root, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// LoadManifest reads a manifest; a missing file yields an empty manifest.
func LoadManifest(path string) (Manifest, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("manifest %q is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxManifestSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifestSize {
		return nil, fmt.Errorf("manifest %q exceeds %d bytes", path, maxManifestSize)
	}
	m := Manifest{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// Save writes the manifest atomically (temp file + rename), mode 0600.
func (m Manifest) Save(path string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(name, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// UpdatePlan says what an update may write and what bot data it must respect.
type UpdatePlan struct{ Write, DataFiles, Conflicts []string }

// PlanUpdate decides which zip paths may be written. A data file is a path in
// current that is absent from old or whose hash differs.
func PlanUpdate(current, old Manifest, zipPaths, overwrite []string, replaceAll bool) UpdatePlan {
	plan := UpdatePlan{Write: []string{}, DataFiles: []string{}, Conflicts: []string{}}
	isData := map[string]bool{}
	for p, h := range current {
		if oh, ok := old[p]; !ok || oh != h {
			isData[p] = true
			plan.DataFiles = append(plan.DataFiles, p)
		}
	}
	ow := map[string]bool{}
	for _, p := range overwrite {
		ow[p] = true
	}
	seen := map[string]bool{}
	for _, p := range zipPaths {
		if seen[p] {
			continue
		}
		seen[p] = true
		conflict := isData[p]
		if conflict {
			plan.Conflicts = append(plan.Conflicts, p)
		}
		if replaceAll || !conflict || ow[p] {
			plan.Write = append(plan.Write, p)
		}
	}
	sort.Strings(plan.Write)
	sort.Strings(plan.DataFiles)
	sort.Strings(plan.Conflicts)
	return plan
}

// NextManifest is the manifest after an update: entries of old whose hash
// still equals current's (untouched code), overridden by written entries.
func NextManifest(old, current, written Manifest) Manifest {
	next := Manifest{}
	for p, h := range old {
		if ch, ok := current[p]; ok && ch == h {
			next[p] = h
		}
	}
	for p, h := range written {
		next[p] = h
	}
	return next
}
