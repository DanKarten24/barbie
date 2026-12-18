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
	onBoundary bool
}

func (c *rangeCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.dates = append(c.dates, q.Date)
	if q.Date == c.fail {
		return nil, bookingError(BookingUnavailable)
	}
	if !(c.onBoundary && q.Date=="2026-12-20") && q.Date != "2026-12-19" && (c.onlyEarly || q.Date != "2026-12-23" && q.Date != "2026-12-25") {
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

type groupedCatalog struct {
	botFixture
	one   bool
	reads int
}

func (c *groupedCatalog) branchStaff(ctx context.Context, b BookingBranch) ([]BookingMaster, error) {
	return c.GetMasters(ctx, b.ID, 1)
}

type groupedModel struct{ scriptedBotModel }

func (m groupedModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botTimingInstruction {
		return botDecision{MasterID: 1, Time: m.decision.Time}, botUsage{}, nil
	}
	return m.scriptedBotModel.Extract(ctx, instruction, in)
}

func (c *groupedCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.reads++
	slots, err := c.botFixture.SearchAvailableSlots(ctx, q)
	if err != nil {
		return nil, err
	}
	for i, hour := range []int{9, 13} {
		day := slots[i].StartAt
		slots[i].StartAt = time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
		slots[i].EndAt = slots[i].StartAt.Add(time.Hour)
	}
	if c.one {
		slots = slots[:1]
	}
	return slots, nil
}

func TestGroupedTimePrompt(t *testing.T) {
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, slotOfferSpecPath, "Время {times}", "bot_prompts", "range_choose_time")
	prompts, err := loadBotPrompts(sources)
	if err != nil || prompts["range_choose_time"] != "Время {times}" {
		t.Fatal("changed time prompt ignored", err)
	}
	setSpecTestValue(t, sources, slotOfferSpecPath, "Время", "bot_prompts", "range_choose_time")
	if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), "range_choose_time") {
		t.Fatal("missing times accepted", err)
	}
}

func TestGroupedOfferConsent(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	c := &groupedCatalog{}
	run := func(prev botState, d botDecision, msg string) botTurn {
		d.Intent = "intent_booking_create"
		return botRun(context.Background(), c, groupedModel{scriptedBotModel{decision: d}}, prev, msg, botID(), now, false)
	}
	request := botDecision{BranchID: 1, ServiceID: 1, RequestedService: "маникюр", RequestedMaster: "Анна", Date: "2026-12-22"}
	first := run(botState{}, request, "Маникюр к Анне 22 декабря")
	if !strings.HasSuffix(first.Reply, "09:00, 13:00\nПодойдёт?") || first.State.Selected != nil {
		t.Fatal(first.Reply, first.State.Step, first.Events)
	}
	for _, yes := range []string{"да", "+"} {
		next := run(first.State, botDecision{}, yes)
		if !strings.Contains(next.Reply, "09:00, 13:00") || next.State.Selected != nil || next.State.ConfirmedOfferID != "" || c.reads != 1 {
			t.Fatal(next.Reply, c.reads)
		}
	}
	pick := run(first.State, botDecision{ServiceID: 1, Time: "13:00"}, "в 13")
	if pick.State.Selected == nil || pick.State.Selected.StartAt.Hour() != 13 || pick.State.Step != "confirmation" {
		t.Fatal(pick.Reply)
	}
	c.one = true
	one := run(botState{}, request, "Маникюр к Анне 22 декабря")
	if one.State.Step != "confirmation" || one.State.Selected == nil || !strings.HasSuffix(one.Reply, "Подойдёт?") {
		t.Fatal(one.Reply)
	}
	c.reads = 0
	yes := run(one.State, botDecision{}, "да")
	if yes.State.ConfirmedOfferID == "" || c.reads != 1 {
		t.Fatal(yes.Reply, c.reads)
	}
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
	if !strings.Contains(first.Reply, "Гоголя, 33 · Маникюр + укрепление гелем — Топ-мастер · Алиса О.") || !strings.HasSuffix(first.Reply, botPrompt("flexible_offer_question")) {
		t.Fatal(first.Reply)
	}
	if strings.Count(first.Reply, "Алиса О") != 1 || strings.Count(first.Reply, "2390") != 1 {
		t.Fatal(first.Reply)
	}
	for _, part := range []string{"Алиса О", "С 20 декабря по 22 декабря", "23 декабря", "25 декабря", "19 декабря", "2390", "09:00", "16:00", "раньше"} {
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
		if len(turn.State.Options) != 4 || slices.Contains(c.dates, "2026-12-19") || slices.Contains(c.dates,"2026-12-20") {
			t.Fatal(text, c.dates, turn.Reply)
		}
	}
	c.onBoundary=true
	if boundary:=run(msg); !strings.Contains(boundary.Reply,"• 20 декабря") || slices.Contains(c.dates,"2026-12-19") || !strings.Contains(boundary.Reply,"С 21 декабря") {t.Fatal(boundary.Reply,c.dates)}
	c.onBoundary=false
	c.fail="2026-12-20"
	if unavailable:=run(msg); strings.Contains(unavailable.Reply,"20 декабря") {t.Fatal(unavailable.Reply)}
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
	setSpecTestValue(t, src, slotOfferSpecPath, false, "runtime_contract", "open_range", "check_named_day")
	b, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	got := b.openRange.earlier("после 20-го", botState{DateFrom: "2026-12-21"}, time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC))
	if !slices.Equal(got, []string{"2026-12-19", "2026-12-18"}) {
		t.Fatal(got)
	}
	for key, value := range map[string]any{"check_named_day":nil,"days": 0, "times_per_day": 0, "earlier_percent": 101, "earlier_max_days": 0, "after_day": "x", "strict": "("} {
		bad := maps.Clone(src)
		setSpecTestValue(t, bad, slotOfferSpecPath, value, "runtime_contract", "open_range", key)
		if _, err := compileSpecBundle(specBundle{Sources: bad}); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}

func TestOfferNamesMatchSlots(t *testing.T) {
	day := time.Date(2026,12,23,9,0,0,0,time.UTC)
	c := botFlexibleBranch{
		Branch: BookingBranch{ID:1, Name:"Арбат"},
		Service: BookingService{ID:2,Name:"Маникюр"},
		Masters: []BookingMaster{{ID:1,Name:"Анна"},{ID:2,Name:"Ирина"},{ID:3,Name:"Мария"}},
	}
	s := botState{DateFrom:"2026-12-21",Options:[]BookingSlot{
		{BranchID:1,ServiceID:2,MasterID:1,StartAt:day},
		{BranchID:1,ServiceID:2,MasterID:2,StartAt:day.Add(time.Hour)},
	}}
	got := (verifiedOffer{scope:c}).render(&s,nil)
	for _,part:=range []string{"Арбат · Маникюр · Анна, Ирина","09:00 · Анна","10:00 · Ирина"} {
		if !strings.Contains(got,part) || strings.Contains(got,"Мария") { t.Fatal(got) }
	}
	menu:=proposalMenu{{1,2}:c.Service}
	got=menu.reply(&s,[]BookingBranch{c.Branch},map[proposalKey][]BookingMaster{{1,2}:c.Masters})
	for _,part:=range []string{"Арбат · Маникюр · Анна\n23 декабря в 09:00","Арбат · Маникюр · Ирина\n23 декабря в 10:00"} {
		if !strings.Contains(got,part) {t.Fatal(got)}
	}
	src:=maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t,src,slotOfferSpecPath,"{scope}","bot_prompts","range_master")
	if _,err:=loadBotPrompts(src); err==nil || !strings.Contains(err.Error(),"range_master") {t.Fatal(err)}
}
