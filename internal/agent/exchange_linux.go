//go:build linux

package agent

import (
	"errors"

	"golang.org/x/sys/unix"
)

// exchangeDirs atomically swaps the paths a and b (renameat2 RENAME_EXCHANGE): at every
// instant each path names one complete tree. errExchangeUnsupported means the kernel or
// filesystem cannot do it and the caller must fall back.
func exchangeDirs(a, b string) error {
	err := unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
		return errExchangeUnsupported
	}
	return err
}
