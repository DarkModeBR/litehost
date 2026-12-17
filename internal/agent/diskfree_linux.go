//go:build linux

package agent

import "syscall"

// diskFree returns the bytes available to root's writes on the filesystem holding path.
func diskFree(path string) (uint64, error) {
	free, _, err := diskStat(path)
	return free, err
}

// diskStat returns the bytes available to root's writes and the total size of the filesystem
// holding path.
func diskStat(path string) (free, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}
