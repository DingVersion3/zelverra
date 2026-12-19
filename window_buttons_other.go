//go:build !linux || !cgo || gtk3 || purego

package main

// showWindowButtons does nothing here: Windows and macOS draw the window's
// own minimise, maximise and close buttons, which WebviewWindowOptions
// leaves enabled.
func showWindowButtons() {}
