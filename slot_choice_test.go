package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

type openSlotCatalog struct {
	botFixture
	onePerDay bool
}

func (c openSlotCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Barbie Studio на Гоголя 33", TimeZone: "Europe/Moscow"}}, nil
}

func (c openSlotCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := c.botFixture.SearchAvailableSlots(ctx, q)
	if c.onePerDay && len(slots) > 1 {
		slots = slots[:1]
	}
	return slots, err
}

// Exercise the multi-option workflow with fixtures whose times are 30 minutes apart.
func useSeparateSlotOffers(t *testing.T) {
	t.Helper()
	original := activeSpecBundle
	copy := *original
	copy.timeSpread.SingleOfferSpanMinutes = 15
	activeSpecBundle = &copy
	t.Cleanup(func() { activeSpecBundle = original })
}

func TestCompactSlotWindow(t *testing.T) {
	p := activeSpecBundle.timeSpread
	a := BookingSlot{BranchID: 1, MasterID: 1, ServiceID: 1, StartAt: time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)}
	b := a
	b.StartAt = a.StartAt.Add(2*time.Hour)
	if !p.compactOffer([]BookingSlot{a,b}) { t.Fatal("two hours inclusive") }
	b.StartAt = b.StartAt.Add(time.Minute)
	if p.compactOffer([]BookingSlot{a,b}) { t.Fatal("lost late time") }
	b.StartAt, b.MasterID = a.StartAt.Add(20*time.Minute), 2
	if p.compactOffer([]BookingSlot{a,b}) { t.Fatal("lost second specialist") }
	b.MasterID = 1
	late := a
	late.StartAt = a.StartAt.Add(3*time.Hour)
	if got := p.spreadOptions([]BookingSlot{a,b}, []BookingSlot{a,b,late}); !got[1].StartAt.Equal(late.StartAt) {
		t.Fatal("later start lost behind display limit",got)
	}
	sources := make(map[string]string)
	for k,v := range activeSpecBundle.Sources { sources[k] = v }
	for _, span := range []int{15,0,1440} {
		setSpecTestValue(t,sources,slotOfferSpecPath,span,"runtime_contract","bot_time_spread","single_offer_span_minutes")
		bundle,err := compileSpecBundle(specBundle{Sources:sources})
		if span == 15 {
			if err != nil || bundle.timeSpread.compactOffer([]BookingSlot{a,b}) { t.Fatal(err) }
		} else if err == nil || !strings.Contains(err.Error(),"single_offer_span_minutes") { t.Fatal(span,err) }
	}
}

func TestOpenSlotChoice(t *testing.T) {
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	for _, sparse := range []bool{false, true} {
		catalog := openSlotCatalog{onePerDay: sparse}
		model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{1}, ServiceID: 1, DateNeedsClarification: true}}
		offer := botRun(context.Background(), catalog, model, botState{}, "Скажите пожалуйста какие мастера у вас есть и их свободные окошки", botID(), now, true)
		if !sparse {
			if len(offer.State.Options) != 1 || offer.State.Selected == nil || !strings.Contains(offer.Reply, "18:30") { t.Fatal(offer.Reply) }
			continue
		}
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
		{"different master and time", []BookingSlot{first, afternoon, slot(15, 0, 2)}, slot(15, 0, 2)},
		{"single master", []BookingSlot{first, slot(10, 0, 1), afternoon}, afternoon},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := selectFlexibleOfferSlots(tc.slots, 2, activeSpecBundle.flexibleRanking)
			if len(got) != 2 || !sameBotSlot(got[0], first) || !sameBotSlot(got[1], tc.want) {
				t.Fatal(got)
			}
			var matches []alternativeMatch
			for _, s := range tc.slots {
				matches = append(matches, alternativeMatch{Slot: s, Variant: 1})
			}
			got = rankAlternativeMatches(matches, "balanced", 2)
			if len(got) != 2 || !sameBotSlot(got[0], first) || !sameBotSlot(got[1], tc.want) {
				t.Fatal(got)
			}
		})
	}
	preferred := []alternativeMatch{{Slot: first, Score: 1}, {Slot: close, Score: 1}, {Slot: afternoon}}
	if got := rankAlternativeMatches(preferred, "balanced", 2); len(got) != 2 || !sameBotSlot(got[1], close) {
		t.Fatal("lost preferred master", got)
	}
}

type variedMasterCatalog struct{ openSlotCatalog }

func (variedMasterCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна"}, {ID: 2, Name: "Татьяна"}}, nil
}

func (variedMasterCatalog) SearchAvailableSlots(_ context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	day, err := time.Parse(time.DateOnly, q.Date)
	if err != nil {
		return nil, err
	}
	var slots []BookingSlot
	for _, option := range []struct{ hour, master int }{{9, 1}, {9, 2}, {14, 1}} {
		start := day.Add(time.Duration(option.hour) * time.Hour)
		slots = append(slots, BookingSlot{BranchID: 1, ServiceID: 1, MasterID: int64(option.master), StartAt: start, EndAt: start.Add(time.Hour)})
	}
	return slots, nil
}

type variedMasterModel struct {
	scriptedBotModel
	master int64
}

func (m variedMasterModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	d, usage, err := m.scriptedBotModel.Extract(ctx, instruction, in)
	if instruction == botTimingInstruction {
		d.MasterID = m.master
	}
	return d, usage, err
}

func TestOfferMasterChoice(t *testing.T) {
	catalog := variedMasterCatalog{}
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	for _, master := range []int64{0, 1} {
		model := variedMasterModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{1}, ServiceID: 1, Date: "2026-12-15"}}, master}
		turn := botRun(ctx, catalog, model, botState{}, "Окна на маникюр 15 декабря", botID(), now, true)
		options := turn.State.Options
		if len(options) != 2 || options[1].MasterID != 1 || options[0].MasterID != 2-master {
			t.Fatalf("master=%d choices=%v reply=%s", master, options, turn.Reply)
		}
		if master == 0 && (!strings.Contains(turn.Reply, "09:00 · Татьяна") || !strings.Contains(turn.Reply, "14:00 · Анна")) {
			t.Fatal(turn.Reply)
		}
	}
	slots, _ := catalog.SearchAvailableSlots(ctx, BookingSlotQuery{Date: "2026-12-15"})
	for _, score := range []int{0, 1} {
		matches := []alternativeMatch{{Slot: slots[0], Score: score}, {Slot: slots[1]}, {Slot: slots[2], Score: score}}
		got := rankAlternativeMatches(matches, "balanced", 2)
		if len(got) != 2 || got[0].MasterID != int64(2-score) || got[1].MasterID != 1 {
			t.Fatalf("unexpected master choice for preference %d: %v", score, got)
		}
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
			if !sameBotSlot(got[i], tc.want[i]) {
				t.Fatal(got)
			}
		}
	}
}

func TestOpenSlotDateConstraints(t *testing.T) {
	for _, msg := range []string{"На 20 декабря есть окна?", "Есть окошки в сб?", "Хочу записаться", "Свободные окна на выходных?"} {
		d := botDecision{}
		normalizeAvailability(botModelInput{Message: msg}, &d)
		if d.Nearest {
			t.Fatal(msg)
		}
	}
	d := botDecision{Nearest: true, Date: "2026-12-20"}
	normalizeAvailability(botModelInput{Message: "окна на 20 декабря"}, &d)
	if d.Nearest || d.Date != "2026-12-20" {
		t.Fatal(d)
	}
}
