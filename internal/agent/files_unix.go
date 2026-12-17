//go:build unix

package agent

import "syscall"

// Open flags for the file manager: a dir open that fails on anything but a directory, never
// follows a final symlink, and never blocks on a FIFO.
const (
	openDirFlag  = syscall.O_DIRECTORY
	openNoFollow = syscall.O_NOFOLLOW
	openNonblock = syscall.O_NONBLOCK
)
