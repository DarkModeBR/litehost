package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"litehost/internal/protocol"
)

// DefaultPanelBackupDir is where a machine keeps the backups of the panel it holds.
const DefaultPanelBackupDir = "/var/lib/litehost/panel-backups" // = <DefaultLayout.DataRoot>/panel-backups

// panelKeep is how many confirmed panel backups a holder keeps.
const panelKeep = 7

// PanelStore keeps backups of the panel on this machine: <Dir>/<AAAAMMDD-HHMMSS>.zip (dir
// 0700, files 0600, root only). A put writes <name>.zip.part; only Confirm, with the exact
// size the panel sent, makes it <name>.zip and then prunes to the newest 7 final copies.
// Use it by pointer; the zero value with Dir set is ready.
type PanelStore struct {
	Dir string

	tracker putTracker // key: name

	confirmWait time.Duration                        // test hook; defaults to 60 s
	create      func(name string) (storeFile, error) // test hook; defaults to an 0600 file
	diskStat    diskStatFunc                         // test hook; defaults to the real filesystem
}

func validPanelName(name string) error {
	if !protocol.ValidPanelBackupName(name) {
		return fmt.Errorf("nome de backup do painel inválido: %q", name)
	}
	return nil
}

func (s *PanelStore) final(name string) string { return filepath.Join(s.Dir, name+".zip") }
func (s *PanelStore) part(name string) string  { return s.final(name) + ".part" }

func (s *PanelStore) mkdir() error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(s.Dir, 0o700)
}

// Put writes the panel backup read from r as <name>.zip.part. On any error the partial file
// is removed. Partial files of earlier puts that are not being written are removed too (a
// panel that died before confirming leaves one).
func (s *PanelStore) Put(name string, r io.Reader) (int64, error) {
	if err := validPanelName(name); err != nil {
		return 0, err
	}
	st, err := s.tracker.start(name)
	if err != nil {
		return 0, err
	}
	n, err := s.put(name, r)
	s.tracker.finish(st, n, err)
	return n, err
}

func (s *PanelStore) put(name string, r io.Reader) (int64, error) {
	if err := s.mkdir(); err != nil {
		return 0, writeFailure(err)
	}
	if _, err := os.Lstat(s.final(name)); err == nil {
		return 0, errBackupExists
	}
	s.removeStaleParts(name)
	return writePart(s.part(name), r, s.create, s.diskStat)
}

// removeStaleParts drops the .part files of puts other than keep that are not in flight.
func (s *PanelStore) removeStaleParts(keep string) {
	parts, _ := filepath.Glob(filepath.Join(s.Dir, "*.zip.part"))
	for _, p := range parts {
		name := strings.TrimSuffix(filepath.Base(p), ".zip.part")
		if name == keep || s.tracker.inFlight(name) {
			continue
		}
		_ = os.Remove(p)
	}
}

// removeParts deletes every partial file (agent start: nothing is in flight).
func (s *PanelStore) removeParts() {
	parts, _ := filepath.Glob(filepath.Join(s.Dir, "*.zip.part"))
	for _, p := range parts {
		_ = os.Remove(p)
	}
}

// Confirm is the commit point of a panel-put: it waits (up to 60 s) for the put of name to
// finish — also one that has not started yet — and, if <name>.zip.part has exactly size bytes,
// renames it to <name>.zip and keeps only the newest 7 copies. Otherwise the partial file is
// removed and the put's failure reason (or the size mismatch) returned.
func (s *PanelStore) Confirm(ctx context.Context, name string, size int64) error {
	if err := validPanelName(name); err != nil {
		return err
	}
	wait := s.confirmWait
	if wait <= 0 {
		wait = defaultConfirmWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	present := func() bool {
		_, perr := os.Lstat(s.part(name))
		_, ferr := os.Lstat(s.final(name))
		return perr == nil || ferr == nil
	}
	if err := s.tracker.await(ctx, name, present); err != nil {
		if !errors.Is(err, errStillWriting) {
			_ = os.Remove(s.part(name))
		}
		return err
	}
	if fi, err := os.Lstat(s.final(name)); err == nil && fi.Mode().IsRegular() && fi.Size() == size {
		return nil // already confirmed (a retried confirm)
	}
	fi, err := os.Lstat(s.part(name))
	if err != nil || !fi.Mode().IsRegular() {
		return errBackupMissing
	}
	if fi.Size() != size {
		_ = os.Remove(s.part(name))
		return fmt.Errorf("O backup gravado tem tamanho diferente do enviado (%d de %d bytes).", fi.Size(), size)
	}
	if err := os.Rename(s.part(name), s.final(name)); err != nil {
		_ = os.Remove(s.part(name))
		return writeFailure(err)
	}
	syncDir(s.Dir)
	s.prune(name)
	return nil
}

// List returns the names of the confirmed panel backups held here, oldest first.
func (s *PanelStore) List() []string {
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".zip")
		if ok && e.Type().IsRegular() && protocol.ValidPanelBackupName(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out) // AAAAMMDD-HHMMSS sorts by time
	return out
}

// prune keeps panelKeep confirmed copies: keep (the copy just confirmed, which the panel now
// counts as its backup, even when its name sorts older than the others, as after a clock or
// time-zone change) and the newest of the rest. Partial files and anything else in the dir
// are never touched.
func (s *PanelStore) prune(keep string) {
	var others []string
	for _, n := range s.List() {
		if n != keep {
			others = append(others, n)
		}
	}
	for len(others) > panelKeep-1 {
		if err := os.Remove(s.final(others[0])); err != nil {
			slog.Warn("falha ao apagar backup antigo do painel", "name", others[0], "error", err.Error())
		}
		others = others[1:]
	}
}
