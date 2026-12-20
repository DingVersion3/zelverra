//go:build linux || darwin

package ollama

// Fuzz tests for archive extraction. Every input unpacks into a fresh
// folder that sits beside a "outside" folder holding a sentinel file, and
// each run checks that:
//
//   - nothing is created, changed or linked outside the target folder;
//   - no symlink in the target folder resolves, even through other links,
//     to anything outside it;
//   - every regular file is 0644 or 0755 and the bytes unpacked stay
//     within the budget;
//   - a refused entry fails with ErrUnsafeArchive or ErrArchiveTooLarge,
//     or a read error, never silently.
//
// Run one at a time, for example:
//
//	go test -run='^$' -fuzz='^FuzzExtractEntries$' -fuzztime=5m -parallel=4 ./internal/localmodel/ollama/

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// fuzzBudget is small, so the size cap is reached often.
const fuzzBudget = 1 << 12

// nameParts are the hostile pieces entry names and link targets are built
// from.
var nameParts = []string{
	"a", "b", "A", "lib", "bin", "ollama", "outside", "secret", "..", ".", "",
	"../", "..\\", "/", "//", "C:\\", "C:", "c:/x", "\\\\server\\share\\", "\\", "./",
	"x/", "d/y", "d", "y", "con", "aux.txt", "a:b", "\x00", "a/../..", "../outside/secret",
	"/tmp/zelverra-fuzz-escape", "\u00e9", "E\u0301", "LIB", "Bin",
}

type fuzzEntry struct {
	kind     byte // 0 dir, 1 file, 2 symlink, 3 hardlink, 4 other
	name     string
	link     string
	body     []byte
	declared int64 // the size the header claims
}

// decodeEntries turns fuzz bytes into up to 12 entries.
func decodeEntries(data []byte) []fuzzEntry {
	next := func() byte {
		if len(data) == 0 {
			return 0
		}
		b := data[0]
		data = data[1:]
		return b
	}
	name := func() string {
		n := int(next()%3) + 1
		var parts []string
		for range n {
			parts = append(parts, nameParts[int(next())%len(nameParts)])
		}
		sep := "/"
		if next()%7 == 0 {
			sep = ""
		}
		return strings.Join(parts, sep)
	}
	var out []fuzzEntry
	for len(data) > 0 && len(out) < 12 {
		e := fuzzEntry{kind: next() % 5}
		e.name = name()
		if e.kind == 2 || e.kind == 3 {
			e.link = name()
		}
		if e.kind == 1 {
			n := int(next() % 64)
			e.body = bytes.Repeat([]byte{next()}, n)
			e.declared = int64(n)
			switch next() % 8 {
			case 0:
				e.declared = 1 << 40 // huge declared size
			case 1:
				e.declared = fuzzBudget + 1
			}
		}
		out = append(out, e)
	}
	return out
}

func buildTar(entries []fuzzEntry) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o4777, Format: tar.FormatPAX}
		switch e.kind {
		case 0:
			hdr.Typeflag = tar.TypeDir
		case 1:
			hdr.Typeflag, hdr.Size = tar.TypeReg, e.declared
		case 2:
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, e.link
		case 3:
			hdr.Typeflag, hdr.Linkname = tar.TypeLink, e.link
		default:
			hdr.Typeflag = tar.TypeFifo
		}
		if err := tw.WriteHeader(hdr); err != nil {
			continue // a name tar cannot hold
		}
		if hdr.Typeflag == tar.TypeReg {
			if e.declared != int64(len(e.body)) {
				// Leave the archive truncated after a lying header.
				_, _ = tw.Write(e.body)
				return buf.Bytes()
			}
			_, _ = tw.Write(e.body)
		}
	}
	_ = tw.Close()
	return buf.Bytes()
}

func buildZip(entries []fuzzEntry) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		body := e.body
		switch e.kind {
		case 0:
			h.SetMode(fs.ModeDir | 0o777)
		case 1:
			h.SetMode(0o4777)
		case 2, 3:
			h.SetMode(fs.ModeSymlink | 0o777)
			body = []byte(e.link)
		default:
			h.SetMode(fs.ModeNamedPipe | 0o644)
		}
		h.CRC32 = crc32.ChecksumIEEE(body)
		h.CompressedSize64 = uint64(len(body))
		h.UncompressedSize64 = uint64(len(body))
		if e.kind == 1 && e.declared != int64(len(body)) {
			h.UncompressedSize64 = uint64(e.declared)
		}
		w, err := zw.CreateRaw(h)
		if err != nil {
			continue
		}
		_, _ = w.Write(body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func compress(format byte, tarData []byte) (string, []byte) {
	var buf bytes.Buffer
	if format%2 == 0 {
		zw, _ := zstd.NewWriter(&buf)
		_, _ = zw.Write(tarData)
		_ = zw.Close()
		return "fuzz.tar.zst", buf.Bytes()
	}
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write(tarData)
	_ = gw.Close()
	return "fuzz.tgz", buf.Bytes()
}

// sandbox is a base folder holding root (the target) and outside (with a
// sentinel file), plus what outside looked like before.
type sandbox struct {
	base, root, outside, sentinel string
	sentinelIno                   uint64
}

func newSandbox(t *testing.T) sandbox {
	base := t.TempDir()
	s := sandbox{base: base, root: filepath.Join(base, "root"), outside: filepath.Join(base, "outside")}
	s.sentinel = filepath.Join(s.outside, "secret")
	for _, d := range []string{s.root, s.outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(s.sentinel, []byte("sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(s.sentinel)
	s.sentinelIno = info.Sys().(*syscall.Stat_t).Ino
	return s
}

func (s sandbox) inside(p string) bool {
	return p == s.root || strings.HasPrefix(p, s.root+string(filepath.Separator))
}

// resolve follows p's symlinks component by component, as the OS would,
// and reports whether any step lands outside root. A path that does not
// exist is followed lexically from where it stops.
func (s sandbox) resolve(p string) (escaped bool, where string) {
	rel, err := filepath.Rel(s.root, p)
	if err != nil {
		return true, p
	}
	rest := strings.Split(filepath.ToSlash(rel), "/")
	cur := s.root
	for hops := 0; len(rest) > 0; {
		c := rest[0]
		rest = rest[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
		default:
			next := filepath.Join(cur, c)
			info, err := os.Lstat(next)
			if err == nil && info.Mode()&fs.ModeSymlink != 0 {
				if hops++; hops > 40 {
					return false, cur // a loop resolves to nothing
				}
				target, err := os.Readlink(next)
				if err != nil {
					return false, cur
				}
				if filepath.IsAbs(target) {
					return true, target
				}
				rest = append(strings.Split(filepath.ToSlash(target), "/"), rest...)
				continue
			}
			cur = next
		}
		if !s.inside(cur) {
			return true, cur
		}
	}
	return false, cur
}

// check asserts the invariants after an extraction.
func (s sandbox) check(t *testing.T, budgetLeft int64, err error) {
	t.Helper()
	if err != nil && !errors.Is(err, ErrUnsafeArchive) && !errors.Is(err, ErrArchiveTooLarge) &&
		!strings.Contains(err.Error(), "read tar archive") && !strings.Contains(err.Error(), "zip") &&
		!strings.Contains(err.Error(), "unpack") && !strings.Contains(err.Error(), "gzip") &&
		!strings.Contains(err.Error(), "zstd") {
		t.Fatalf("unexpected kind of error: %v", err)
	}
	// Outside is untouched.
	ents, _ := os.ReadDir(s.outside)
	if len(ents) != 1 || ents[0].Name() != "secret" {
		t.Fatalf("outside folder changed: %v", ents)
	}
	if b, _ := os.ReadFile(s.sentinel); string(b) != "sentinel" {
		t.Fatalf("sentinel changed: %q", b)
	}
	baseEnts, _ := os.ReadDir(s.base)
	if len(baseEnts) != 2 {
		t.Fatalf("base folder has %d entries", len(baseEnts))
	}
	if _, err := os.Lstat("/tmp/zelverra-fuzz-escape"); err == nil {
		t.Fatal("/tmp/zelverra-fuzz-escape was created")
	}
	var used int64
	seen := map[uint64]bool{}
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return nil
		}
		st := info.Sys().(*syscall.Stat_t)
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if esc, where := s.resolve(p); esc {
				target, _ := os.Readlink(p)
				t.Fatalf("link %s -> %q resolves outside the folder, to %s", strings.TrimPrefix(p, s.root), target, where)
			}
		case info.Mode().IsRegular():
			if st.Ino == s.sentinelIno {
				t.Fatalf("%s is a hard link to the sentinel", p)
			}
			if perm := info.Mode().Perm(); perm != 0o644 && perm != 0o755 {
				t.Fatalf("%s has mode %v", p, info.Mode())
			}
			if info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
				t.Fatalf("%s has mode %v", p, info.Mode())
			}
			if !seen[st.Ino] {
				seen[st.Ino] = true
				used += info.Size()
			}
		case info.IsDir():
		default:
			t.Fatalf("%s has mode %v", p, info.Mode())
		}
		return nil
	})
	if used > fuzzBudget || fuzzBudget-budgetLeft < used {
		t.Fatalf("unpacked %d bytes; budget %d, taken %d", used, fuzzBudget, fuzzBudget-budgetLeft)
	}
}

func extractFile(t *testing.T, name string, data []byte, dest string, b *budget) error {
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return extractArchive(context.Background(), src, name, dest, b)
}

// FuzzExtractEntries builds archives from hostile entries, splits them
// across two archives of different formats into the same folder (as an
// install with the AMD libraries does), and checks the invariants.
func FuzzExtractEntries(f *testing.F) {
	enc := func(es ...[]byte) []byte { return bytes.Join(es, nil) }
	idx := func(s string) byte {
		for i, p := range nameParts {
			if p == s {
				return byte(i)
			}
		}
		panic(s)
	}
	// Seeds: kind, nparts-1, parts..., sep, [link nparts-1, parts..., sep], [size, byte, declared].
	f.Add(byte(0), byte(3), enc(
		[]byte{0, 0, idx("d"), 1},                               // d/
		[]byte{2, 0, idx("d/y"), 1, 0, idx(".."), 1},            // d/y -> ..
		[]byte{2, 0, idx("x/"), 1, 1, idx("d/y"), idx(".."), 1}, // x -> d/y/..
	))
	f.Add(byte(1), byte(0), enc(
		[]byte{2, 0, idx("y"), 1, 0, idx("."), 1},            // y -> .
		[]byte{2, 0, idx("a"), 1, 1, idx("y"), idx(".."), 1}, // a -> y/..
		[]byte{1, 0, idx("b"), 1, 5, 'z', 2},                 // b, 5 bytes
	))
	f.Add(byte(2), byte(1), enc(
		[]byte{1, 0, idx("../outside/secret"), 1, 3, 'q', 2},
		[]byte{3, 0, idx("a"), 1, 0, idx("../outside/secret"), 1},
		[]byte{2, 0, idx("lib"), 1, 0, idx("/tmp/zelverra-fuzz-escape"), 1},
		[]byte{1, 0, idx("lib"), 1, 3, 'q', 0},
	))
	f.Add(byte(3), byte(2), enc(
		[]byte{0, 1, idx("A"), idx("b"), 1},
		[]byte{1, 1, idx("a"), idx("b"), 1, 9, 'c', 2},
		[]byte{1, 1, idx("A"), idx("b"), 1, 9, 'c', 2},
		[]byte{2, 0, idx("LIB"), 1, 0, idx("lib"), 1},
		[]byte{1, 1, idx("C:\\"), idx("x/"), 1, 2, 'w', 2},
		[]byte{1, 0, idx("\\\\server\\share\\"), 1, 2, 'w', 2},
		[]byte{1, 0, idx("..\\"), 1, 2, 'w', 2},
	))
	f.Fuzz(func(t *testing.T, format, split byte, data []byte) {
		entries := decodeEntries(data)
		cut := int(split) % (len(entries) + 1)
		s := newSandbox(t)
		b := &budget{left: fuzzBudget}
		var archives [][2]any
		for i, part := range [][]fuzzEntry{entries[:cut], entries[cut:]} {
			f := format + byte(i)
			if f%3 == 2 {
				archives = append(archives, [2]any{"fuzz.zip", buildZip(part)})
			} else {
				name, d := compress(f, buildTar(part))
				archives = append(archives, [2]any{name, d})
			}
		}
		var err error
		for _, a := range archives {
			if err = extractFile(t, a[0].(string), a[1].([]byte), s.root, b); err != nil {
				break
			}
		}
		s.check(t, b.left, err)
	})
}

// FuzzExtractRaw feeds raw bytes to each decoder.
func FuzzExtractRaw(f *testing.F) {
	f.Add(byte(0), buildTar([]fuzzEntry{{kind: 1, name: "a", body: []byte("x"), declared: 1}}))
	f.Add(byte(1), buildZip([]fuzzEntry{{kind: 2, name: "l", link: "../x"}}))
	f.Add(byte(2), []byte{})
	f.Fuzz(func(t *testing.T, format byte, data []byte) {
		s := newSandbox(t)
		b := &budget{left: fuzzBudget}
		var err error
		switch format % 4 {
		case 0:
			err = extractFile(t, "raw.tgz", data, s.root, b)
		case 1:
			err = extractFile(t, "raw.zip", data, s.root, b)
		case 2:
			err = extractFile(t, "raw.tar.zst", data, s.root, b)
		default:
			name, d := compress(format>>2, data)
			err = extractFile(t, name, d, s.root, b)
		}
		s.check(t, b.left, err)
	})
}

// FuzzLocalName: a name localName accepts joins under any root to a path
// inside it, on this system and lexically on Windows.
func FuzzLocalName(f *testing.F) {
	for _, s := range []string{"a/b", "./a", "a/", "../a", "/a", "C:\\a", "a\\..\\b", "a/./b", "a//b", "con", "a:b", "\x00", ".", "..", "....", "a/..b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got, err := localName(name)
		if err != nil {
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("error %v is not ErrUnsafeArchive", err)
			}
			return
		}
		if got == "" || strings.ContainsAny(got, "\\:\x00") || strings.HasPrefix(got, "/") {
			t.Fatalf("%q -> %q", name, got)
		}
		for _, c := range strings.Split(got, "/") {
			if c == ".." || c == "." || c == "" {
				t.Fatalf("%q -> %q has component %q", name, got, c)
			}
		}
		root := "/r/oot"
		j := filepath.Join(root, filepath.FromSlash(got))
		if !strings.HasPrefix(j, root+"/") {
			t.Fatalf("%q joins to %q", name, j)
		}
	})
}
