package hardware

import (
	"context"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type linuxProber struct{}

func newProber() prober { return linuxProber{} }

func (linuxProber) cpu(context.Context) (string, int) {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", 0
	}
	return parseCPUInfo(string(b))
}

func (linuxProber) ramBytes(context.Context) uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMeminfo(string(b))
}

// gpus asks nvidia-smi first. Under WSL the Windows driver puts it in
// /usr/lib/wsl/lib, which is not always on PATH. AMD and Intel cards come
// from /sys/class/drm.
func (linuxProber) gpus(ctx context.Context, _ uint64) []GPU {
	gpus := nvidiaGPUs(ctx, "/usr/lib/wsl/lib/nvidia-smi", "/usr/bin/nvidia-smi")
	return append(gpus, sysfsGPUs(os.DirFS("/sys/class/drm"), len(gpus) == 0)...)
}

func (linuxProber) diskFree(dir string) (uint64, error) {
	return statfsFree(dir)
}

func statfsFree(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("statfs: %w", err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
