package services

import (
	"context"
	"strings"
	"testing"
)

func newRouterStub(t *testing.T) *RouterService {
	t.Helper()
	return NewRouterService(nil, &memSecrets{m: map[string]string{}}, func(string, any) {})
}

func TestRouterSlots(t *testing.T) {
	ctx := context.Background()
	s := newRouterStub(t)
	v, err := s.GetRouter(ctx)
	if err != nil || len(v.Slots) == 0 || v.ActiveSlotID == nil || v.PassMark <= 0 {
		t.Fatalf("GetRouter = %+v, %v", v, err)
	}

	added, err := s.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1/", Model: " llama3.2:3b ", APIKey: ""})
	if err != nil {
		t.Fatal(err)
	}
	if added.BaseURL != "http://localhost:11434/v1" || added.Model != "llama3.2:3b" || !added.Local || added.HasKey ||
		added.Check.State != CheckRunning || added.Rank != len(v.Slots)+1 {
		t.Errorf("AddSlot = %+v", added)
	}

	for _, bad := range []SlotInput{
		{Adapter: SlotAdapterOpenAI, BaseURL: "http://192.168.1.9:11434/v1", Model: "m"},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: " "},
		{Adapter: SlotAdapterAnthropic, Model: "claude-haiku-5-5"},
		{Adapter: "gemini", Model: "m"},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: strings.Repeat("m", 201)},
	} {
		if _, err := s.AddSlot(ctx, bad); err == nil {
			t.Errorf("AddSlot(%+v) accepted", bad)
		}
	}

	upd, err := s.UpdateSlot(ctx, 2, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-sonnet-5-5"})
	if err != nil || !upd.HasKey || upd.Model != "claude-sonnet-5-5" || upd.Rank != 2 {
		t.Errorf("UpdateSlot keeping the key = %+v, %v", upd, err)
	}
	if _, err := s.UpdateSlot(ctx, 99, SlotInput{Adapter: SlotAdapterAnthropic, Model: "m", APIKey: "k"}); err == nil {
		t.Error("UpdateSlot on a missing slot succeeded")
	}

	checked, err := s.CheckSlot(ctx, 1)
	if err != nil || checked.Check.State != CheckRunning || checked.Status != SlotNotChecked {
		t.Errorf("CheckSlot = %+v, %v", checked, err)
	}

	v, _ = s.GetRouter(ctx)
	ids := []int64{}
	for i := len(v.Slots) - 1; i >= 0; i-- {
		ids = append(ids, v.Slots[i].ID)
	}
	r, err := s.ReorderSlots(ctx, ids)
	if err != nil || r.Slots[0].ID != ids[0] || r.Slots[0].Rank != 1 {
		t.Errorf("ReorderSlots = %+v, %v", r.Slots, err)
	}
	if _, err := s.ReorderSlots(ctx, ids[1:]); err == nil {
		t.Error("ReorderSlots with a slot missing succeeded")
	}
	if _, err := s.ReorderSlots(ctx, append(ids[1:], ids[1])); err == nil {
		t.Error("ReorderSlots with a slot twice succeeded")
	}

	if err := s.RemoveSlot(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	v, _ = s.GetRouter(ctx)
	for i, sl := range v.Slots {
		if sl.ID == added.ID || sl.Rank != i+1 {
			t.Errorf("after RemoveSlot: %+v", v.Slots)
		}
	}
	if err := s.RemoveSlot(ctx, added.ID); err == nil {
		t.Error("removing a slot twice succeeded")
	}
}
