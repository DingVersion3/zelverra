package hardware

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

type darwinProber struct{}

func newProber() prober { return darwinProber{} }

func (darwinProber) cpu(context.Context) (string, int) {
	name, cores, _, _ := darwinFacts(unixSysctls{})
	return name, cores
}

func (darwinProber) ramBytes(context.Context) uint64 {
	_, _, ram, _ := darwinFacts(unixSysctls{})
	return ram
}

func (darwinProber) gpus(_ context.Context, ramBytes uint64) []GPU {
	name, _, _, apple := darwinFacts(unixSysctls{})
	return darwinGPUs(name, ramBytes, apple)
}

func (darwinProber) diskFree(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("statfs: %w", err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// unixSysctls reads sysctl through the kernel call, with no command run.
type unixSysctls struct{}

func (unixSysctls) str(name string) (string, error) { return unix.Sysctl(name) }
func (unixSysctls) u32(name string) (uint32, error) { return unix.SysctlUint32(name) }
func (unixSysctls) u64(name string) (uint64, error) { return unix.SysctlUint64(name) }

func (unixSysctls) machine() string {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return ""
	}
	return strings.TrimRight(string(u.Machine[:]), "\x00")
}
