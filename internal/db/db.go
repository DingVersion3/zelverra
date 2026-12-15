// Package db opens Zelverra's SQLite database and keeps its schema current.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strings"

	"github.com/pressly/goose/v3"
	"modernc.org/sqlite" // pure-Go SQLite driver, registered as "sqlite"
)

func init() {
	// zelverra_lower(text) lower-cases all of Unicode the way Go's
	// strings.ToLower does. SQLite's own lower() only handles ASCII, so a
	// search for "école" would miss a title "ÉCOLE Teacher".
	sqlite.MustRegisterDeterministicScalarFunction("zelverra_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return strings.ToLower(v), nil
		case []byte:
			return strings.ToLower(string(v)), nil
		}
		return args[0], nil
	})
}

//go:embed migrations/*.sql
var migrations embed.FS

// Open opens (or creates) the database at path and applies every pending
// migration. Use ":memory:" for a throwaway database in tests. The database
// file and its -wal and -shm companions are readable by their owner only.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if err := createPrivate(path); err != nil {
		return nil, err
	}
	dsn := "file:" + path +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)"

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite allows one writer at a time. A single connection avoids
	// "database is locked" errors and keeps :memory: databases shared.
	conn.SetMaxOpenConns(1)

	if err := migrate(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	// SQLite creates -wal and -shm with the database file's mode, but files
	// left by an older version may still be readable by others.
	if err := makePrivate(path); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// ownerOnly is the mode of every database file.
const ownerOnly = 0o600

// usesFile reports whether path names a file on disk, not an in-memory
// database. Windows has no POSIX modes, so it is skipped there.
func usesFile(path string) bool {
	return path != "" && path != ":memory:" && runtime.GOOS != "windows"
}

// createPrivate makes sure the database file exists with mode 0600 before
// SQLite opens it, so it is never readable by others, even briefly.
func createPrivate(path string) error {
	if !usesFile(path) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, ownerOnly)
	if err != nil {
		return fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("create database file: %w", err)
	}
	if err := os.Chmod(path, ownerOnly); err != nil {
		return fmt.Errorf("make database file private: %w", err)
	}
	return nil
}

// makePrivate sets the database file and its -wal and -shm files to 0600.
// The -wal and -shm files may not exist.
func makePrivate(path string) error {
	if !usesFile(path) {
		return nil
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(name, ownerOnly); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("make database file private: %w", err)
		}
	}
	return nil
}

func migrate(ctx context.Context, conn *sql.DB) error {
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, fsys)
	if err != nil {
		return fmt.Errorf("create migration provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}
