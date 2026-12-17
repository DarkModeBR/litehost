//go:build !linux

package agent

import "math"

// diskFree is only implemented on Linux; elsewhere it never limits.
func diskFree(string) (uint64, error) { return math.MaxUint64, nil }
