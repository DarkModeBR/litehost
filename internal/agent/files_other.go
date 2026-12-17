//go:build !unix

package agent

// Open flags for the file manager; the agent only runs on Linux, these keep tests building
// elsewhere (the handle's type is still checked after every open).
const (
	openDirFlag  = 0
	openNoFollow = 0
	openNonblock = 0
)
