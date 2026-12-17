//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// lockName is the file in the data dir whose flock the panel (serve) and restore-backup hold.
const lockName = ".litehost.lock"

// lockData takes the data dir's exclusive lock without waiting: the panel holds it while it
// serves and restore-backup while it swaps files, so neither runs under the other. The file
// is opened read-only and created 0644, so the panel's user can lock one root created.
func lockData(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("Outro processo do LiteHost está usando %s: o painel ou uma restauração de backup (restore-backup). Se for o painel, pare-o antes com sudo systemctl stop litehost-panel; se for uma restauração, espere ela terminar.", dir)
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// panelActive reports whether the litehost-panel service is running (test hook).
var panelActive = func() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	return exec.Command("systemctl", "is-active", "--quiet", "litehost-panel").Run() == nil
}
