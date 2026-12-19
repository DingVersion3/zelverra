//go:build !linux

package desktop

// TrayHostMissing is "" on Windows and macOS: both always have a tray.
func TrayHostMissing() string { return "" }
