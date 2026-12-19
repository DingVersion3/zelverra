package services

import (
	"context"
	"testing"
)

// Contract tests for the phase 5 stubs. They are replaced by tests of the
// real services as each is built.

func TestFieldQuestions(t *testing.T) {
	for _, f := range []FactField{FactSeniority, FactYears, FactStack, FactWorkModes, FactLocations, FactSalary, FactOther} {
		if FieldQuestion(f) == "" || FieldLabel(f) == "" {
			t.Errorf("%s has no question or label", f)
		}
	}
	if FieldQuestion("made_up") != FieldQuestion(FactOther) || FieldLabel("made_up") != "Other" {
		t.Error("an unknown fact does not read as Other")
	}
}

func TestHomeStub(t *testing.T) {
	ctx := context.Background()
	s := NewHomeService()
	v, err := s.GetHome(ctx)
	if err != nil || len(v.Tracked) != len(TrackerStatuses) {
		t.Fatalf("home = %+v, %v", v, err)
	}
	if err := s.MarkHomeVisited(ctx); err != nil {
		t.Error(err)
	}
}

func TestNoResponseDays(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t)
	if d, err := s.GetNoResponseDays(ctx); err != nil || d != DefaultNoResponseDays {
		t.Fatalf("default = %d, %v", d, err)
	}
	for _, bad := range []int{0, 13, 31, -5} {
		if err := s.SetNoResponseDays(ctx, bad); err == nil {
			t.Errorf("%d days was accepted", bad)
		}
	}
	if err := s.SetNoResponseDays(ctx, 14); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetNoResponseDays(ctx); d != 14 {
		t.Errorf("saved = %d, want 14", d)
	}
}
