package hardware

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestTier(t *testing.T) {
	const need = 12 * GiB
	nvidia := func(mem uint64) []GPU { return []GPU{{Name: "NVIDIA test card", Kind: GPUNvidia, MemoryBytes: mem}} }
	enoughDisk := Info{DiskFreeBytes: 100 * GiB, DiskKnown: true}
	with := func(ram uint64, gpus []GPU) Info {
		i := enoughDisk
		i.TotalRAMBytes, i.GPUs = ram, gpus
		return i
	}

	tests := []struct {
		name      string
		info      Info
		want      TierName
		wantParts []string
	}{
		{"7.9 GB machine passes the minimum", with(79*GiB/10, nil), TierSmall, nil},
		{"7.5 GiB is the bar", with(MinRAMBytes, nil), TierSmall, nil},
		{"just under 7.5 GiB", with(MinRAMBytes-1, nil), TierBelowMinimum, []string{PartRAM}},
		{"4 GB machine", with(4*GiB, nvidia(24*GiB)), TierBelowMinimum, []string{PartRAM}},
		{"8 GiB GPU as 8192 MiB", with(16*GiB, nvidia(8192*mib)), TierStandard, nil},
		{"8 GB GPU reporting 8188 MiB", with(16*GiB, nvidia(8188*mib)), TierStandard, nil},
		{"6 GB GPU", with(16*GiB, nvidia(6144*mib)), TierSmall, nil},
		{"AMD 16 GB", with(32*GiB, []GPU{{Kind: GPUAMD, MemoryBytes: 16 * GiB}}), TierStandard, nil},
		{"Intel GPU never standard", with(32*GiB, []GPU{{Kind: GPUIntel, MemoryBytes: 16 * GiB}}), TierSmall, nil},
		{"other GPU never standard", with(32*GiB, []GPU{{Kind: GPUOther, MemoryBytes: 16 * GiB}}), TierSmall, nil},
		{"NVIDIA memory unknown", with(32*GiB, nvidia(0)), TierSmall, nil},
		{"second GPU is the big one", with(32*GiB, append(nvidia(4*GiB), nvidia(12*GiB)...)), TierStandard, nil},
		{"Apple silicon 16 GB", with(16*GiB, []GPU{{Kind: GPUApple, MemoryBytes: 16 * GiB}}), TierStandard, nil},
		{"Apple silicon 8 GB", with(8*GiB, []GPU{{Kind: GPUApple, MemoryBytes: 8 * GiB}}), TierSmall, nil},
		{"Apple silicon just under 15.5 GiB", with(StandardAppleRAMBytes-1, []GPU{{Kind: GPUApple}}), TierSmall, nil},
		{"disk short", Info{TotalRAMBytes: 32 * GiB, GPUs: nvidia(24 * GiB), DiskFreeBytes: need - 1, DiskKnown: true}, TierBelowMinimum, []string{PartDisk}},
		{"disk exactly enough", Info{TotalRAMBytes: 32 * GiB, DiskFreeBytes: need, DiskKnown: true}, TierSmall, nil},
		{"full disk", Info{TotalRAMBytes: 32 * GiB, DiskFreeBytes: 0, DiskKnown: true}, TierBelowMinimum, []string{PartDisk}},
		{"memory and disk short", Info{TotalRAMBytes: 6 * GiB, DiskFreeBytes: 3 * GiB, DiskKnown: true}, TierBelowMinimum, []string{PartRAM, PartDisk}},
		{"unknown memory and disk", Info{}, TierSmall, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, short := Tier(tt.info, need)
			if got != tt.want {
				t.Errorf("tier = %q, want %q", got, tt.want)
			}
			var parts []string
			for _, s := range short {
				parts = append(parts, s.Part)
				if s.Message == "" || s.Need == 0 {
					t.Errorf("shortfall %+v lacks a message or need", s)
				}
			}
			if !reflect.DeepEqual(parts, tt.wantParts) {
				t.Errorf("shortfall parts = %v, want %v", parts, tt.wantParts)
			}
		})
	}
}

func TestShortfallMessages(t *testing.T) {
	info := Info{TotalRAMBytes: 59 * GiB / 10, DiskFreeBytes: 4*GiB + 100*mib, DiskKnown: true}
	need := 12*GiB + 300*mib // 12.29 GiB
	_, short := Tier(info, need)
	want := []Shortfall{
		{Part: PartRAM, Have: info.TotalRAMBytes, Need: 8 * GiB,
			Message: "This computer has 5.9 GB of memory. A local model needs at least 8.0 GB."},
		{Part: PartDisk, Have: info.DiskFreeBytes, Need: need,
			Message: "The drive with Zelverra's data has 4.1 GB free. Setting up the local model needs 12.3 GB free."},
	}
	if !reflect.DeepEqual(short, want) {
		t.Errorf("shortfalls =\n%+v\nwant\n%+v", short, want)
	}

	// When rounding would make have and need read the same, have rounds
	// down and need rounds up.
	_, short = Tier(Info{TotalRAMBytes: 32 * GiB, DiskFreeBytes: need - 1, DiskKnown: true}, need)
	if got := short[0].Message; got != "The drive with Zelverra's data has 12.2 GB free. Setting up the local model needs 12.3 GB free." {
		t.Errorf("close disk message = %q", got)
	}
}

func TestNeedDiskBytes(t *testing.T) {
	if got, want := NeedDiskBytes(2*GiB, 5*GiB), 9*GiB; got != want {
		t.Errorf("NeedDiskBytes = %d, want %d", got, want)
	}
	if got := NeedDiskBytes(0, 0); got != DiskHeadroomBytes {
		t.Errorf("NeedDiskBytes(0, 0) = %d, want the headroom", got)
	}
}

type fakeProber struct {
	name    string
	cores   int
	ram     uint64
	gotRAM  uint64
	gpuList []GPU
	free    uint64
	diskErr error
	diskDir string
}

func (f *fakeProber) cpu(context.Context) (string, int) { return f.name, f.cores }
func (f *fakeProber) ramBytes(context.Context) uint64   { return f.ram }
func (f *fakeProber) gpus(_ context.Context, ram uint64) []GPU {
	f.gotRAM = ram
	return f.gpuList
}
func (f *fakeProber) diskFree(dir string) (uint64, error) {
	f.diskDir = dir
	return f.free, f.diskErr
}

func TestDetectWith(t *testing.T) {
	base := t.TempDir()
	p := &fakeProber{name: "Test CPU", cores: 6, ram: 16 * GiB,
		gpuList: []GPU{{Name: "g", Kind: GPUAMD, MemoryBytes: 8 * GiB}}, free: 50 * GiB}
	info, err := detectWith(context.Background(), filepath.Join(base, "not", "made", "yet"), p)
	if err != nil {
		t.Fatalf("detectWith: %v", err)
	}
	want := Info{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUName: "Test CPU", CPUCores: 6,
		TotalRAMBytes: 16 * GiB, GPUs: p.gpuList, DiskFreeBytes: 50 * GiB, DiskKnown: true}
	if !reflect.DeepEqual(info, want) {
		t.Errorf("info = %+v, want %+v", info, want)
	}
	if p.diskDir != base {
		t.Errorf("disk measured at %q, want the nearest existing folder %q", p.diskDir, base)
	}
	if p.gotRAM != 16*GiB {
		t.Errorf("gpus got RAM %d, want %d", p.gotRAM, 16*GiB)
	}

	t.Run("failed probes are not fatal", func(t *testing.T) {
		info, err := detectWith(context.Background(), base, &fakeProber{diskErr: errors.New("no statfs")})
		if err != nil {
			t.Fatalf("detectWith: %v", err)
		}
		if info.CPUCores != runtime.NumCPU() {
			t.Errorf("cores = %d, want runtime.NumCPU() %d", info.CPUCores, runtime.NumCPU())
		}
		if info.DiskKnown || info.TotalRAMBytes != 0 || info.GPUs != nil {
			t.Errorf("info = %+v, want unknown parts left empty", info)
		}
	})
	t.Run("no data folder", func(t *testing.T) {
		if _, err := detectWith(context.Background(), "", &fakeProber{}); err == nil {
			t.Error("want an error for an empty data folder")
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := detectWith(ctx, base, &fakeProber{}); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	})
}

// TestDetectHere runs the real probes on the machine running the tests.
func TestDetectHere(t *testing.T) {
	dir := t.TempDir()
	info, err := Detect(context.Background(), dir)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if info.TotalRAMBytes == 0 {
		t.Error("TotalRAMBytes = 0")
	}
	if info.CPUCores <= 0 {
		t.Errorf("CPUCores = %d", info.CPUCores)
	}
	if !info.DiskKnown {
		t.Error("free disk space not read")
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Errorf("OS/Arch = %s/%s", info.OS, info.Arch)
	}
	tier, _ := Tier(info, NeedDiskBytes(0, 0))
	t.Logf("cpu=%q cores=%d ram=%s GB gpus=%+v diskKnown=%v tier=%s",
		info.CPUName, info.CPUCores, fmt.Sprintf("%.1f", tenths(info.TotalRAMBytes, math.Round)), info.GPUs, info.DiskKnown, tier)
}

func TestCappedBuffer(t *testing.T) {
	b := &cappedBuffer{max: 4}
	for _, s := range []string{"ab", "cdef", "gh"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if string(b.buf) != "abcd" {
		t.Errorf("buf = %q, want %q", b.buf, "abcd")
	}
}

func TestRunProbe(t *testing.T) {
	if _, err := runProbe(context.Background(), filepath.Join(t.TempDir(), "no-such-tool")); err == nil {
		t.Error("want an error for a missing program")
	}
	if _, ok := findTool("zelverra-no-such-tool", filepath.Join(t.TempDir(), "nope")); ok {
		t.Error("findTool found a program that does not exist")
	}
}
