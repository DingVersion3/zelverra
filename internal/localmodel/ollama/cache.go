package ollama

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// The download cache (WithDownloadCache) holds verified release files by
// their asset name. Files are only ever copied in and out, never linked, so
// nothing Install does to its own copy can change the cached one.

func (m *Manager) cachePath(a Asset) string { return filepath.Join(m.cacheDir, a.Name) }

// cacheEntry returns a's path in the cache, or false when that path would
// not be a file directly inside the cache folder (an asset name with a
// separator or "..": the built-in names have none).
func (m *Manager) cacheEntry(a Asset) (string, bool) {
	p := m.cachePath(a)
	if a.Name == "" || a.Name == "." || a.Name == ".." || filepath.Base(a.Name) != a.Name || filepath.Dir(p) != m.cacheDir {
		return "", false
	}
	return p, true
}

// clearCacheEntry deletes whatever is at a's cache path when it is not a
// regular file (a link, a folder), and reports whether the path is now
// free or a regular file. Only a path directly inside the cache folder is
// ever deleted, and a link is deleted itself, never what it points to.
func (m *Manager) clearCacheEntry(a Asset) bool {
	p, ok := m.cacheEntry(a)
	if !ok {
		return false
	}
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	if info.Mode().IsRegular() {
		return true
	}
	return os.RemoveAll(p) == nil
}

// useCached copies the cached copy of a into part, when the cache has one
// of the right size, and reports whether it did. fetch then checks it like
// a resumed download that is already complete. A cached file of the wrong
// size, or anything there that is not a regular file, is deleted. The
// cache only saves downloads: nothing wrong with it fails an install.
func (m *Manager) useCached(ctx context.Context, a Asset, part string) (bool, error) {
	if m.cacheDir == "" {
		return false, nil
	}
	src, ok := m.cacheEntry(a)
	if !ok || !m.clearCacheEntry(a) {
		return false, nil
	}
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() {
		return false, nil
	}
	if info.Size() != a.Size {
		_ = os.Remove(src)
		return false, nil
	}
	if err := copyFile(ctx, src, part); err != nil {
		_ = os.Remove(part)
		return false, err
	}
	return true, nil
}

// saveCached copies the verified download part into the cache. The copy
// takes its final name only once complete, so the cache never holds a
// half-written file under an asset's name. Anything at that name that is
// not a regular file is cleared first; when it can't be, nothing is
// cached. Install logs an error from here and carries on.
func (m *Manager) saveCached(a Asset, part string) error {
	if m.cacheDir == "" {
		return nil
	}
	dst, ok := m.cacheEntry(a)
	if !ok {
		return fmt.Errorf("cache %q: not a file name", a.Name)
	}
	if err := os.MkdirAll(m.cacheDir, 0o700); err != nil {
		return fmt.Errorf("create download cache: %w", diskErr(err))
	}
	tmp, err := os.CreateTemp(m.cacheDir, a.Name+".*.tmp")
	if err != nil {
		return fmt.Errorf("create cached file: %w", diskErr(err))
	}
	tmpName := tmp.Name()
	tmp.Close()
	if err := copyFile(context.Background(), part, tmpName); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if !m.clearCacheEntry(a) {
		_ = os.Remove(tmpName)
		return fmt.Errorf("cache %s: something that is not a file is in the way", a.Name)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("move cached file into place: %w", err)
	}
	return nil
}

// copyFile copies src over dst, which it creates readable by its owner
// only.
func copyFile(ctx context.Context, src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(src), err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(dst), diskErr(err))
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", filepath.Base(dst), diskErr(cerr))
		}
	}()
	if _, err := io.Copy(out, &ctxReader{ctx: ctx, r: in}); err != nil {
		return fmt.Errorf("copy %s: %w", filepath.Base(src), diskErr(err))
	}
	return nil
}

// dropCached deletes a's cached copy, which failed its check.
func (m *Manager) dropCached(a Asset) {
	if p, ok := m.cacheEntry(a); ok {
		_ = os.Remove(p)
	}
}
