package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

// Manager errors.
var (
	// ErrNotInstalled means the private copy has not been installed.
	ErrNotInstalled = errors.New("zelverra's private ollama is not installed")
	// ErrBusy means another install or removal is already running.
	ErrBusy = errors.New("zelverra's private ollama is busy installing or removing")
	// ErrRunning means the private copy must be stopped first.
	ErrRunning = errors.New("zelverra's private ollama is running")
	// ErrUnsafeFolder means a folder of the private copy is a link or a
	// file, so Install won't write into it.
	ErrUnsafeFolder = errors.New("zelverra's private ollama folder is not a plain folder")
)

// DefaultContextLength is the context window, in tokens, the private copy
// loads models with unless SetContextLength changes it. Ollama's own
// default (4096) is too small for Zelverra's extraction prompts; 8192 is
// what the evals run with, and stays light for a model on the processor.
const DefaultContextLength = 8192

const (
	folderName = "ollama"
	markerName = "zelverra-install.json"
)

// Stage names a step of Install.
type Stage string

// Install stages, in order.
const (
	StageDownload Stage = "download" // Done and Total count downloaded bytes
	StageUnpack   Stage = "unpack"   // Done and Total count archives unpacked
)

// Progress reports how far Install has got.
type Progress struct {
	Stage Stage
	Done  int64
	Total int64
}

// Manager installs, runs and removes Zelverra's private Ollama, which
// lives in <data folder>/ollama:
//
//	download/          downloads in progress (deleted after install)
//	v0.40.24/          the unpacked release and zelverra-install.json
//	models/            the models it pulls (OLLAMA_MODELS)
//	home/              its home folder, so it never reads or writes ~/.ollama
//	serve.log          its output, capped (it may contain prompts)
//
// A Manager is safe for concurrent use.
type Manager struct {
	dataDir string
	root    string

	// Overridden by tests.
	goos         string
	assets       []Asset // nil: the pinned assets for goos
	baseURL      string  // where assets are downloaded from
	dl           *downloader
	startTimeout time.Duration
	stopGrace    time.Duration
	extraEnv     []string
	forcePort    int // every Start attempt uses this port, free or not

	// cacheDir, when set, keeps verified downloads (WithDownloadCache).
	cacheDir string

	busy    sync.Mutex // held by Install and Remove
	startMu sync.Mutex // held by Start

	mu          sync.Mutex // guards the fields below
	preferPort  int        // the port Start tries first; 0 for none
	contextLen  int        // OLLAMA_CONTEXT_LENGTH; 0 leaves Ollama's default
	changing    bool       // Install or Remove is changing the folder
	proc        *process   // the running copy
	onExit      func()     // called when proc quits without Stop
	starting    *process   // the copy Start is waiting on
	cancelStart context.CancelCauseFunc
}

// beginChange marks the folder as being changed, so Start refuses to run
// it meanwhile. It fails if the copy is running or starting.
func (m *Manager) beginChange(allowRunning bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !allowRunning && ((m.proc != nil && !m.proc.exited()) || m.starting != nil) {
		return ErrRunning
	}
	m.changing = true
	return nil
}

func (m *Manager) endChange() {
	m.mu.Lock()
	m.changing = false
	m.mu.Unlock()
}

// Option changes a Manager that New makes. The app uses none.
type Option func(*Manager) error

// WithDownloadCache keeps a copy of each release file Install downloads in
// dir, outside the private folder, and has later installs use that copy
// instead of downloading again. A cached file is checked against its
// built-in size and SHA-256 like a download; one that fails is deleted and
// downloaded afresh. Remove leaves dir alone. It is for tests and CI, which
// install the release over and over.
func WithDownloadCache(dir string) Option {
	return func(m *Manager) error {
		if dir == "" || !filepath.IsAbs(dir) {
			return errors.New("ollama manager: the download cache must be an absolute path")
		}
		m.cacheDir = filepath.Clean(dir)
		return nil
	}
}

// New returns a Manager for the private copy under dataDir, Zelverra's
// data folder. It creates nothing until Install.
func New(dataDir string, opts ...Option) (*Manager, error) {
	if dataDir == "" || !filepath.IsAbs(dataDir) {
		return nil, errors.New("ollama manager: the data folder must be an absolute path")
	}
	dataDir = filepath.Clean(dataDir)
	m := &Manager{
		dataDir:      dataDir,
		root:         filepath.Join(dataDir, folderName),
		goos:         runtime.GOOS,
		baseURL:      releaseBase,
		dl:           newDownloader(releaseHosts, nil),
		startTimeout: 30 * time.Second,
		stopGrace:    2 * time.Second,
		contextLen:   DefaultContextLength,
	}
	for _, opt := range opts {
		if err := opt(m); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Dir is the folder that holds the private copy and its models.
func (m *Manager) Dir() string { return m.root }

// LogPath is the private copy's output log. It may contain prompts: never
// copy it into the app log.
func (m *Manager) LogPath() string { return filepath.Join(m.root, "serve.log") }

// ModelsDir is the folder the private copy keeps its models in
// (OLLAMA_MODELS). Remove deletes it with the rest.
func (m *Manager) ModelsDir() string { return m.modelsDir() }

func (m *Manager) installDir() string { return filepath.Join(m.root, "v"+PinnedVersion) }
func (m *Manager) modelsDir() string  { return filepath.Join(m.root, "models") }
func (m *Manager) homeDir() string    { return filepath.Join(m.root, "home") }
func (m *Manager) downloadDir() string {
	return filepath.Join(m.root, "download")
}
func (m *Manager) binary() string {
	return filepath.Join(m.installDir(), filepath.FromSlash(binaryRel(m.goos)))
}

func (m *Manager) plannedAssets(opts InstallOptions) ([]Asset, error) {
	if m.assets != nil {
		return m.assets, nil
	}
	return assetsFor(m.goos, runtime.GOARCH, opts)
}

// marker records what an install holds. It is written last, so a folder
// without it is an unfinished install.
type marker struct {
	Version string        `json:"version"`
	Assets  []markerAsset `json:"assets"`
}

type markerAsset struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

func markerFor(assets []Asset) marker {
	mk := marker{Version: PinnedVersion}
	for _, a := range assets {
		mk.Assets = append(mk.Assets, markerAsset{Name: a.Name, SHA256: a.SHA256})
	}
	return mk
}

func (m *Manager) readMarker() (marker, error) {
	var mk marker
	b, err := os.ReadFile(filepath.Join(m.installDir(), markerName))
	if err != nil {
		return mk, err
	}
	if err := json.Unmarshal(b, &mk); err != nil {
		return mk, fmt.Errorf("read install marker: %w", err)
	}
	return mk, nil
}

// has reports whether the install holds every asset in want.
func (mk marker) has(want []Asset) bool {
	if mk.Version != PinnedVersion {
		return false
	}
	for _, a := range want {
		if !slices.Contains(mk.Assets, markerAsset{Name: a.Name, SHA256: a.SHA256}) {
			return false
		}
	}
	return true
}

// Installed reports whether the pinned private copy is installed and
// complete.
func (m *Manager) Installed() (bool, error) {
	want, err := m.plannedAssets(InstallOptions{})
	if err != nil {
		return false, err
	}
	return m.installedWith(want)
}

func (m *Manager) installedWith(want []Asset) (bool, error) {
	mk, err := m.readMarker()
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !mk.has(want) {
		return false, nil
	}
	info, err := os.Stat(m.binary())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check ollama program: %w", err)
	}
	return info.Mode().IsRegular(), nil
}

// Install downloads, checks and unpacks the pinned release for this
// computer. It does nothing if that is already installed. Check
// DiskNeeded first: Install returns ErrDiskFull if the disk fills.
//
// Each file is checked against its built-in size and SHA-256 before
// anything is unpacked; one that fails is deleted. Files unpack into a
// temporary folder that takes the release folder's place only when
// complete, so a cancelled or failed install leaves no half-installed
// copy and no downloads, except that a download that loses its
// connection is kept and resumes on the next call.
func (m *Manager) Install(ctx context.Context, opts InstallOptions, progress func(Progress)) (err error) {
	if !m.busy.TryLock() {
		return ErrBusy
	}
	defer m.busy.Unlock()
	if err := m.beginChange(false); err != nil {
		return err
	}
	defer m.endChange()
	assets, err := m.plannedAssets(opts)
	if err != nil {
		return err
	}
	if ok, err := m.installedWith(assets); err != nil || ok {
		return err
	}
	if err := makePrivateDir(m.root); err != nil {
		return err
	}
	if err := makePrivateDir(m.downloadDir()); err != nil {
		return err
	}
	// Downloads are kept only after a network failure, so the next try
	// resumes; any other failure, or a cancel, deletes them.
	keepDownloads := false
	defer func() {
		if err != nil && !keepDownloads {
			_ = os.RemoveAll(m.downloadDir())
		}
	}()

	var total int64
	for _, a := range assets {
		total += a.Size
	}
	var done int64
	for _, a := range assets {
		part := filepath.Join(m.downloadDir(), a.Name+".part")
		base := done
		report := func(d, _ int64) {
			if progress != nil {
				progress(Progress{Stage: StageDownload, Done: base + d, Total: total})
			}
		}
		fromCache, err := m.useCached(ctx, a, part)
		if err != nil {
			return fmt.Errorf("copy %s from the download cache: %w", a.Name, err)
		}
		err = m.dl.fetch(ctx, m.baseURL+a.Name, a, part, report)
		if fromCache && errors.Is(err, ErrHashMismatch) {
			// The cached copy is damaged: fetch deleted it from the
			// download folder; drop it from the cache and download.
			m.dropCached(a)
			fromCache = false
			err = m.dl.fetch(ctx, m.baseURL+a.Name, a, part, report)
		}
		if err != nil {
			keepDownloads = ctx.Err() == nil && !errors.Is(err, ErrDiskFull) &&
				!errors.Is(err, ErrHashMismatch) && !errors.Is(err, ErrSizeMismatch)
			return fmt.Errorf("download %s: %w", a.Name, err)
		}
		if !fromCache {
			// The cache only saves later downloads: failing to fill it
			// never fails the install.
			if err := m.saveCached(a, part); err != nil {
				log.Printf("ollama: not caching %s: %v", a.Name, err)
			}
		}
		done += a.Size
	}

	tmp, err := os.MkdirTemp(m.root, "unpack-")
	if err != nil {
		return fmt.Errorf("create unpack folder: %w", diskErr(err))
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	b := &budget{left: maxUnpacked}
	for i, a := range assets {
		if progress != nil {
			progress(Progress{Stage: StageUnpack, Done: int64(i), Total: int64(len(assets))})
		}
		part := filepath.Join(m.downloadDir(), a.Name+".part")
		if err := extractArchive(ctx, part, a.Name, tmp, b); err != nil {
			return fmt.Errorf("unpack %s: %w", a.Name, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkLinks(tmp); err != nil {
		return err
	}
	mk, err := json.Marshal(markerFor(assets))
	if err != nil {
		return fmt.Errorf("write install marker: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, markerName), mk, 0o600); err != nil {
		return fmt.Errorf("write install marker: %w", diskErr(err))
	}
	if info, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(binaryRel(m.goos)))); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: the release has no %s", ErrUnsafeArchive, binaryRel(m.goos))
	}
	if err := m.swapIn(tmp); err != nil {
		return err
	}
	if progress != nil {
		progress(Progress{Stage: StageUnpack, Done: int64(len(assets)), Total: int64(len(assets))})
	}
	if err := os.RemoveAll(m.downloadDir()); err != nil {
		return fmt.Errorf("delete downloads: %w", err)
	}
	return nil
}

// swapIn makes tmp the release folder, replacing an older or unfinished
// one.
func (m *Manager) swapIn(tmp string) error {
	final := m.installDir()
	old := ""
	if _, err := os.Lstat(final); err == nil {
		old = final + ".old"
		if err := os.RemoveAll(old); err != nil {
			return fmt.Errorf("clear old install: %w", err)
		}
		if err := os.Rename(final, old); err != nil {
			return fmt.Errorf("move old install aside: %w", err)
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if old != "" {
			_ = os.Rename(old, final)
		}
		return fmt.Errorf("move install into place: %w", err)
	}
	if old != "" {
		if err := os.RemoveAll(old); err != nil {
			return fmt.Errorf("delete old install: %w", err)
		}
	}
	return nil
}

// Remove stops the private copy and deletes its folder: the program, its
// models, downloads and log. It is safe to call when nothing is installed.
func (m *Manager) Remove(ctx context.Context) error {
	if !m.busy.TryLock() {
		return ErrBusy
	}
	defer m.busy.Unlock()
	if err := m.beginChange(true); err != nil {
		return err
	}
	defer m.endChange()
	if err := m.Stop(); err != nil {
		return fmt.Errorf("stop ollama before removing it: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkRemovable(m.dataDir, m.root); err != nil {
		return err
	}
	if err := removeAll(m.root); err != nil {
		return fmt.Errorf("delete private ollama: %w", err)
	}
	return nil
}

// checkRemovable guards Remove: root must be <dataDir>/ollama, with
// dataDir an absolute folder that is not a filesystem root.
func checkRemovable(dataDir, root string) error {
	dataDir, root = filepath.Clean(dataDir), filepath.Clean(root)
	if !filepath.IsAbs(dataDir) || filepath.Dir(dataDir) == dataDir {
		return fmt.Errorf("refusing to delete inside %q: not an app data folder", dataDir)
	}
	if filepath.Base(root) != folderName || filepath.Dir(root) != dataDir {
		return fmt.Errorf("refusing to delete %q: not the private ollama folder", root)
	}
	rel, err := filepath.Rel(dataDir, root)
	if err != nil || rel != folderName {
		return fmt.Errorf("refusing to delete %q: not the private ollama folder", root)
	}
	return nil
}

// removeAll deletes dir. Windows may hold a just-stopped program's files
// for a moment, so it retries briefly.
func removeAll(dir string) error {
	var err error
	for i := 0; i < 10; i++ {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		if runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// makePrivateDir creates dir readable by its owner only. A dir that is
// already there must be a real folder: a link (to a folder elsewhere that
// Install would fill and make private) or a file is refused, before
// anything is created or changed.
func makePrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("%w: %s is not a folder (a link or a file is in its place)", ErrUnsafeFolder, filepath.Base(dir))
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("check %s: %w", filepath.Base(dir), err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(dir), diskErr(err))
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("make %s private: %w", filepath.Base(dir), err)
	}
	return nil
}
