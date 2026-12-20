package hardware

import (
	"encoding/binary"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestParseMeminfo(t *testing.T) {
	tests := []struct {
		name string
		text string
		want uint64
	}{
		{"typical", "MemTotal:       16308936 kB\nMemFree:         1092548 kB\nMemAvailable:    9876543 kB\n", 16308936 * 1024},
		{"not first line", "MemFree: 1 kB\nMemTotal: 8000000 kB\n", 8000000 * 1024},
		{"missing", "MemFree: 1 kB\n", 0},
		{"garbage value", "MemTotal: lots kB\n", 0},
		{"empty value", "MemTotal:\n", 0},
		{"unknown unit", "MemTotal: 16 GB\n", 0},
		{"empty", "", 0},
		{"overflow", "MemTotal: 99999999999999999999 kB\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseMeminfo(tt.text); got != tt.want {
				t.Errorf("parseMeminfo = %d, want %d", got, tt.want)
			}
		})
	}
}

const cpuinfoX86 = `processor	: 0
vendor_id	: AuthenticAMD
model name	: AMD Ryzen 9 5900X 12-Core Processor
cpu cores	: 12

processor	: 1
vendor_id	: AuthenticAMD
model name	: AMD Ryzen 9 5900X 12-Core Processor

processor	: 2
model name	: AMD Ryzen 9 5900X 12-Core Processor

processor	: 3
model name	: AMD Ryzen 9 5900X 12-Core Processor
`

// A Raspberry Pi: no "model name", the board in "Model".
const cpuinfoPi = `processor	: 0
BogoMIPS	: 108.00
Features	: fp asimd evtstrm crc32 cpuid
CPU implementer	: 0x41
CPU part	: 0xd08

processor	: 1
BogoMIPS	: 108.00
CPU part	: 0xd08

Hardware	: BCM2835
Revision	: c03112
Model		: Raspberry Pi 4 Model B Rev 1.2
`

// An ARM server: nothing names the processor.
const cpuinfoARMBare = `processor	: 0
BogoMIPS	: 50.00
CPU implementer	: 0x41

processor	: 1
BogoMIPS	: 50.00
`

func TestParseCPUInfo(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		wantName  string
		wantCores int
	}{
		{"x86", cpuinfoX86, "AMD Ryzen 9 5900X 12-Core Processor", 4},
		{"arm board", cpuinfoPi, "Raspberry Pi 4 Model B Rev 1.2", 2},
		{"arm hardware only", "processor : 0\nHardware : Qualcomm SM8250\n", "Qualcomm SM8250", 1},
		{"arm bare", cpuinfoARMBare, "", 2},
		{"empty", "", "", 0},
		{"garbage", "no colons here\n\x00\xff\nprocessor : x\n", "", 0},
		{"squeezes spaces", "processor : 0\nmodel name : Intel(R)  Core(TM)   i7  \n", "Intel(R) Core(TM) i7", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, cores := parseCPUInfo(tt.text)
			if name != tt.wantName || cores != tt.wantCores {
				t.Errorf("parseCPUInfo = (%q, %d), want (%q, %d)", name, cores, tt.wantName, tt.wantCores)
			}
		})
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []GPU
	}{
		{"one card", "NVIDIA GeForce RTX 3080, 10240\n", []GPU{
			{Name: "NVIDIA GeForce RTX 3080", Kind: GPUNvidia, MemoryBytes: 10240 * mib},
		}},
		{"two cards, CRLF", "NVIDIA GeForce RTX 4090, 24564\r\nNVIDIA GeForce GTX 1650, 4096\r\n", []GPU{
			{Name: "NVIDIA GeForce RTX 4090", Kind: GPUNvidia, MemoryBytes: 24564 * mib},
			{Name: "NVIDIA GeForce GTX 1650", Kind: GPUNvidia, MemoryBytes: 4096 * mib},
		}},
		{"memory not available", "NVIDIA A100-SXM4-40GB, [N/A]\n", []GPU{
			{Name: "NVIDIA A100-SXM4-40GB", Kind: GPUNvidia},
		}},
		{"driver error", "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.\n", nil},
		{"nvml error", "Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 535.183\n", nil},
		{"garbage between cards", "NVIDIA T4, 15360\n\n, 100\nwhat, ever\n[Unknown Error], 1\nNVIDIA L4, 23034\n", []GPU{
			{Name: "NVIDIA T4", Kind: GPUNvidia, MemoryBytes: 15360 * mib},
			{Name: "NVIDIA L4", Kind: GPUNvidia, MemoryBytes: 23034 * mib},
		}},
		{"negative or huge", "A, -5\nB, 1e30\n", nil},
		{"empty", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseNvidiaSMI(tt.text); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseNvidiaSMI = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestKindFromVendor(t *testing.T) {
	tests := []struct {
		words []string
		want  GPUKind
	}{
		{[]string{"NVIDIA", "NVIDIA GeForce RTX 3080"}, GPUNvidia},
		{[]string{"Advanced Micro Devices, Inc.", "AMD Radeon RX 6800"}, GPUAMD},
		{[]string{"ATI Technologies Inc.", "Radeon HD 5770"}, GPUAMD},
		{[]string{"", "AMD Radeon(TM) Graphics"}, GPUAMD},
		{[]string{"Intel Corporation", "Intel(R) UHD Graphics 620"}, GPUIntel},
		{[]string{"Qualcomm", "Adreno X1-85 GPU"}, GPUOther},
		{[]string{"Corporation", "Nation Graphics"}, GPUOther}, // "ati" and "amd" only as words
		{nil, GPUOther},
	}
	for _, tt := range tests {
		if got := kindFromVendor(tt.words...); got != tt.want {
			t.Errorf("kindFromVendor(%q) = %q, want %q", tt.words, got, tt.want)
		}
	}
}

func le64(v uint64) []byte { b := make([]byte, 8); binary.LittleEndian.PutUint64(b, v); return b }
func le32(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }

func TestParseRegMemory(t *testing.T) {
	tests := []struct {
		name   string
		typ    uint32
		data   []byte
		want   uint64
		wantOK bool
	}{
		{"qword 10 GiB", regQWORD, le64(10 * GiB), 10 * GiB, true},
		{"qword 24 GiB, past 4 GB", regQWORD, le64(24 * GiB), 24 * GiB, true},
		{"dword", regDWORD, le32(2 << 30), 2 << 30, true},
		{"binary 4 bytes", regBinary, le32(1 << 30), 1 << 30, true},
		{"binary 8 bytes", regBinary, le64(12 * GiB), 12 * GiB, true},
		{"qword too short", regQWORD, []byte{1, 2, 3}, 0, false},
		{"string type", 1, []byte("8192"), 0, false},
		{"empty", regBinary, nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseRegMemory(tt.typ, tt.data)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("parseRegMemory = (%d, %v), want (%d, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestWindowsGPUs(t *testing.T) {
	adapters := []regAdapter{
		{DriverDesc: "NVIDIA GeForce RTX 3080", ProviderName: "NVIDIA", MemoryBytes: 10 * GiB},
		{DriverDesc: "AMD Radeon(TM) Graphics", ProviderName: "Advanced Micro Devices, Inc.", MemoryBytes: 512 * mib},
		{DriverDesc: "Intel(R) UHD Graphics 770", ProviderName: "Intel Corporation", MemoryBytes: 128 * mib},
		{DriverDesc: "Microsoft Basic Display Adapter", ProviderName: "Microsoft"},
		{DriverDesc: "  ", ProviderName: "NVIDIA"},
		{DriverDesc: "Parsec Virtual Display Adapter", ProviderName: "Parsec Cloud, Inc."},
	}

	t.Run("nvidia-smi wins for NVIDIA", func(t *testing.T) {
		smi := []GPU{{Name: "NVIDIA GeForce RTX 3080", Kind: GPUNvidia, MemoryBytes: 10240 * mib}}
		want := []GPU{
			smi[0],
			{Name: "AMD Radeon(TM) Graphics", Kind: GPUAMD, MemoryBytes: 512 * mib},
			{Name: "Intel(R) UHD Graphics 770", Kind: GPUIntel, MemoryBytes: 128 * mib},
			{Name: "Parsec Virtual Display Adapter", Kind: GPUOther},
		}
		if got := windowsGPUs(smi, adapters); !reflect.DeepEqual(got, want) {
			t.Errorf("windowsGPUs =\n%+v\nwant\n%+v", got, want)
		}
	})
	t.Run("registry alone", func(t *testing.T) {
		got := windowsGPUs(nil, adapters[:1])
		want := []GPU{{Name: "NVIDIA GeForce RTX 3080", Kind: GPUNvidia, MemoryBytes: 10 * GiB}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("windowsGPUs = %+v, want %+v", got, want)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		if got := windowsGPUs(nil, nil); len(got) != 0 {
			t.Errorf("windowsGPUs = %+v, want none", got)
		}
	})
}

func TestSysfsGPUs(t *testing.T) {
	drm := fstest.MapFS{
		"card0/device/vendor":              {Data: []byte("0x1002\n")},
		"card0/device/mem_info_vram_total": {Data: []byte("17163091968\n")},
		"card0/device/product_name":        {Data: []byte("Radeon RX 7900 XT\n")},
		"card0-DP-1/status":                {Data: []byte("connected\n")},
		"card1/device/vendor":              {Data: []byte("0x1002\n")},
		"card1/device/mem_info_vram_total": {Data: []byte("not a number\n")},
		"card2/device/vendor":              {Data: []byte("0x10de\n")},
		"card3/device/vendor":              {Data: []byte("0x8086\n")},
		"card4/device/vendor":              {Data: []byte("0x1af4\n")}, // virtio
		"card5/device/mem_info_vram_total": {Data: []byte("1\n")},      // no vendor
		"renderD128/device/vendor":         {Data: []byte("0x1002\n")},
		"version":                          {Data: []byte("drm 1.1.0\n")},
	}
	amd := []GPU{
		{Name: "Radeon RX 7900 XT", Kind: GPUAMD, MemoryBytes: 17163091968},
		{Name: "AMD GPU", Kind: GPUAMD},
	}
	intel := GPU{Name: "Intel GPU", Kind: GPUIntel}

	if got, want := sysfsGPUs(drm, false), append(append([]GPU{}, amd...), intel); !reflect.DeepEqual(got, want) {
		t.Errorf("without NVIDIA =\n%+v\nwant\n%+v", got, want)
	}
	want := append(append([]GPU{}, amd...), GPU{Name: "NVIDIA GPU", Kind: GPUNvidia}, intel)
	if got := sysfsGPUs(drm, true); !reflect.DeepEqual(got, want) {
		t.Errorf("with NVIDIA =\n%+v\nwant\n%+v", got, want)
	}
	if got := sysfsGPUs(fstest.MapFS{}, true); len(got) != 0 {
		t.Errorf("empty drm = %+v, want none", got)
	}
}

// TestAbsurdSizesAreUnknown: a memory figure past 1 PiB is a misread, and
// counts as unknown rather than a huge machine (or, past 2^63, a negative
// one once it reaches the view's int64).
func TestAbsurdSizesAreUnknown(t *testing.T) {
	if got := parseMeminfo("MemTotal: 2251799813685248 kB\n"); got != 0 {
		t.Errorf("meminfo of 2 PiB = %d, want 0", got)
	}
	if got := parseMeminfo("MemTotal: 9223372036854775808 b\n"); got != 0 {
		t.Errorf("meminfo of 2^63 bytes = %d, want 0", got)
	}
	if got := parseMeminfo("MemTotal: 1099511627776 kB\n"); got != maxMemoryBytes {
		t.Errorf("meminfo of exactly 1 PiB = %d, want %d", got, maxMemoryBytes)
	}
	if got, ok := parseRegMemory(regQWORD, le64(1<<63)); ok || got != 0 {
		t.Errorf("registry qword 2^63 = (%d, %v), want (0, false)", got, ok)
	}
	if got, ok := parseRegMemory(regBinary, le64(maxMemoryBytes+1)); ok || got != 0 {
		t.Errorf("registry binary past 1 PiB = (%d, %v), want (0, false)", got, ok)
	}
	if got := parseNvidiaSMI("NVIDIA X, 1073741825\n"); len(got) != 1 || got[0].MemoryBytes != 0 {
		t.Errorf("nvidia-smi past 1 PiB = %+v, want the card with its memory unknown", got)
	}
	drm := fstest.MapFS{
		"card0/device/vendor":              {Data: []byte("0x1002\n")},
		"card0/device/mem_info_vram_total": {Data: []byte("18446744073709551615\n")},
	}
	if got := sysfsGPUs(drm, false); len(got) != 1 || got[0].MemoryBytes != 0 {
		t.Errorf("sysfs vram of 2^64-1 = %+v, want the card with its memory unknown", got)
	}
	if got := windowsGPUs(nil, []regAdapter{{DriverDesc: "AMD Radeon", ProviderName: "AMD", MemoryBytes: 1 << 63}}); len(got) != 1 || got[0].MemoryBytes != 0 {
		t.Errorf("registry adapter of 2^63 bytes = %+v, want its memory unknown", got)
	}
}

// TestNamesAreOneCleanLine: control characters in a probe's names, such
// as a carriage return or a NUL from nvidia-smi, never reach the UI.
func TestNamesAreOneCleanLine(t *testing.T) {
	if got := parseNvidiaSMI("NVIDIA\rGeForce\x00 RTX\t4070 , 12282\n"); len(got) != 1 || got[0].Name != "NVIDIA GeForce RTX 4070" {
		t.Errorf("nvidia-smi name = %+v, want NVIDIA GeForce RTX 4070", got)
	}
	if got := parseNvidiaSMI("\r\x00, 5\n"); len(got) != 0 {
		t.Errorf("a name of control characters only gave %+v", got)
	}
	if name, _ := parseCPUInfo("processor : 0\nmodel name : Intel\x1b[31m Core\n"); name != "Intel [31m Core" {
		t.Errorf("cpuinfo name = %q", name)
	}
	if got := windowsGPUs(nil, []regAdapter{{DriverDesc: "AMD\r\nRadeon\x00", ProviderName: "AMD"}}); len(got) != 1 || got[0].Name != "AMD Radeon" {
		t.Errorf("registry adapter name = %+v, want AMD Radeon", got)
	}
}
