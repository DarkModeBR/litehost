//go:build !linux

package panelbackup

import "math"

// statFree is only implemented on Linux; elsewhere it never limits.
func statFree(string) (uint64, error) { return math.MaxUint64, nil }

// chownLike only matters on Linux (the panel runs as its own user there).
func chownLike(string, string) error { return nil }

// openNoFollow: O_NOFOLLOW on Linux; the panel's restore only runs there.
const openNoFollow = 0
