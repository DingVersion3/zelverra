//go:build !linux && !windows && !darwin

package hardware

import (
	"context"
	"errors"
)

// otherProber is for operating systems Zelverra does not ship on. It finds
// nothing, so Tier treats every part as unknown.
type otherProber struct{}

func newProber() prober { return otherProber{} }

func (otherProber) cpu(context.Context) (string, int)  { return "", 0 }
func (otherProber) ramBytes(context.Context) uint64    { return 0 }
func (otherProber) gpus(context.Context, uint64) []GPU { return nil }
func (otherProber) diskFree(string) (uint64, error) {
	return 0, errors.New("disk space not supported here")
}
