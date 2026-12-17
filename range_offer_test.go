package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type rangeCatalog struct {
	namedProfileCatalog
	dates     []string
	fail      string
	onlyEarly bool
}

func (c *rangeCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.dates = append(c.dates, q.Date)
	if q.Date == c.fail {
		return nil, bookingError(BookingUnavailable)
	}
	if q.Date != "2026-12-19" && (c.onlyEarly || q.Date != "2026-12-23" && q.Date != "2026-12-25") {
		return nil, nil
	}
	day, _ := time.Parse(time.DateOnly, q.Date)
	var slots []BookingSlot
	for _, hour := range []int{9, 10, 16} {
		start := day.Add(time.Duration(hour) * time.Hour)
		slots = append(slots, BookingSlot{BranchID: q.BranchID, ServiceID: q.ServiceID, MasterID: 1, StartAt: start, EndAt: start.Add(time.Hour)})
	}
	return slots, nil
}

func TestOpenRangeOffers(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c := &rangeCatalog{}
	cost := 2390.0
	c.menu = []BookingService{{ID: 12, Name: "Маникюр + укрепление гелем — Топ-мастер", PriceMin: &cost, PriceMax: &cost}}
	d := botDecision{RequestedService: "маникюр", RequestedMaster: "Алиса О.", DateFrom: "2026-12-21", BranchIDs: []int64{2}}
	run := func(message string) botTurn {
		c.dates = nil
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), c, model, botState{}, message, botID(), now, false)
	}
	msg := "Есть ли окошки после 20 числа к Алисе О. на маникюр?"
	first := run(msg)
	if strings.Count(first.Reply, "Алиса О") != 1 || strings.Count(first.Reply, "2390") != 1 {
		t.Fatal(first.Reply)
	}
	for _, part := range []string{"Алиса О", "21 декабря", "22 декабря", "23 декабря", "25 декабря", "19 декабря", "2390", "09:00", "16:00", "раньше"} {
		if !strings.Contains(first.Reply, part) {
			t.Fatalf("missing %s: %s dates=%v", part, first.Reply, c.dates)
		}
	}
	if len(first.State.Options) != 6 || strings.Index(first.Reply, "19 декабря") < strings.Index(first.Reply, "25 декабря") || first.State.DateFrom != d.DateFrom {
		t.Fatal(first.Reply)
	}
	follow := func(choice botDecision, msg string) botTurn {
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, choice}
		return botRun(context.Background(), c, model, first.State, msg, botID(), now.Add(time.Minute), false)
	}
	if ambiguous := follow(botDecision{Time: "09:00"}, "давайте в 9"); ambiguous.State.Selected != nil || !strings.Contains(ambiguous.Reply, "23 декабря") || !strings.Contains(ambiguous.Reply, "25 декабря") {
		t.Fatal("duplicate clock", ambiguous.Reply)
	}
	c.dates = nil
	if chosen := follow(botDecision{Date: "2026-12-19", Time: "09:00"}, "19-го в 9"); chosen.State.Selected == nil || chosen.State.Selected.StartAt.Day() != 19 || !slices.Contains(c.dates, "2026-12-19") {
		t.Fatal("earlier recheck", chosen.Reply, c.dates)
	}
	for _, text := range []string{"строго после 20 числа", "после 20-го, раньше не получится", "только после 20 декабря", "с 21 декабря"} {
		turn := run(text)
		if len(turn.State.Options) != 4 || slices.Contains(c.dates, "2026-12-19") {
			t.Fatal(text, c.dates, turn.Reply)
		}
	}
	c.fail = "2026-12-19"
	failed := run(msg)
	if len(failed.State.Options) != 4 || !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Component == "slot-search" && e.Result == "error" && e.Reason != "" }) {
		t.Fatal(failed.Reply)
	}
	c.fail = ""
	c.onlyEarly = true
	early := run(msg)
	if len(early.State.Options) != 2 || !strings.Contains(early.Reply, "раньше") || !strings.Contains(early.Reply, "подходящих окошек") {
		t.Fatal(early.Reply)
	}
}

func TestOpenRangeConfig(t *testing.T) {
	src := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, src, slotOfferSpecPath, 20, "runtime_contract", "open_range", "earlier_percent")
	b, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	got := b.openRange.earlier("после 20-го", botState{DateFrom: "2026-12-21"}, time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC))
	if !slices.Equal(got, []string{"2026-12-19", "2026-12-18"}) {
		t.Fatal(got)
	}
	for key, value := range map[string]any{"days": 0, "times_per_day": 0, "earlier_percent": 101, "earlier_max_days": 0, "after_day": "x", "strict": "("} {
		bad := maps.Clone(src)
		setSpecTestValue(t, bad, slotOfferSpecPath, value, "runtime_contract", "open_range", key)
		if _, err := compileSpecBundle(specBundle{Sources: bad}); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}
