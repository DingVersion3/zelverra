package hardware

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// maxProbeOutput caps what a probe command may write; nvidia-smi's answer
// is a few hundred bytes.
const maxProbeOutput = 64 << 10

// runProbe runs a probe command directly (no shell) with ProbeTimeout and
// returns its standard output. A command that fails or times out returns an
// error and its output is not used.
func runProbe(ctx context.Context, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	out := &cappedBuffer{max: maxProbeOutput}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("run %s: %w", path, err)
	}
	return out.buf, nil
}

// findTool finds a program on PATH, or else at the first of fallbacks that
// is a regular file. A program PATH finds only in the current folder is not
// used.
func findTool(name string, fallbacks ...string) (string, bool) {
	// LookPath refuses a match in the current folder with exec.ErrDot,
	// which lands here as any other error.
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	for _, p := range fallbacks {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

type cappedBuffer struct {
	buf []byte
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

// nvidiaGPUs asks nvidia-smi for the NVIDIA cards.
func nvidiaGPUs(ctx context.Context, fallbacks ...string) []GPU {
	tool, ok := findTool("nvidia-smi", fallbacks...)
	if !ok {
		return nil
	}
	out, err := runProbe(ctx, tool, "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")
	if err != nil {
		return nil
	}
	return parseNvidiaSMI(string(out))
}
