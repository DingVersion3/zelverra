package ollama

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Extraction errors.
var (
	// ErrUnsafeArchive means an archive entry would land outside the
	// target folder, or is a kind of file Zelverra does not unpack.
	ErrUnsafeArchive = errors.New("the archive has an unsafe entry")
	// ErrArchiveTooLarge means the archive unpacks to more than the cap.
	ErrArchiveTooLarge = errors.New("the archive unpacks to too much data")
)

const (
	// maxUnpacked caps the bytes all of an install's archives may unpack
	// to. The linux/amd64 release unpacks to 2.7 GB; with its AMD
	// libraries, about 4.5 GB.
	maxUnpacked int64 = 8 << 30
	// maxEntries caps how many entries an archive may have.
	maxEntries = 100_000
	// maxZstdWindow caps the zstd decoder's window, and so its memory.
	maxZstdWindow = 128 << 20
)

// budget is what is left of maxUnpacked across one install's archives.
type budget struct{ left int64 }

func (b *budget) take(n int64) error {
	if n < 0 || n > b.left {
		return ErrArchiveTooLarge
	}
	b.left -= n
	return nil
}

// extractArchive unpacks the archive at src into dest, which must exist,
// choosing the format by the archive's name.
func extractArchive(ctx context.Context, src, name, dest string, b *budget) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()
	x := &extractor{root: dest, budget: b}
	switch {
	case strings.HasSuffix(name, ".tar.zst"):
		zr, err := zstd.NewReader(f, zstd.WithDecoderMaxWindow(maxZstdWindow), zstd.WithDecoderConcurrency(2))
		if err != nil {
			return fmt.Errorf("open zstd stream: %w", err)
		}
		defer zr.Close()
		return x.tar(ctx, zr)
	case strings.HasSuffix(name, ".tgz"), strings.HasSuffix(name, ".tar.gz"):
		gr, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("open gzip stream: %w", err)
		}
		defer gr.Close()
		return x.tar(ctx, gr)
	case strings.HasSuffix(name, ".zip"):
		info, err := f.Stat()
		if err != nil {
			return fmt.Errorf("check archive: %w", err)
		}
		zr, err := zip.NewReader(f, info.Size())
		if err != nil {
			return fmt.Errorf("open zip archive: %w", err)
		}
		return x.zip(ctx, zr)
	}
	return fmt.Errorf("unknown archive type: %s", name)
}

// extractor writes archive entries under root, refusing any that would
// escape it.
type extractor struct {
	root    string
	budget  *budget
	entries int
}

func (x *extractor) tar(ctx context.Context, r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar archive: %w", err)
		}
		if err := x.count(); err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = x.dir(hdr.Name)
		case tar.TypeReg:
			err = x.file(ctx, hdr.Name, hdr.FileInfo().Mode(), hdr.Size, tr)
		case tar.TypeSymlink:
			err = x.symlink(hdr.Name, hdr.Linkname)
		case tar.TypeLink:
			err = x.hardlink(hdr.Name, hdr.Linkname)
		case tar.TypeXGlobalHeader:
			continue
		default:
			err = fmt.Errorf("%w: %q has type %q", ErrUnsafeArchive, hdr.Name, hdr.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) zip(ctx context.Context, zr *zip.Reader) error {
	for _, zf := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := x.count(); err != nil {
			return err
		}
		mode := zf.Mode()
		var err error
		switch {
		case mode.IsDir():
			err = x.dir(zf.Name)
		case mode&fs.ModeSymlink != 0:
			err = x.zipSymlink(zf)
		case mode.IsRegular():
			if zf.UncompressedSize64 > uint64(maxUnpacked) {
				return ErrArchiveTooLarge
			}
			err = x.zipFile(ctx, zf, mode)
		default:
			err = fmt.Errorf("%w: %q has mode %v", ErrUnsafeArchive, zf.Name, mode)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (x *extractor) zipFile(ctx context.Context, zf *zip.File, mode fs.FileMode) error {
	rc, err := zf.Open()
	if err != nil {
		return fmt.Errorf("open %q in zip: %w", zf.Name, err)
	}
	defer rc.Close()
	return x.file(ctx, zf.Name, mode, int64(zf.UncompressedSize64), rc)
}

func (x *extractor) zipSymlink(zf *zip.File) error {
	rc, err := zf.Open()
	if err != nil {
		return fmt.Errorf("open %q in zip: %w", zf.Name, err)
	}
	defer rc.Close()
	target, err := io.ReadAll(io.LimitReader(rc, 4096))
	if err != nil {
		return fmt.Errorf("read link %q in zip: %w", zf.Name, err)
	}
	return x.symlink(zf.Name, string(target))
}

func (x *extractor) count() error {
	x.entries++
	if x.entries > maxEntries {
		return fmt.Errorf("%w: more than %d entries", ErrArchiveTooLarge, maxEntries)
	}
	return nil
}

// localName checks an entry name and returns it as a cleaned relative
// slash path. It refuses absolute paths, "..", backslashes, colons (drive
// letters and Windows streams) and names Windows reserves.
func localName(name string) (string, error) {
	clean := strings.TrimPrefix(name, "./")
	clean = strings.TrimSuffix(clean, "/")
	if clean == "" || clean == "." ||
		strings.ContainsAny(clean, "\\:\x00") ||
		path.IsAbs(clean) || !filepath.IsLocal(filepath.FromSlash(clean)) ||
		path.Clean(clean) != clean {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	return clean, nil
}

// target returns where an entry goes, after checking that no folder on the
// way there is a symlink: a link unpacked earlier must not redirect later
// entries. It returns "" for the archive's top folder entry ("./").
func (x *extractor) target(name string) (string, error) {
	if strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/") == "" || name == "." {
		return "", nil
	}
	rel, err := localName(name)
	if err != nil {
		return "", err
	}
	parts := strings.Split(rel, "/")
	cur := x.root
	for _, p := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, p)
		info, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return "", fmt.Errorf("create folder: %w", diskErr(err))
			}
		case err != nil:
			return "", fmt.Errorf("check folder: %w", err)
		case !info.IsDir():
			return "", fmt.Errorf("%w: %q goes through a link or file", ErrUnsafeArchive, name)
		}
	}
	return filepath.Join(cur, parts[len(parts)-1]), nil
}

func (x *extractor) dir(name string) error {
	dst, err := x.target(name)
	if err != nil || dst == "" {
		return err
	}
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(dst, 0o755); err != nil {
			return fmt.Errorf("create folder: %w", diskErr(err))
		}
		return nil
	case err != nil:
		return fmt.Errorf("check folder: %w", err)
	case !info.IsDir():
		return fmt.Errorf("%w: folder %q is already a file or link", ErrUnsafeArchive, name)
	}
	return nil
}

// file writes one regular file. Only the executable bits of mode are kept:
// files are 0755 or 0644. A regular file already at the path (a second
// archive of the same release) is replaced; a link there is refused.
func (x *extractor) file(ctx context.Context, name string, mode fs.FileMode, size int64, r io.Reader) (err error) {
	dst, err := x.target(name)
	if err != nil {
		return err
	}
	if dst == "" {
		return fmt.Errorf("%w: file entry with no name", ErrUnsafeArchive)
	}
	if err := x.budget.take(size); err != nil {
		return err
	}
	if info, err := os.Lstat(dst); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: %q is already a folder or link", ErrUnsafeArchive, name)
		}
		if err := os.Remove(dst); err != nil {
			return fmt.Errorf("replace file: %w", err)
		}
	}
	perm := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create file: %w", diskErr(err))
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close file: %w", diskErr(cerr))
		}
	}()
	// Read one byte past size so an entry longer than declared shows up.
	n, err := io.Copy(f, &ctxReader{ctx: ctx, r: io.LimitReader(r, size+1)})
	if err != nil {
		return fmt.Errorf("unpack %q: %w", name, diskErr(err))
	}
	if n != size {
		return fmt.Errorf("%w: %q is not the size it says", ErrUnsafeArchive, name)
	}
	return nil
}

// symlink creates a relative link that points inside root.
func (x *extractor) symlink(name, linkname string) error {
	dst, err := x.target(name)
	if err != nil {
		return err
	}
	if dst == "" {
		return fmt.Errorf("%w: link entry with no name", ErrUnsafeArchive)
	}
	rel, _ := filepath.Rel(x.root, dst)
	if linkname == "" || strings.ContainsAny(linkname, "\\:\x00") || path.IsAbs(linkname) || filepath.IsAbs(linkname) {
		return fmt.Errorf("%w: link %q points to %q", ErrUnsafeArchive, name, linkname)
	}
	if err := x.checkLinkTarget(path.Dir(filepath.ToSlash(rel)), linkname); err != nil {
		return fmt.Errorf("%w: link %q %v", ErrUnsafeArchive, name, err)
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%w: %q appears twice", ErrUnsafeArchive, name)
	}
	if err := os.Symlink(filepath.FromSlash(linkname), dst); err != nil {
		return fmt.Errorf("create link: %w", diskErr(err))
	}
	return nil
}

// checkLinkTarget follows linkname from dir (both slash paths relative to
// root) one part at a time, against what is already unpacked: it must stay
// inside root and must not pass through a link already on disk. Checking
// the name alone is not enough: with a/s -> .., the target a/s/.. looks
// like "a" but is root's parent. A part not unpacked yet is taken as
// written; checkLinks catches a link created there later.
func (x *extractor) checkLinkTarget(dir, linkname string) error {
	var stack []string
	if dir != "." && dir != "" {
		stack = strings.Split(dir, "/")
	}
	var parts []string
	for _, part := range strings.Split(linkname, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	for i, part := range parts {
		if part == ".." {
			if len(stack) == 0 {
				return errors.New("points outside the folder")
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, part)
		if i == len(parts)-1 {
			// A link to a link (libfoo.so -> libfoo.so.1) is fine: that
			// link's own target was checked when it was made.
			break
		}
		info, err := os.Lstat(filepath.Join(x.root, filepath.FromSlash(strings.Join(stack, "/"))))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("could not be checked: %v", err)
		case info.Mode()&fs.ModeSymlink != 0:
			return errors.New("points through another link")
		}
	}
	return nil
}

// checkLinks resolves every link under root and refuses any that does not
// resolve to something inside it, whatever order the archive created the
// links in.
func checkLinks(root string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("check links: %w", err)
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("check links: %w", err)
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			return fmt.Errorf("%w: link %q does not resolve inside the folder", ErrUnsafeArchive, filepath.ToSlash(rel))
		}
		inside, err := filepath.Rel(realRoot, resolved)
		if err != nil || !filepath.IsLocal(inside) {
			return fmt.Errorf("%w: link %q resolves outside the folder", ErrUnsafeArchive, filepath.ToSlash(rel))
		}
		return nil
	})
}

// hardlink links name to an earlier regular file in the archive.
func (x *extractor) hardlink(name, linkname string) error {
	dst, err := x.target(name)
	if err != nil {
		return err
	}
	src, err := x.target(linkname)
	if err != nil {
		return err
	}
	if dst == "" || src == "" {
		return fmt.Errorf("%w: hard link %q with no name", ErrUnsafeArchive, name)
	}
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: hard link %q points to %q, which is not an unpacked file", ErrUnsafeArchive, name, linkname)
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%w: %q appears twice", ErrUnsafeArchive, name)
	}
	if err := os.Link(src, dst); err != nil {
		return fmt.Errorf("create hard link: %w", diskErr(err))
	}
	return nil
}
