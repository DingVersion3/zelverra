//go:build !linux && !windows

package main

// Zelverra builds for Windows and Linux only. On any other system the build
// stops here, with the reason in the error.
var _ = Zelverra_builds_for_Windows_and_Linux_only
