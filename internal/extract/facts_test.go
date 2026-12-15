package extract

import (
	"encoding/json"
	"slices"
	"testing"
)

// The schema and the Go types must agree on every field and allowed value.
func TestSchemaMatchesFacts(t *testing.T) {
	var s struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum  []string `json:"enum"`
			Items struct {
				Enum []string `json:"enum"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(Schema, &s); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(Facts{})
	var fields map[string]any
	json.Unmarshal(b, &fields)
	for k := range fields {
		if !slices.Contains(s.Required, k) {
			t.Errorf("schema does not require %q", k)
		}
	}
	if len(fields) != len(s.Required) {
		t.Errorf("schema requires %v, Facts has %d fields", s.Required, len(fields))
	}
	if !slices.Equal(s.Properties["seniority"].Enum, Seniorities) || !slices.Equal(s.Properties["work_modes"].Items.Enum, WorkModes) {
		t.Error("schema enums differ from the Go lists")
	}
}
