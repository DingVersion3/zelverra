//go:build !windows

package secrets

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// syncDir flushes a directory, so a file just renamed or created in it
// survives a power loss. File systems that cannot flush a directory are
// skipped.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open folder to flush: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return fmt.Errorf("flush folder: %w", err)
	}
	return nil
}
