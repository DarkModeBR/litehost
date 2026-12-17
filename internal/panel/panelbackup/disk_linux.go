//go:build linux

package panelbackup

import (
	"os"
	"path/filepath"
	"syscall"
)

// statFree returns the bytes available to unprivileged writes on the filesystem holding path.
func statFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// chownLike gives path (recursively, links not followed) the owner of dir when running as
// root: a restore run with sudo leaves the files to the panel's user, who owns the data dir.
func chownLike(dir, path string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	uid, gid := int(st.Uid), int(st.Gid)
	return filepath.WalkDir(path, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}

// openNoFollow makes an open fail on a final symlink.
const openNoFollow = syscall.O_NOFOLLOW
