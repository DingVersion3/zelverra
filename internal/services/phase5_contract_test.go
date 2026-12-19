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

func TestReviewStub(t *testing.T) {
	ctx := context.Background()
	s := NewReviewService()
	qs, err := s.ListQuestions(ctx)
	if err != nil || len(qs) == 0 {
		t.Fatalf("questions = %v, %v", qs, err)
	}
	if _, err := s.AnswerQuestion(ctx, qs[0].Key, "maybe"); err == nil {
		t.Error("an unknown answer was accepted")
	}
	res, err := s.AnswerQuestion(ctx, qs[0].Key, AnswerRulesOut)
	if err != nil || res.Saved == nil || res.Saved.Answer != AnswerRulesOut || res.Remaining != len(qs)-1 {
		t.Fatalf("answer = %+v, %v", res, err)
	}
	if n, _ := s.CountQuestions(ctx); n != len(qs)-1 {
		t.Errorf("count = %d after answering", n)
	}
	if _, err := s.AnswerQuestion(ctx, qs[0].Key, AnswerFine); err == nil {
		t.Error("an answered question was answered again")
	}
	res, err = s.AnswerQuestion(ctx, qs[1].Key, AnswerSkip)
	if err != nil || res.Saved != nil {
		t.Errorf("skip = %+v, %v; want no rule", res, err)
	}
}

func TestTrackerStub(t *testing.T) {
	ctx := context.Background()
	s := NewTrackerService()
	v, err := s.GetTracker(ctx, TrackerQuery{})
	if err != nil || len(v.Jobs) == 0 || len(v.Counts) != len(TrackerStatuses) {
		t.Fatalf("tracker = %+v, %v", v, err)
	}
	if _, err := s.GetTracker(ctx, TrackerQuery{Status: StatusFound}); err == nil {
		t.Error("found was accepted as a tracker status")
	}
	if _, err := s.GetTracker(ctx, TrackerQuery{Sort: "salary"}); err == nil {
		t.Error("an unknown sort was accepted")
	}
	id := v.Jobs[0].PostingID
	d, err := s.SetJobStatus(ctx, id, StatusOffer)
	if err != nil || d.Job.Status != StatusOffer || d.History[len(d.History)-1].Status != StatusOffer {
		t.Fatalf("set status = %+v, %v", d, err)
	}
	if _, err := s.SetJobStatus(ctx, id, StatusFound); err == nil {
		t.Error("a job was moved to found")
	}
	if d, err := s.DismissNoResponse(ctx, id); err != nil || d.Job.SuggestNoResponse {
		t.Errorf("dismiss = %+v, %v", d.Job, err)
	}
	if _, err := s.GetTrackedJob(ctx, id); err != nil {
		t.Error(err)
	}
	if err := s.RemoveFromTracker(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTrackedJob(ctx, id); err == nil {
		t.Error("a removed job is still tracked")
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
