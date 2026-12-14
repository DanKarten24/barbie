package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

type openSlotCatalog struct {
	pilotFixture
	onePerDay bool
}

func (c openSlotCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Barbie Studio на Гоголя 33", TimeZone: "Europe/Moscow"}}, nil
}

func (c openSlotCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := c.pilotFixture.SearchAvailableSlots(ctx, q)
	if c.onePerDay && len(slots) > 1 {
		slots = slots[:1]
	}
	return slots, err
}

func TestOpenSlotChoice(t *testing.T) {
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	for _, sparse := range []bool{false, true} {
		catalog := openSlotCatalog{onePerDay: sparse}
		model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchIDs: []int64{1}, ServiceID: 1, DateNeedsClarification: true}}
		offer := pilotRun(context.Background(), catalog, model, pilotState{}, "Скажите пожалуйста какие мастера у вас есть и их свободные окошки", pilotID(), now, true)
		if len(offer.State.Options) != 2 || strings.Contains(offer.Reply, "Barbie") || !strings.Contains(offer.Reply, "Гоголя 33 · 15 декабря · 18:30") || strings.Contains(offer.Reply, "16 декабря") != sparse {
			t.Fatalf("sparse=%v reply=%q step=%s options=%v", sparse, offer.Reply, offer.State.Step, offer.State.Options)
		}
	}
}

func TestOfferTimeSpread(t *testing.T) {
	zone := time.FixedZone("local", 5*3600)
	slot := func(hour, minute int, master int64) BookingSlot {
		return BookingSlot{BranchID: 1, MasterID: master, StartAt: time.Date(2026, 12, 15, hour, minute, 0, 0, zone)}
	}
	first, close := slot(9, 0, 1), slot(9, 20, 2)
	noon, afternoon, evening := slot(12, 0, 2), slot(14, 0, 1), slot(18, 30, 2)
	for _, tc := range []struct {
		name  string
		slots []BookingSlot
		want  BookingSlot
	}{
		{"afternoon", []BookingSlot{close, afternoon, first, noon}, afternoon},
		{"evening", []BookingSlot{first, close, evening}, evening},
		{"morning only", []BookingSlot{first, close, noon}, noon},
		{"only nearby", []BookingSlot{first, close}, close},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := selectFlexibleOfferSlots(tc.slots, 2, activeSpecBundle.flexibleRanking)
			if len(got) != 2 || !samePilotSlot(got[0], first) || !samePilotSlot(got[1], tc.want) {
				t.Fatal(got)
			}
			var matches []alternativeMatch
			for _, s := range tc.slots {
				matches = append(matches, alternativeMatch{Slot: s, Variant: 1})
			}
			got = rankAlternativeMatches(matches, "balanced", 2)
			if len(got) != 2 || !samePilotSlot(got[0], first) || !samePilotSlot(got[1], tc.want) {
				t.Fatal(got)
			}
		})
	}
	preferred := []alternativeMatch{{Slot: first, Score: 1}, {Slot: close, Score: 1}, {Slot: afternoon}}
	if got := rankAlternativeMatches(preferred, "balanced", 2); len(got) != 2 || !samePilotSlot(got[1], close) {
		t.Fatal("lost preferred master", got)
	}
}

func TestOfferTimeSpreadYAML(t *testing.T) {
	sources := make(map[string]string)
	for path, document := range activeSpecBundle.Sources {
		sources[path] = document
	}
	original := sources[slotOfferSpecPath]
	sources[slotOfferSpecPath] = strings.Replace(original, "afternoon_hour: 13", "afternoon_hour: 12", 1)
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil || bundle.timeSpread.AfternoonHour != 12 || bundle.timeSpread.PreferredGapMinutes != 180 {
		t.Fatalf("time spread config: %v", err)
	}
	sources[slotOfferSpecPath] = strings.Replace(original, "afternoon_hour: 13", "afternoon_hour: 19", 1)
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil {
		t.Fatal("accepted reversed periods")
	}
}

func TestOpenSlotRanking(t *testing.T) {
	a := BookingSlot{BranchID: 1, MasterID: 1, StartAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	b, c := a, a
	b.StartAt = a.StartAt.Add(time.Hour)
	c.StartAt, c.MasterID = a.StartAt.Add(2*time.Hour), 2
	for _, tc := range []struct {
		input []BookingSlot
		want  []BookingSlot
	}{
		{[]BookingSlot{a, a}, []BookingSlot{a}},
		{[]BookingSlot{b, a}, []BookingSlot{a, b}},
		{[]BookingSlot{a, b, c}, []BookingSlot{a, c}},
	} {
		got := diverseSlots(tc.input, 2)
		if len(got) != len(tc.want) {
			t.Fatal(got)
		}
		for i := range got {
			if !samePilotSlot(got[i], tc.want[i]) {
				t.Fatal(got)
			}
		}
	}
}

func TestOpenSlotDateConstraints(t *testing.T) {
	for _, msg := range []string{"На 20 декабря есть окна?", "Есть окошки в сб?", "Хочу записаться", "Свободные окна на выходных?"} {
		d := pilotDecision{}
		normalizeAvailability(pilotModelInput{Message: msg}, &d)
		if d.Nearest {
			t.Fatal(msg)
		}
	}
	d := pilotDecision{Nearest: true, Date: "2026-12-20"}
	normalizeAvailability(pilotModelInput{Message: "окна на 20 декабря"}, &d)
	if d.Nearest || d.Date != "2026-12-20" {
		t.Fatal(d)
	}
}
