//go:build !linux

package agent

// diskUsage is only implemented on Linux; elsewhere it reports zeros.
func diskUsage(string) (totalGB, usedGB float64) { return 0, 0 }
