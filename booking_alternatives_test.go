package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type alternativeFixtureModel struct {
	scriptedPilotModel
	branch pilotDecision
}

func (m alternativeFixtureModel) Extract(_ context.Context, instruction string, in pilotModelInput) (pilotDecision, pilotUsage, error) {
	switch instruction {
	case pilotBranchInstruction:
		return m.branch, pilotUsage{}, nil
	case pilotServiceInstruction:
		return pilotDecision{ServiceID: 1}, pilotUsage{}, nil
	default:
		return pilotDecision{}, pilotUsage{}, nil
	}
}

func TestBookingAlternativesEndToEnd(t *testing.T) {
	b := &planCatalog{}
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	day := func(n string) BookingDateRange { return BookingDateRange{"2026-12-" + n, "2026-12-" + n} }
	run := func(s pilotState, d pilotDecision) pilotTurn {
		m := alternativeFixtureModel{scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create"}}, d}
		return pilotRun(context.Background(), b, m, s, "проверка", pilotID(), now, true)
	}
	first := run(pilotState{}, pilotDecision{RequestedService: "маникюр", Alternatives: []BookingAlternative{
		{BranchIDs: []int64{1}, DateRanges: []BookingDateRange{day("15"), day("17")}, TimeWindows: []BookingTimeWindow{{From: "14:00", FromExclusive: true}}, MasterNames: []string{"Анна"}},
		{BranchIDs: []int64{2}, DateRanges: []BookingDateRange{day("21")}, TimeWindows: []BookingTimeWindow{{To: "12:00", ToExclusive: true}}},
	}})
	if len(b.queries) != 3 || len(first.State.Options) < 2 || first.State.Handoff != nil {
		t.Fatalf("plan %+v state %+v", b.queries, first.State)
	}
	for _, q := range b.queries {
		if !(q.BranchID == 1 && (q.Date == day("15").From || q.Date == day("17").From) || q.BranchID == 2 && q.Date == day("21").From) {
			t.Fatal(q)
		}
	}
	for _, s := range first.State.Options {
		if s.BranchID == 1 && s.StartAt.Hour() != 15 || s.BranchID == 2 && s.StartAt.Hour() != 9 {
			t.Fatal(s)
		}
	}
	if !slices.ContainsFunc(first.DebugRows(), func(r pilotDebugRow) bool {
		return r.Outcome.Reason == "alternative_plan_ready" && strings.Contains(r.Outcome.Payload.Output, "2026-12-17")
	}) {
		t.Fatal("plan absent from Debug")
	}
	b.queries = nil
	next := run(first.State, pilotDecision{Time: "09:00"})
	if len(first.State.Options) >= 3 && (len(b.queries) != 1 || next.State.Selected == nil || next.State.Selected.BranchID != 2 || len(next.State.Alternatives) > 0) {
		t.Fatalf("wrong recheck %+v %+v", b.queries, next.State)
	}
	b.queries = nil
	picked := run(first.State, pilotDecision{Date: "2026-12-17", Time: "15:00"})
	if len(b.queries) != 1 || b.queries[0].Date != "2026-12-17" || picked.State.Selected == nil || picked.State.Master.ID != 1 {
		t.Fatalf("lost selected day or staff: %+v %+v", b.queries, picked.State)
	}
	b.queries = nil
	changed := run(first.State, pilotDecision{After: "13:00", AfterExclusive: true})
	if len(b.queries) != 3 || len(changed.State.Alternatives) != 2 || len(first.State.Alternatives[0].TimeWindows) != 1 {
		t.Fatal("lost constraints or changed prior state")
	}
	for _, s := range changed.State.Options {
		if s.StartAt.Hour() <= 13 {
			t.Fatal("ignored correction")
		}
	}
	b.queries = nil
	many := run(pilotState{}, pilotDecision{Participants: []BookingParticipant{{Services: []string{"стрижка", "маникюр"}, Match: "all"}}})
	if many.State.Handoff == nil || len(b.queries) != 0 {
		t.Fatal("unsupported group must not become one service")
	}
}

func TestBookingScalarReplacesDates(t *testing.T) {
	s := pilotState{Alternatives: []BookingAlternative{{DateRanges: []BookingDateRange{{"2026-12-15", "2026-12-15"}, {"2026-12-21", "2026-12-21"}}}}}
	if err := updateAlternatives(&s, &pilotDecision{Date: "2026-12-25"}, nil); err != nil || len(s.Alternatives) != 0 {
		t.Fatal(err, s)
	}
}

type eveningCatalog struct{ planCatalog }

func (b *eveningCatalog) SearchAvailableSlots(_ context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	b.queries = append(b.queries, q)
	day, _ := time.Parse(time.DateOnly, q.Date)
	var slots []BookingSlot
	for _, hour := range []int{9, 18, 19} {
		start := day.Add(time.Duration(hour) * time.Hour)
		slots = append(slots, BookingSlot{q.BranchID, q.ServiceID, 1, start, start.Add(time.Hour)})
	}
	return slots, nil
}

func TestNamedDayAndOtherEvenings(t *testing.T) {
	f, branches, _, _ := planFixture()
	catalog := &eveningCatalog{}
	f.Booking = catalog
	const named = "2026-12-20"
	input := []BookingAlternative{
		{DateRanges: []BookingDateRange{{named, named}}},
		{DateRanges: []BookingDateRange{{"2026-12-14", ""}}, ExcludedDates: []string{named},
			TimeWindows: []BookingTimeWindow{{From: "18:00", FromExclusive: true}}},
	}
	alts, err := prepareBookingAlternatives(input, nil)
	if err != nil || len(alts) != 2 || alts[1].DateRanges[0].To != named || input[1].DateRanges[0].To != "" {
		t.Fatalf("unexpected normalized alternatives: %+v %v", alts, err)
	}
	slots, err := f.searchAlternatives(branches[:1], pilotState{Alternatives: alts}, nil)
	if err != nil || len(catalog.queries) != 7 || catalog.queries[0].Date != named || len(slots) < 2 {
		t.Fatalf("queries=%v slots=%v err=%v", catalog.queries, slots, err)
	}
	if slots[0].StartAt.Format("02 15:04") != "20 09:00" || slots[1].StartAt.Hour() != 19 {
		t.Fatalf("named day or exclusive evening lost: %+v", slots)
	}
	input[1].DateRanges[0].From = "2026-02-30"
	alts, err = prepareBookingAlternatives(input, nil)
	if err == nil || len(alts) != 1 || alts[0].DateRanges[0].From != named {
		t.Fatal("invalid fallback must not erase the named day")
	}
}
