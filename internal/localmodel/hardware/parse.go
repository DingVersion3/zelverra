package hardware

// Parsers for what the probes read. They are pure and build on every
// operating system, so the tests run them on fixture text everywhere.

import (
	"bufio"
	"encoding/binary"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const mib uint64 = 1 << 20

// parseMeminfo returns MemTotal from /proc/meminfo in bytes, or 0.
func parseMeminfo(text string) uint64 {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(key) != "MemTotal" {
			continue
		}
		fields := strings.Fields(val)
		if len(fields) == 0 {
			return 0
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0
		}
		unit := "kb"
		if len(fields) > 1 {
			unit = strings.ToLower(fields[1])
		}
		switch unit {
		case "kb":
			return mulNoOverflow(n, 1024)
		case "b":
			return n
		default:
			return 0
		}
	}
	return 0
}

// parseCPUInfo returns the processor's name and the number of logical
// processors listed in /proc/cpuinfo. x86 has "model name" on every
// processor; ARM often has none, so it falls back to the board's "Model" or
// "Hardware" line, and returns an empty name when there is neither.
func parseCPUInfo(text string) (name string, cores int) {
	var modelName, model, hardware string
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Join(strings.Fields(val), " ")
		switch key {
		case "processor":
			if _, err := strconv.Atoi(val); err == nil {
				cores++
			}
		case "model name", "cpu model": // "cpu model" is MIPS
			if modelName == "" {
				modelName = val
			}
		case "Model":
			if model == "" {
				model = val
			}
		case "Hardware":
			if hardware == "" {
				hardware = val
			}
		}
	}
	for _, n := range []string{modelName, model, hardware} {
		if n != "" {
			return n, cores
		}
	}
	return "", cores
}

// parseNvidiaSMI reads the output of
// `nvidia-smi --query-gpu=name,memory.total --format=csv,noheader,nounits`:
// one "name, MiB" line per card. Lines that are not that shape, such as an
// error message, are skipped. A memory field like "[N/A]" keeps the card
// with its memory unknown.
func parseNvidiaSMI(text string) []GPU {
	var gpus []GPU
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		i := strings.LastIndex(line, ",")
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		memField := strings.TrimSpace(line[i+1:])
		if name == "" || strings.HasPrefix(name, "[") {
			continue
		}
		var memBytes uint64
		if n, err := strconv.ParseFloat(memField, 64); err == nil && n >= 0 && n < 1<<40 {
			memBytes = uint64(n) * mib
		} else if !strings.HasPrefix(memField, "[") {
			continue
		}
		gpus = append(gpus, GPU{Name: name, Kind: GPUNvidia, MemoryBytes: memBytes})
	}
	return gpus
}

// kindFromVendor names a GPU's kind from the words in its name or driver
// provider, for example "NVIDIA", "Advanced Micro Devices, Inc." or "Intel
// Corporation".
func kindFromVendor(words ...string) GPUKind {
	for _, w := range words {
		lw := strings.ToLower(w)
		switch {
		case strings.Contains(lw, "nvidia"):
			return GPUNvidia
		case strings.Contains(lw, "advanced micro devices"), containsWord(lw, "amd"),
			containsWord(lw, "ati"), strings.Contains(lw, "radeon"):
			return GPUAMD
		case strings.Contains(lw, "intel"):
			return GPUIntel
		}
	}
	return GPUOther
}

func containsWord(s, word string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if f == word {
			return true
		}
	}
	return false
}

// Registry value types, as the Windows API numbers them.
const (
	regDWORD  = 4
	regBinary = 3
	regQWORD  = 11
)

// parseRegMemory reads a display adapter's memory size from a raw registry
// value: HardwareInformation.qwMemorySize is a QWORD, while the older
// HardwareInformation.MemorySize is a DWORD or 4 bytes of REG_BINARY.
func parseRegMemory(valType uint32, data []byte) (uint64, bool) {
	switch {
	case valType == regQWORD && len(data) == 8:
		return binary.LittleEndian.Uint64(data), true
	case (valType == regDWORD || valType == regBinary) && len(data) == 4:
		return uint64(binary.LittleEndian.Uint32(data)), true
	case valType == regBinary && len(data) == 8:
		return binary.LittleEndian.Uint64(data), true
	}
	return 0, false
}

// regAdapter is one display adapter's values under the registry class key
// {4d36e968-e325-11ce-bfc1-08002be10318}.
type regAdapter struct {
	DriverDesc   string
	ProviderName string
	MemoryBytes  uint64
}

// windowsGPUs merges nvidia-smi's cards with the registry's adapters. When
// nvidia-smi listed cards its figures win, so the registry's NVIDIA entries
// are dropped; otherwise they are kept. Microsoft's own adapters (the basic
// display driver, remote desktop, Hyper-V) are not real graphics cards and
// are left out.
func windowsGPUs(fromSMI []GPU, adapters []regAdapter) []GPU {
	gpus := append([]GPU(nil), fromSMI...)
	for _, a := range adapters {
		name := strings.TrimSpace(a.DriverDesc)
		provider := strings.TrimSpace(a.ProviderName)
		if name == "" || strings.EqualFold(provider, "Microsoft") {
			continue
		}
		kind := kindFromVendor(provider, name)
		if kind == GPUNvidia && len(fromSMI) > 0 {
			continue
		}
		gpus = append(gpus, GPU{Name: name, Kind: kind, MemoryBytes: a.MemoryBytes})
	}
	return gpus
}

var drmCard = regexp.MustCompile(`^card[0-9]+$`)

// sysfsGPUs reads graphics cards from /sys/class/drm, given as drm. It
// returns AMD and Intel cards, plus NVIDIA ones when includeNvidia is set
// (used when nvidia-smi found nothing, so a card without its driver tools
// still shows up). AMD's amdgpu driver reports dedicated memory in
// device/mem_info_vram_total.
func sysfsGPUs(drm fs.FS, includeNvidia bool) []GPU {
	entries, err := fs.ReadDir(drm, ".")
	if err != nil {
		return nil
	}
	var gpus []GPU
	for _, e := range entries {
		if !drmCard.MatchString(e.Name()) {
			continue
		}
		dev := path.Join(e.Name(), "device")
		var kind GPUKind
		switch readTrim(drm, path.Join(dev, "vendor")) {
		case "0x1002":
			kind = GPUAMD
		case "0x8086":
			kind = GPUIntel
		case "0x10de":
			if !includeNvidia {
				continue
			}
			kind = GPUNvidia
		default:
			continue
		}
		var memBytes uint64
		if n, err := strconv.ParseUint(readTrim(drm, path.Join(dev, "mem_info_vram_total")), 10, 64); err == nil {
			memBytes = n
		}
		name := readTrim(drm, path.Join(dev, "product_name"))
		if name == "" {
			name = map[GPUKind]string{GPUAMD: "AMD GPU", GPUIntel: "Intel GPU", GPUNvidia: "NVIDIA GPU"}[kind]
		}
		gpus = append(gpus, GPU{Name: name, Kind: kind, MemoryBytes: memBytes})
	}
	return gpus
}

func readTrim(fsys fs.FS, name string) string {
	b, err := fs.ReadFile(fsys, name)
	if err != nil || len(b) > 4096 {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// sysctls is the slice of sysctl macOS gives Detect.
type sysctls interface {
	str(name string) (string, error)
	u32(name string) (uint32, error)
	u64(name string) (uint64, error)
	// machine is uname's machine field, "arm64" on Apple silicon.
	machine() string
}

// darwinFacts reads macOS's processor, memory and Apple silicon facts.
// hw.optional.arm64 is 1 on Apple silicon even when Zelverra runs as an
// Intel build under Rosetta; uname's machine field is the fallback.
func darwinFacts(s sysctls) (cpuName string, cores int, ramBytes uint64, appleSilicon bool) {
	if v, err := s.str("machdep.cpu.brand_string"); err == nil {
		cpuName = strings.Join(strings.Fields(strings.TrimRight(v, "\x00")), " ")
	}
	if v, err := s.u32("hw.ncpu"); err == nil && v < 1<<16 {
		cores = int(v)
	}
	if v, err := s.u64("hw.memsize"); err == nil {
		ramBytes = v
	}
	if v, err := s.u32("hw.optional.arm64"); err == nil {
		appleSilicon = v == 1
	} else {
		appleSilicon = s.machine() == "arm64"
	}
	return cpuName, cores, ramBytes, appleSilicon
}

// darwinGPUs reports Apple silicon's built-in GPU, whose memory is the
// unified RAM. Intel Macs get no entry: Ollama runs on their processor, so
// their graphics cards do not change the tier.
func darwinGPUs(cpuName string, ramBytes uint64, appleSilicon bool) []GPU {
	if !appleSilicon {
		return nil
	}
	name := cpuName
	if name == "" {
		name = "Apple silicon"
	}
	return []GPU{{Name: name + " GPU", Kind: GPUApple, MemoryBytes: ramBytes}}
}

func mulNoOverflow(a, b uint64) uint64 {
	if a != 0 && a*b/a != b {
		return 0
	}
	return a * b
}
