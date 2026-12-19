//go:build localmodel_e2e && darwin

package e2e

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// processesUnder lists the processes whose command line runs a program in
// dir, from ps.
func processesUnder(dir string) (procList, error) {
	b, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	prefix := dir + string(filepath.Separator)
	out := procList{}
	for _, line := range strings.Split(string(b), "\n") {
		pidStr, cmd, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		if strings.Contains(cmd, prefix) {
			out[pid] = strings.TrimSpace(cmd)
		}
	}
	return out, nil
}
