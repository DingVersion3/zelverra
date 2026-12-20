// Package localmodel holds what Zelverra's local model depends on: the
// hardware check (package hardware), the Ollama that runs the model
// (package ollama), and, here, which model each hardware tier gets.
package localmodel

import "github.com/DingVersion3/zelverra/internal/localmodel/hardware"

// Model is a local model Zelverra installs.
type Model struct {
	// Name is the Ollama tag.
	Name string
	// Label is the name to show.
	Label string
	// SizeBytes is the download size: the sum of the layer sizes in the
	// model's manifest on registry.ollama.ai.
	SizeBytes int64
	// OnGPU: the model is meant to run on the graphics card rather than
	// the processor.
	OnGPU bool
}

// The models. Sizes come from
//
//	curl -s -H "Accept: application/vnd.docker.distribution.manifest.v2+json" \
//	  https://registry.ollama.ai/v2/library/qwen3.5/manifests/<tag>
//
// summing "size" over "layers" (the model weights, vision projector,
// template, license and parameters).
var (
	Qwen35_9B = Model{Name: "qwen3.5:9b", Label: "Qwen 3.5, 9B", SizeBytes: 6550825373, OnGPU: true}
	Qwen35_4B = Model{Name: "qwen3.5:4b", Label: "Qwen 3.5, 4B", SizeBytes: 3324173757, OnGPU: false}
)

// Standard and Small are the models the two tiers get. Both are Qwen 3.5
// 4B: after the seniority fix (#123) it scored the same as 9B on the full
// eval set (0.799 vs 0.802), runs twice as fast on the GPU, and is half the
// download and half the graphics memory, which leaves room on an 8 GB card.
// Standard runs it on the GPU, Small on the processor.
var (
	Standard = onGPU(Qwen35_4B)
	Small    = Qwen35_4B
)

func onGPU(m Model) Model {
	m.OnGPU = true
	return m
}

// byTier is the one place that matches tiers to models.
var byTier = map[hardware.TierName]Model{
	hardware.TierStandard: Standard,
	hardware.TierSmall:    Small,
}

// known lists every model Zelverra has installed under some tier, so an
// install made before a tier changed models is still recognised.
var known = []Model{Qwen35_4B, Qwen35_9B}

// ForTier returns the model for a tier; false below the minimum.
func ForTier(tier hardware.TierName) (Model, bool) {
	m, ok := byTier[tier]
	return m, ok
}

// Known returns every model Zelverra installs or has installed.
func Known() []Model { return append([]Model(nil), known...) }

// Named returns the model with an Ollama tag, for a model installed under
// an earlier tier; false if Zelverra does not know it.
func Named(name string) (Model, bool) {
	for _, m := range known {
		if m.Name == name {
			return m, true
		}
	}
	return Model{}, false
}
