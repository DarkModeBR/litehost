//go:build linux

package agent

import "syscall"

// diskUsage returns total and used GB of the filesystem holding path.
func diskUsage(path string) (totalGB, usedGB float64) {
	var st syscall.Statfs_t
	if path == "" || syscall.Statfs(path, &st) != nil {
		return 0, 0
	}
	const gb = 1024 * 1024 * 1024
	bs := float64(st.Bsize)
	return float64(st.Blocks) * bs / gb, float64(st.Blocks-st.Bfree) * bs / gb
}
