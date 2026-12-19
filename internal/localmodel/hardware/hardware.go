// Package hardware looks at the user's computer and decides whether it can
// run a local AI model, and how big a one.
//
// Detect reads the operating system, processor, memory, graphics cards and
// free disk space. Tier turns that into one of three tiers: below_minimum
// (the computer cannot run a local model), small (a small model on the
// processor or a modest graphics card) or standard (a graphics card or Apple
// silicon with room for the standard model).
//
// Detection never fails because one probe fails: a missing nvidia-smi, an
// unreadable registry key or an odd /proc file just leaves that part empty.
// Nothing here logs, and none of the facts it collects are personal.
//
// Sizes are bytes. Messages show them in GB counted the way Windows, macOS
// and most Linux tools display memory, as 1024^3 bytes, so "8.0 GB" here
// matches what the user sees in Task Manager or About This Mac.
package hardware

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// GiB is 1024^3 bytes.
const GiB uint64 = 1 << 30

const (
	// MinRAMBytes is the least memory a computer may report and still run a
	// local model. The nominal minimum is 8 GB, but an 8 GB computer reports
	// less than 8 GiB: firmware, the kernel and integrated graphics keep some
	// for themselves (Linux usually shows 7.6 to 7.8 GiB, Windows 7.7 to 7.9).
	// Half a GiB of slack lets those computers through and still stops one
	// with 6 GB or less.
	MinRAMBytes = 15 * GiB / 2 // 7.5 GiB

	// NominalMinRAMBytes is the minimum memory as the user knows it. It is
	// the Need shown in a memory shortfall.
	NominalMinRAMBytes = 8 * GiB

	// StandardGPUBytes is the least dedicated memory an NVIDIA or AMD card
	// needs for the standard tier. Cards sold as 8 GB report 8192 MiB or a
	// few MiB less, so the bar has the same half-GiB slack as MinRAMBytes.
	StandardGPUBytes = 15 * GiB / 2 // 7.5 GiB

	// StandardAppleRAMBytes is the least unified memory Apple silicon needs
	// for the standard tier: nominally 16 GB, with half a GiB of slack.
	StandardAppleRAMBytes = 31 * GiB / 2 // 15.5 GiB

	// DiskHeadroomBytes is the free space kept on top of Ollama and the
	// model, so installing them never fills the disk.
	DiskHeadroomBytes = 2 * GiB

	// ProbeTimeout bounds every external command a probe runs.
	ProbeTimeout = 5 * time.Second
)

// NeedDiskBytes is the free disk space a local model install needs: Ollama's
// download plus its unpacked files, the model, and DiskHeadroomBytes. Pass 0
// for ollamaBytes when Ollama is already installed.
func NeedDiskBytes(ollamaBytes, modelBytes uint64) uint64 {
	return ollamaBytes + modelBytes + DiskHeadroomBytes
}

// GPUKind is a graphics card's maker, as far as running a model goes.
type GPUKind string

const (
	GPUNvidia GPUKind = "nvidia"
	GPUAMD    GPUKind = "amd"
	GPUApple  GPUKind = "apple"
	GPUIntel  GPUKind = "intel"
	GPUOther  GPUKind = "other"
)

// GPU is one graphics processor.
type GPU struct {
	Name string
	Kind GPUKind
	// MemoryBytes is the card's dedicated memory; 0 when it could not be
	// read. For Apple silicon it is the unified memory, the same as the
	// computer's RAM.
	MemoryBytes uint64
}

// Info is what Detect found. A field it could not read is left at its zero
// value.
type Info struct {
	OS       string // runtime.GOOS
	Arch     string // runtime.GOARCH
	CPUName  string
	CPUCores int // logical cores
	// TotalRAMBytes is the installed memory; 0 means it could not be read.
	TotalRAMBytes uint64
	GPUs          []GPU
	// DiskFreeBytes is the space free to the user on the drive that holds
	// the data folder. It means something only when DiskKnown is true: a
	// full disk really can have 0 bytes free.
	DiskFreeBytes uint64
	DiskKnown     bool
}

// TierName says how big a local model the computer can run.
type TierName string

const (
	TierBelowMinimum TierName = "below_minimum"
	TierSmall        TierName = "small"
	TierStandard     TierName = "standard"
)

// Shortfall parts.
const (
	PartRAM  = "ram"
	PartDisk = "disk"
)

// Shortfall is one reason a computer is below the minimum.
type Shortfall struct {
	Part    string // PartRAM or PartDisk
	Have    uint64 // bytes
	Need    uint64 // bytes
	Message string // plain words for the user
}

// Detect reads the computer's hardware. dataDir is the app's data folder; the
// free disk space is measured on the drive that holds it, and the folder need
// not exist yet. Detect returns an error only when dataDir is empty or ctx
// ends; a probe that fails just leaves its part of Info empty.
func Detect(ctx context.Context, dataDir string) (Info, error) {
	return detectWith(ctx, dataDir, newProber())
}

// prober is the operating-system-specific half of Detect. Each method does
// its best and returns zero values for anything it cannot read.
type prober interface {
	cpu(ctx context.Context) (name string, cores int)
	ramBytes(ctx context.Context) uint64
	// gpus may use the RAM already read, for Apple silicon's unified memory.
	gpus(ctx context.Context, ramBytes uint64) []GPU
	diskFree(dir string) (uint64, error)
}

func detectWith(ctx context.Context, dataDir string, p prober) (Info, error) {
	if dataDir == "" {
		return Info{}, errors.New("detect hardware: no data folder given")
	}
	info := Info{OS: runtime.GOOS, Arch: runtime.GOARCH}

	info.CPUName, info.CPUCores = p.cpu(ctx)
	if info.CPUCores <= 0 {
		info.CPUCores = runtime.NumCPU()
	}
	info.TotalRAMBytes = p.ramBytes(ctx)
	info.GPUs = p.gpus(ctx, info.TotalRAMBytes)

	if dir, ok := nearestExistingDir(dataDir); ok {
		if free, err := p.diskFree(dir); err == nil {
			info.DiskFreeBytes, info.DiskKnown = free, true
		}
	}

	if err := ctx.Err(); err != nil {
		return info, fmt.Errorf("detect hardware: %w", err)
	}
	return info, nil
}

// nearestExistingDir returns dir or, when it does not exist yet, its nearest
// ancestor that does: the data folder may be created only after the check.
func nearestExistingDir(dir string) (string, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// Tier decides the computer's tier. needDiskBytes is the free space the
// install needs (see NeedDiskBytes). The shortfalls are non-empty only for
// TierBelowMinimum.
//
// A part Detect could not read (RAM of 0, or DiskKnown false) is not counted
// as a shortfall: Zelverra cannot say the computer is short of something it
// could not measure.
func Tier(info Info, needDiskBytes uint64) (TierName, []Shortfall) {
	var short []Shortfall
	if info.TotalRAMBytes > 0 && info.TotalRAMBytes < MinRAMBytes {
		have, need := gbPair(info.TotalRAMBytes, NominalMinRAMBytes)
		short = append(short, Shortfall{
			Part: PartRAM,
			Have: info.TotalRAMBytes,
			Need: NominalMinRAMBytes,
			Message: fmt.Sprintf("This computer has %s GB of memory. A local model needs at least %s GB.",
				have, need),
		})
	}
	if info.DiskKnown && info.DiskFreeBytes < needDiskBytes {
		have, need := gbPair(info.DiskFreeBytes, needDiskBytes)
		short = append(short, Shortfall{
			Part: PartDisk,
			Have: info.DiskFreeBytes,
			Need: needDiskBytes,
			Message: fmt.Sprintf("The drive with Zelverra's data has %s GB free. Setting up the local model needs %s GB free.",
				have, need),
		})
	}
	if len(short) > 0 {
		return TierBelowMinimum, short
	}

	for _, g := range info.GPUs {
		switch g.Kind {
		case GPUNvidia, GPUAMD:
			if g.MemoryBytes >= StandardGPUBytes {
				return TierStandard, nil
			}
		case GPUApple:
			if info.TotalRAMBytes >= StandardAppleRAMBytes {
				return TierStandard, nil
			}
		}
	}
	return TierSmall, nil
}

// gbPair shows what the computer has and what it needs as GB with one
// decimal. Both round to the nearest tenth, unless that would make them read
// the same ("has 12.3 GB, needs 12.3 GB"); then have rounds down and need
// rounds up.
func gbPair(have, need uint64) (string, string) {
	h, n := tenths(have, math.Round), tenths(need, math.Round)
	if have < need && h >= n {
		h, n = tenths(have, math.Floor), tenths(need, math.Ceil)
	}
	return fmt.Sprintf("%.1f", h), fmt.Sprintf("%.1f", n)
}

func tenths(b uint64, round func(float64) float64) float64 {
	return round(float64(b)/float64(GiB)*10) / 10
}
