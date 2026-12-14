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

func TestOpenSlotRanking(t *testing.T) {
	a := BookingSlot{BranchID: 1, MasterID: 1, StartAt: time.Now()}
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
