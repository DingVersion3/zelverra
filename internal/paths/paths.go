// Package paths says where Zelverra keeps its files on the user's computer.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

const appDirName = "Zelverra"

// DataDir returns the folder that holds the user's database and local files,
// creating it if needed. It sits in the operating system's per-user config
// folder: %AppData% on Windows, ~/Library/Application Support on macOS and
// ~/.config on Linux.
func DataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config folder: %w", err)
	}
	dir := filepath.Join(base, appDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create data folder: %w", err)
	}
	return dir, nil
}

// DatabaseFile is the SQLite file inside dir.
func DatabaseFile(dir string) string { return filepath.Join(dir, "zelverra.db") }

// FallbackKeyFile holds the key that encrypts secrets stored in the database
// when the operating system has no credential store.
func FallbackKeyFile(dir string) string { return filepath.Join(dir, "secrets.key") }
