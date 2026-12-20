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
		{hardware.TierStandard, Standard, true},
		{hardware.TierSmall, Qwen35_4B, true},
		{hardware.TierBelowMinimum, Model{}, false},
	} {
		got, ok := ForTier(tc.tier)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ForTier(%s) = %+v, %v", tc.tier, got, ok)
		}
	}
	if Standard.Name != "qwen3.5:4b" || !Standard.OnGPU || Small.Name != "qwen3.5:4b" || Small.OnGPU {
		t.Errorf("standard = %+v, small = %+v: both tiers get 4B, on the GPU and the processor", Standard, Small)
	}
	if Qwen35_9B.SizeBytes != 6550825373 || Qwen35_4B.SizeBytes != 3324173757 {
		t.Error("model sizes changed: update them from the registry manifests")
	}
}

func TestNamed(t *testing.T) {
	if m, ok := Named("qwen3.5:4b"); !ok || m != Qwen35_4B {
		t.Errorf("Named(qwen3.5:4b) = %+v, %v", m, ok)
	}
	// A 9B install from before the tiers changed is still known.
	if m, ok := Named("qwen3.5:9b"); !ok || m != Qwen35_9B {
		t.Errorf("Named(qwen3.5:9b) = %+v, %v", m, ok)
	}
	if _, ok := Named("made-up:1b"); ok {
		t.Error("an unknown model was found")
	}
}
