//go:build localmodel_e2e && linux

package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processesUnder lists the processes whose program, or command line, is in
// dir, from /proc.
func processesUnder(dir string) (procList, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	prefix := dir + string(filepath.Separator)
	out := procList{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exe, _ := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		cmd, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		line := strings.ReplaceAll(string(cmd), "\x00", " ")
		if strings.HasPrefix(exe, prefix) || strings.Contains(line, prefix) {
			out[pid] = strings.TrimSpace(exe + " " + line)
		}
	}
	return out, nil
}
