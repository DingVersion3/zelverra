//go:build windows

package secrets

// syncDir does nothing: Windows does not support flushing a directory
// handle the way Go opens one.
func syncDir(string) error { return nil }
