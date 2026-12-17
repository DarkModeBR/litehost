//go:build !linux

package main

// lockData only locks on Linux, where the panel runs in production.
func lockData(string) (func(), error) { return func() {}, nil }

// panelActive: there is no systemd service outside Linux (test hook).
var panelActive = func() bool { return false }
