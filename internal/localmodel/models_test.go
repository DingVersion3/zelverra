package localmodel

import (
	"testing"

	"github.com/DingVersion3/zelverra/internal/localmodel/hardware"
)

func TestForTier(t *testing.T) {
	for _, tc := range []struct {
		tier hardware.TierName
		want Model
		ok   bool
	}{
		{hardware.TierStandard, Qwen35_9B, true},
		{hardware.TierSmall, Qwen35_4B, true},
		{hardware.TierBelowMinimum, Model{}, false},
	} {
		got, ok := ForTier(tc.tier)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ForTier(%s) = %+v, %v", tc.tier, got, ok)
		}
	}
	if !Qwen35_9B.OnGPU || Qwen35_4B.OnGPU {
		t.Error("the 9B model runs on the GPU and the 4B on the processor")
	}
	if Qwen35_9B.SizeBytes != 6550825373 || Qwen35_4B.SizeBytes != 3324173757 {
		t.Error("model sizes changed: update them from the registry manifests")
	}
}

func TestNamed(t *testing.T) {
	if m, ok := Named("qwen3.5:4b"); !ok || m != Qwen35_4B {
		t.Errorf("Named(qwen3.5:4b) = %+v, %v", m, ok)
	}
	if _, ok := Named("made-up:1b"); ok {
		t.Error("an unknown model was found")
	}
}
