package hardware

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type windowsProber struct{}

func newProber() prober { return windowsProber{} }

func (windowsProber) cpu(context.Context) (string, int) {
	cores := int(windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS))
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return "", cores
	}
	defer k.Close()
	name, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return "", cores
	}
	return strings.Join(strings.Fields(name), " "), cores
}

// memoryStatusEx is MEMORYSTATUSEX; x/sys/windows has no wrapper for
// GlobalMemoryStatusEx.
type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func (windowsProber) ramBytes(context.Context) uint64 {
	if procGlobalMemoryStatusEx.Find() != nil {
		return 0
	}
	ms := memoryStatusEx{length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r == 0 {
		return 0
	}
	return saneMemory(ms.totalPhys)
}

// gpus asks nvidia-smi, which the NVIDIA driver installs in System32 (or
// NVSMI on old drivers), then reads the display adapters from the registry.
// WMI's AdapterRAM is not used: it is 32 bits and stops at 4 GB.
func (windowsProber) gpus(ctx context.Context, _ uint64) []GPU {
	var fallbacks []string
	if sys, err := windows.GetSystemDirectory(); err == nil {
		fallbacks = append(fallbacks, filepath.Join(sys, "nvidia-smi.exe"))
	}
	if pf := os.Getenv("ProgramW6432"); pf != "" {
		fallbacks = append(fallbacks, filepath.Join(pf, "NVIDIA Corporation", "NVSMI", "nvidia-smi.exe"))
	}
	return windowsGPUs(nvidiaGPUs(ctx, fallbacks...), registryAdapters())
}

const displayClassKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

var adapterSubkey = regexp.MustCompile(`^[0-9]{4}$`)

func registryAdapters() []regAdapter {
	class, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClassKey, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer class.Close()
	names, err := class.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var out []regAdapter
	for _, n := range names {
		if !adapterSubkey.MatchString(n) {
			continue // "Properties" and the like
		}
		if a, ok := readAdapter(class, n); ok {
			out = append(out, a)
		}
	}
	return out
}

func readAdapter(class registry.Key, sub string) (regAdapter, bool) {
	k, err := registry.OpenKey(class, sub, registry.QUERY_VALUE)
	if err != nil {
		return regAdapter{}, false
	}
	defer k.Close()
	var a regAdapter
	a.DriverDesc, _, _ = k.GetStringValue("DriverDesc")
	a.ProviderName, _, _ = k.GetStringValue("ProviderName")
	for _, v := range []string{"HardwareInformation.qwMemorySize", "HardwareInformation.MemorySize"} {
		buf := make([]byte, 16)
		n, typ, err := k.GetValue(v, buf)
		if err != nil || n > len(buf) {
			continue
		}
		if mem, ok := parseRegMemory(typ, buf[:n]); ok {
			a.MemoryBytes = mem
			break
		}
	}
	return a, a.DriverDesc != ""
}

func (windowsProber) diskFree(dir string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, fmt.Errorf("disk path: %w", err)
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, fmt.Errorf("GetDiskFreeSpaceEx: %w", err)
	}
	return free, nil
}
