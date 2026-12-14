package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// Deliberately return unfiltered staff and duplicate slots to verify that
// the planner checks scope locally, even with an imprecise provider.
type planCatalog struct {
	pilotFixture
	queries []BookingSlotQuery
	fail    bool
}

func (b *planCatalog) SearchAvailableSlots(_ context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	b.queries = append(b.queries, q)
	if b.fail {
		return nil, errors.New("test provider failure")
	}
	var slots []BookingSlot
	day, _ := time.Parse(time.DateOnly, q.Date)
	for _, h := range []int{9, 12, 14, 15, 15} {
		for _, master := range []int64{1, 2} {
			start := day.Add(time.Duration(h) * time.Hour)
			slots = append(slots, BookingSlot{q.BranchID, q.ServiceID, master, start, start.Add(time.Hour)})
		}
	}
	return slots, nil
}

func planFixture() (pilotFlexibleInput, []pilotFlexibleBranch, *planCatalog, *pilotTurn) {
	catalog := &planCatalog{}
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	turn := &pilotTurn{}
	tr := &pilotTrace{turn: turn, debug: true}
	f := pilotFlexibleInput{Context: context.WithValue(context.Background(), pilotTraceContextKey{}, tr), Now: now, Booking: catalog}
	f.Event = func(component, result, reason string, _ time.Time) *pilotEvent {
		turn.Events = append(turn.Events, pilotEvent{Component: component, Result: result, Reason: reason})
		return tr.outcome()
	}
	var branches []pilotFlexibleBranch
	for _, id := range []int64{1, 2} {
		branches = append(branches, pilotFlexibleBranch{Branch: BookingBranch{ID: id}, Service: BookingService{ID: 1}, Masters: []BookingMaster{{ID: 1}, {ID: 2}}, Today: now})
	}
	return f, branches, catalog, turn
}

func planPolicy(t *testing.T, strategy string, limit int) {
	t.Helper()
	prev := activeSpecBundle
	changed := *prev
	changed.searchPolicy.Strategy = strategy
	changed.searchPolicy.MaxRequests = limit
	changed.maxOfferOptions = 3
	activeSpecBundle = &changed
	t.Cleanup(func() { activeSpecBundle = prev })
}

func TestPlanPreservesLinkedConstraints(t *testing.T) {
	planPolicy(t, "balanced", 10)
	f, c, b, turn := planFixture()
	s := pilotState{Alternatives: []BookingAlternative{
		{BranchIDs: []int64{1}, DateRanges: []BookingDateRange{{"2026-12-15", "2026-12-17"}}, ExcludedDates: []string{"2026-12-16"}, TimeWindows: []BookingTimeWindow{{From: "14:00", FromExclusive: true}}, MasterIDs: []int64{2}},
		{BranchIDs: []int64{2}, DateRanges: []BookingDateRange{{"2026-12-21", "2026-12-21"}}, TimeWindows: []BookingTimeWindow{{To: "12:00", ToExclusive: true}}, ExcludedMasterIDs: []int64{2}},
	}}
	slots, err := f.searchAlternatives(c, s, nil)
	if err != nil || len(slots) != 3 || len(b.queries) != 3 {
		t.Fatalf("slots=%v reads=%v err=%v", slots, b.queries, err)
	}
	for i, want := range []string{"15 15:00", "17 15:00", "21 09:00"} {
		slot := slots[i]
		if slot.StartAt.Format("02 15:04") != want || i < 2 && (slot.BranchID != 1 || slot.MasterID != 2) || i == 2 && (slot.BranchID != 2 || slot.MasterID != 1) {
			t.Fatalf("wrong scope %+v", slot)
		}
	}
	if len(turn.Payloads) != 5 || !strings.Contains(turn.Payloads[0].Output, "2026-12-17") || strings.Contains(turn.Payloads[0].Output, "2026-12-16") {
		t.Fatal("plan not in debug")
	}
	selected := slots[2]
	b.queries = nil
	found, err := f.searchAlternatives(c, s, &selected)
	if err != nil || len(found) != 1 || !samePilotSlot(found[0], selected) || len(b.queries) != 1 || b.queries[0].MasterID != 1 {
		t.Fatalf("wrong recheck %v %v %v", found, err, b.queries)
	}
	selected.BranchID = 1
	found, err = f.searchAlternatives(c, s, &selected)
	if err != nil || len(found) > 0 || len(b.queries) != 1 {
		t.Fatal("expanded recheck scope")
	}
}

func TestPlanSharesReadButNotConstraints(t *testing.T) {
	planPolicy(t, "best_match", 1)
	f, c, b, _ := planFixture()
	s := pilotState{Date: "2026-12-15", Alternatives: []BookingAlternative{
		{BranchIDs: []int64{1}, TimeWindows: []BookingTimeWindow{{From: "09:00", To: "09:00"}}, MasterIDs: []int64{1}},
		{BranchIDs: []int64{1}, TimeWindows: []BookingTimeWindow{{From: "15:00"}}, MasterIDs: []int64{2}, PreferredMasterIDs: []int64{2}},
	}}
	slots, err := f.searchAlternatives(c, s, nil)
	if err != nil || len(b.queries) != 1 || len(slots) != 2 || slots[0].MasterID != 2 || slots[0].StartAt.Hour() != 15 || slots[1].MasterID != 1 || slots[1].StartAt.Hour() != 9 {
		t.Fatalf("wrong ranking, duplicate or mixed constraints: %+v %v", slots, err)
	}
}

func TestPlanReadBudgetAndValidation(t *testing.T) {
	planPolicy(t, "balanced", 2)
	f, c, b, turn := planFixture()
	s := pilotState{bookingPreferences: bookingPreferences{PreferredTime: "14:00"}, Alternatives: []BookingAlternative{
		{ExcludedBranchIDs: []int64{1}, DateRanges: []BookingDateRange{{"2026-12-15", "2026-12-15"}, {"2026-12-17", "2026-12-17"}, {"2026-12-20", "2026-12-20"}}},
	}}
	if _, err := f.searchAlternatives(c, s, nil); !errors.Is(err, errSearchLimit) || len(b.queries) > 0 {
		t.Fatal("budget must prevent a partial offer")
	}
	activeSpecBundle.searchPolicy.Strategy = "first_available"
	slots, err := f.searchAlternatives(c, s, nil)
	if err != nil || len(b.queries) != 1 || len(slots) != 2 || slots[0].BranchID != 2 || slots[0].StartAt.Hour() != 14 || slots[0].StartAt.Day() != 15 {
		t.Fatalf("first available %v %v", slots, err)
	}
	s.Alternatives[0].ExcludedMasterIDs = []int64{99}
	if _, err := f.searchAlternatives(c, s, nil); !errors.Is(err, errSearchMaster) || len(b.queries) != 1 {
		t.Fatal("unresolved exclusion was ignored")
	}
	s.Alternatives[0].ExcludedMasterIDs = nil
	b.fail = true
	if _, err := f.searchAlternatives(c, s, nil); err == nil || !slices.ContainsFunc(turn.Events, func(e pilotEvent) bool { return e.Reason == "slot_query_failed" && e.Result == "error" }) {
		t.Fatal("provider failure must be logged")
	}
}
