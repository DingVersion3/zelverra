package hardware

// Fuzz tests for the parsers of what the probes read. Each asserts what the
// rest of the app relies on, not only that nothing panics. Run one at a
// time, for example:
//
//	go test -run='^$' -fuzz='^FuzzParseMeminfo$' -fuzztime=3m ./internal/localmodel/hardware/

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"
)

// fitsView: sizes go to the frontend as int64 (services.Hardware).
func fitsView(t *testing.T, what string, n uint64) {
	t.Helper()
	if n > math.MaxInt64 {
		t.Fatalf("%s = %d does not fit the int64 the view sends", what, n)
	}
}

// oneLineName: a name shown in the UI is trimmed, one line, and has no
// runs of spaces.
func oneLineName(t *testing.T, what, s string) {
	t.Helper()
	if s != strings.TrimSpace(s) || strings.ContainsAny(s, "\r\n") || strings.Contains(s, "  ") {
		t.Fatalf("%s %q is not a trimmed one-line name", what, s)
	}
}

func FuzzParseMeminfo(f *testing.F) {
	for _, s := range []string{
		"MemTotal:       16314828 kB\nMemFree: 1 kB\n",
		"MemTotal: 1024 B\n",
		"MemTotal: 18446744073709551615 kB\n",
		"MemTotal: 18014398509481983 kB\n",
		"MemTotal: 9223372036854775808 b\n",
		"MemTotal:\n",
		"  MemTotal : 7 MB\n",
		"MemFree: 5 kB\nMemTotal: x kB\n",
		strings.Repeat("A", 70000) + "\nMemTotal: 8 kB\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		got := parseMeminfo(text)
		if got != parseMeminfo(text) {
			t.Fatal("not deterministic")
		}
		if got == 0 {
			return
		}
		if !strings.Contains(text, "MemTotal") {
			t.Fatalf("got %d from text with no MemTotal", got)
		}
		fitsView(t, "MemTotal", got)
	})
}

func FuzzParseCPUInfo(f *testing.F) {
	for _, s := range []string{
		"processor\t: 0\nmodel name\t: Intel(R) Core(TM) i7\nprocessor\t: 1\n",
		"processor : 0\nHardware : BCM2835\nModel : Raspberry Pi 4\n",
		"cpu model : MIPS 24Kc\nprocessor : x\n",
		"processor : -1\nprocessor : 99999999999999999999\n",
		"model name :  a \t b \r\n",
		"model name : \x00\x85\u2028x\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		name, cores := parseCPUInfo(text)
		if cores < 0 || cores > strings.Count(text, "processor") {
			t.Fatalf("cores = %d with %d processor lines", cores, strings.Count(text, "processor"))
		}
		oneLineName(t, "cpu name", name)
		if strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) && r != ' ' }) >= 0 {
			t.Fatalf("cpu name %q holds whitespace other than single spaces", name)
		}
	})
}

func FuzzParseNvidiaSMI(f *testing.F) {
	for _, s := range []string{
		"NVIDIA GeForce RTX 4070, 12282\nNVIDIA T4, 15360\n",
		"Tesla, [N/A]\n",
		"NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver.\n",
		"a,b, 1e12\n", ", 5\n", "[x], 5\n", "GPU, -0\n", "GPU, NaN\n", "GPU, +Inf\n",
		"GPU, 1099511627775.9\n", "GPU, 0x10\n", "GPU, 1_000\n", "0\r0,0",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		gpus := parseNvidiaSMI(text)
		if len(gpus) > strings.Count(text, ",") {
			t.Fatalf("%d cards from %d commas", len(gpus), strings.Count(text, ","))
		}
		for _, g := range gpus {
			if g.Name == "" || strings.HasPrefix(g.Name, "[") || g.Kind != GPUNvidia {
				t.Fatalf("bad card %+v", g)
			}
			if g.Name != strings.TrimSpace(g.Name) || strings.ContainsAny(g.Name, "\n") || strings.ContainsRune(g.Name, '\r') {
				t.Fatalf("card name %q is not one trimmed line", g.Name)
			}
			if g.MemoryBytes%mib != 0 || g.MemoryBytes >= 1<<60 {
				t.Fatalf("card memory %d is not a sane whole MiB count", g.MemoryBytes)
			}
		}
	})
}

func FuzzParseRegMemory(f *testing.F) {
	f.Add(uint32(regQWORD), []byte{0, 0, 0, 0, 2, 0, 0, 0})
	f.Add(uint32(regDWORD), []byte{0, 0, 0, 0x80})
	f.Add(uint32(regBinary), []byte{0xff, 0xff, 0xff, 0xff})
	f.Add(uint32(regBinary), []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Add(uint32(1), []byte("abcd"))
	f.Fuzz(func(t *testing.T, typ uint32, data []byte) {
		got, ok := parseRegMemory(typ, data)
		wantOK := (typ == regQWORD && len(data) == 8) ||
			((typ == regDWORD || typ == regBinary) && len(data) == 4) ||
			(typ == regBinary && len(data) == 8)
		if len(data) == 8 && binary.LittleEndian.Uint64(data) > maxMemoryBytes {
			wantOK = false // a misread: the caller tries the next value
		}
		if ok != wantOK {
			t.Fatalf("type %d len %d: ok = %v", typ, len(data), ok)
		}
		if !ok && got != 0 {
			t.Fatalf("not ok but %d", got)
		}
		if ok && len(data) == 4 && got != uint64(binary.LittleEndian.Uint32(data)) {
			t.Fatalf("dword %x read as %d", data, got)
		}
		if ok {
			fitsView(t, "registry memory", got)
		}
	})
}

func FuzzWindowsGPUs(f *testing.F) {
	f.Add("NVIDIA GeForce RTX 3060, 12288\n", "NVIDIA GeForce RTX 3060", "NVIDIA", uint64(1<<33), "Microsoft Basic Display Adapter", "Microsoft", uint64(0))
	f.Add("", "AMD Radeon RX 6600", "Advanced Micro Devices, Inc.", uint64(8<<30), "  ", "Intel Corporation", uint64(1))
	f.Add("", "Intel(R) UHD", " microsoft ", uint64(0), "Ati card", "", uint64(5))
	f.Fuzz(func(t *testing.T, smi, d1, p1 string, m1 uint64, d2, p2 string, m2 uint64) {
		fromSMI := parseNvidiaSMI(smi)
		adapters := []regAdapter{{d1, p1, m1}, {d2, p2, m2}}
		gpus := windowsGPUs(fromSMI, adapters)
		if len(gpus) < len(fromSMI) || len(gpus) > len(fromSMI)+len(adapters) {
			t.Fatalf("%d cards from %d + %d", len(gpus), len(fromSMI), len(adapters))
		}
		for i, g := range gpus[len(fromSMI):] {
			if g.Name == "" || g.Name != strings.TrimSpace(g.Name) {
				t.Fatalf("registry card %d has name %q", i, g.Name)
			}
			if len(fromSMI) > 0 && g.Kind == GPUNvidia {
				t.Fatalf("registry NVIDIA card kept beside nvidia-smi's: %+v", g)
			}
		}
		for _, a := range adapters {
			if strings.EqualFold(strings.TrimSpace(a.ProviderName), "Microsoft") {
				for _, g := range gpus[len(fromSMI):] {
					if g.Name == strings.TrimSpace(a.DriverDesc) && g.MemoryBytes == a.MemoryBytes && !otherAdapterMatches(adapters, a, g) {
						t.Fatalf("Microsoft adapter %q kept", a.DriverDesc)
					}
				}
			}
		}
	})
}

// otherAdapterMatches reports whether g could have come from an adapter
// other than skip.
func otherAdapterMatches(adapters []regAdapter, skip regAdapter, g GPU) bool {
	for _, a := range adapters {
		if a != skip && strings.TrimSpace(a.DriverDesc) == g.Name && a.MemoryBytes == g.MemoryBytes {
			return true
		}
	}
	return false
}

func FuzzSysfsGPUs(f *testing.F) {
	f.Add("card0", "0x1002\n", "8573157376\n", "AMD Radeon RX 7600", true)
	f.Add("card1", "0x10de", "", "", false)
	f.Add("card0-DP-1", "0x8086", "x", "", true)
	f.Add("card9", "0x8086", "18446744073709551615", "   ", true)
	f.Fuzz(func(t *testing.T, card, vendor, vram, product string, includeNvidia bool) {
		if strings.ContainsAny(card, "/\x00") || card == "" || card == "." || card == ".." {
			return
		}
		fsys := fstest.MapFS{
			card + "/device/vendor":              {Data: []byte(vendor)},
			card + "/device/mem_info_vram_total": {Data: []byte(vram)},
			card + "/device/product_name":        {Data: []byte(product)},
		}
		gpus := sysfsGPUs(fsys, includeNvidia)
		if len(gpus) > 1 {
			t.Fatalf("%d cards from one folder", len(gpus))
		}
		if !drmCard.MatchString(card) && len(gpus) != 0 {
			t.Fatalf("folder %q is not a card but gave %+v", card, gpus)
		}
		for _, g := range gpus {
			if g.Name == "" || g.Name != strings.TrimSpace(g.Name) {
				t.Fatalf("card name %q", g.Name)
			}
			if g.Kind == GPUNvidia && !includeNvidia {
				t.Fatal("NVIDIA card from sysfs while nvidia-smi found cards")
			}
			if g.Kind != GPUAMD && g.Kind != GPUIntel && g.Kind != GPUNvidia {
				t.Fatalf("kind %q from sysfs", g.Kind)
			}
			fitsView(t, "vram", g.MemoryBytes)
		}
	})
}

// fuzzSysctls answers from fixed values; an empty str or a value with err
// set fails.
type fuzzSysctls struct {
	brand            string
	ncpu, arm64      uint32
	mem              uint64
	failNcpu, failAr bool
	mach             string
}

func (s fuzzSysctls) str(string) (string, error) { return s.brand, nil }
func (s fuzzSysctls) u32(name string) (uint32, error) {
	switch {
	case name == "hw.ncpu" && !s.failNcpu:
		return s.ncpu, nil
	case name == "hw.optional.arm64" && !s.failAr:
		return s.arm64, nil
	}
	return 0, errors.New("no such sysctl")
}
func (s fuzzSysctls) u64(string) (uint64, error) { return s.mem, nil }
func (s fuzzSysctls) machine() string            { return s.mach }

func FuzzDarwinFacts(f *testing.F) {
	f.Add("\x00 ", uint32(2), uint64(16<<30), uint32(1), false, true, "0")
	f.Add("Apple M2 Pro\x00\x00", uint32(12), uint64(16<<30), uint32(1), false, false, "arm64")
	f.Add("  Intel(R)   Core(TM) i9  ", uint32(1<<20), uint64(math.MaxUint64), uint32(0), false, true, "x86_64")
	f.Fuzz(func(t *testing.T, brand string, ncpu uint32, mem uint64, arm64 uint32, failNcpu, failAr bool, mach string) {
		s := fuzzSysctls{brand: brand, ncpu: ncpu, mem: mem, arm64: arm64, failNcpu: failNcpu, failAr: failAr, mach: mach}
		name, cores, ram, apple := darwinFacts(s)
		if cores < 0 || cores >= 1<<16 {
			t.Fatalf("cores = %d", cores)
		}
		oneLineName(t, "cpu name", name)
		if strings.HasSuffix(name, "\x00") {
			t.Fatalf("cpu name %q keeps a trailing NUL", name)
		}
		want := mem
		if mem > maxMemoryBytes {
			want = 0 // a misread counts as unknown
		}
		if ram != want {
			t.Fatalf("ram %d, want %d", ram, want)
		}
		gpus := darwinGPUs(name, ram, apple)
		if apple != (len(gpus) == 1) {
			t.Fatalf("apple = %v but %d GPUs", apple, len(gpus))
		}
		fitsView(t, "hw.memsize", ram)
	})
}

// FuzzTierMonotonic: more memory, disk or graphics memory never lowers the
// tier.
func FuzzTierMonotonic(f *testing.F) {
	f.Add(uint64(8<<30), uint64(100<<30), true, uint64(0), "nvidia", uint64(1<<30), uint64(1<<30), uint64(10<<30))
	f.Fuzz(func(t *testing.T, ram, disk uint64, known bool, gpuMem uint64, kind string, addRAM, addGPU, need uint64) {
		rank := map[TierName]int{TierBelowMinimum: 0, TierSmall: 1, TierStandard: 2}
		info := Info{TotalRAMBytes: ram, DiskFreeBytes: disk, DiskKnown: known, GPUs: []GPU{{Name: "g", Kind: GPUKind(kind), MemoryBytes: gpuMem}}}
		lo, short := Tier(info, need)
		if (lo == TierBelowMinimum) != (len(short) > 0) {
			t.Fatalf("tier %s with %d shortfalls", lo, len(short))
		}
		for _, sf := range short {
			if sf.Message == "" || sf.Have >= sf.Need {
				t.Fatalf("shortfall %+v", sf)
			}
		}
		more := info
		more.GPUs = []GPU{info.GPUs[0]}
		if ram+addRAM >= ram {
			more.TotalRAMBytes = ram + addRAM
		}
		if gpuMem+addGPU >= gpuMem {
			more.GPUs[0].MemoryBytes = gpuMem + addGPU
		}
		if more.TotalRAMBytes == 0 && ram != 0 {
			return
		}
		if ram == 0 && more.TotalRAMBytes != 0 {
			return // 0 means unknown, which never counts as short
		}
		hi, _ := Tier(more, need)
		if rank[hi] < rank[lo] {
			t.Fatalf("more hardware lowered the tier: %s -> %s (%+v -> %+v)", lo, hi, info, more)
		}
	})
}
