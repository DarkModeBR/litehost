//go:build !linux

package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// pinnedDB, off Linux (where the agent never runs as root over other users' bots), opens the
// database by its path in app/, checked before and after the snapshot to be the file the walk
// found without leaving app/.
type pinnedDB struct {
	a    *archiver
	rel  string
	full string
	db   fs.FileInfo
}

func pinSQLite(a *archiver, rel string, _ *os.File, fi fs.FileInfo, _ string) (*pinnedDB, error) {
	p := &pinnedDB{a: a, rel: rel, full: filepath.Join(a.app, rel), db: fi}
	if !p.unchanged(nil) {
		return nil, errors.New("o caminho do banco não confere")
	}
	return p, nil
}

func (p *pinnedDB) src() string { return p.full }

func (p *pinnedDB) unchanged(*os.File) bool {
	real, err := filepath.EvalSymlinks(p.full)
	if err != nil || real != filepath.Join(p.a.realApp, p.rel) {
		return false
	}
	cur, err := os.Lstat(p.full)
	return err == nil && cur.Mode().IsRegular() && os.SameFile(cur, p.db)
}
