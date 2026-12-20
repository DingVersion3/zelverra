//go:build !linux

package desktop

// TrayHostMissing is "" on Windows, which always has a tray.
func TrayHostMissing() string { return "" }
