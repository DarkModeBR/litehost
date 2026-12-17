//go:build !linux

package agent

// exchangeDirs is only available on Linux.
func exchangeDirs(a, b string) error { return errExchangeUnsupported }
