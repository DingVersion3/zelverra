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

// useCached copies the cached copy of a into part, when the cache has one
// of the right size, and reports whether it did. fetch then checks it like
// a resumed download that is already complete. A cached file of the wrong
// size is deleted.
func (m *Manager) useCached(ctx context.Context, a Asset, part string) (bool, error) {
	if m.cacheDir == "" {
		return false, nil
	}
	src := m.cachePath(a)
	info, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check cached file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() != a.Size {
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
// half-written file under an asset's name.
func (m *Manager) saveCached(a Asset, part string) error {
	if m.cacheDir == "" {
		return nil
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
	if err := os.Rename(tmpName, m.cachePath(a)); err != nil {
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
