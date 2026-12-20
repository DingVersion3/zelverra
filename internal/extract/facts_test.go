package extract

import (
	"encoding/json"
	"slices"
	"strings"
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

// TestSchemaListsUnknownSeniorityFirst: "unknown" is the default level, so
// it comes first in the schema's enum and has a description saying so.
func TestSchemaListsUnknownSeniorityFirst(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			Enum        []string `json:"enum"`
			Description string   `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(Schema, &s); err != nil {
		t.Fatal(err)
	}
	sen := s.Properties["seniority"]
	if len(sen.Enum) == 0 || sen.Enum[0] != "unknown" || !strings.Contains(sen.Description, `"unknown" unless`) {
		t.Errorf("seniority = %+v", sen)
	}
}
