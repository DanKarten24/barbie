package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type alternativeFixtureModel struct {
	scriptedBotModel
	branch botDecision
}

func (m alternativeFixtureModel) Extract(_ context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	switch instruction {
	case botBranchInstruction:
		return m.branch, botUsage{}, nil
	case botServiceInstruction:
		return botDecision{ServiceID: 1}, botUsage{}, nil
	default:
		return botDecision{}, botUsage{}, nil
	}
}

type nearbyCatalog struct {
	planCatalog
	empty bool
}

func (b *nearbyCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := b.planCatalog.SearchAvailableSlots(ctx, q)
	if b.empty {
		return nil, nil
	}
	for i, s := range slots {
		if s.StartAt.Hour() == 12 && s.MasterID == 1 {
			slots[i].StartAt = s.StartAt.Add(30 * time.Minute)
			slots[i].EndAt = s.EndAt.Add(30 * time.Minute)
		}
	}
	return slots, err
}

func TestNearbyTimesStayInScopeAndRequireRecheck(t *testing.T) {
	useSeparateSlotOffers(t)
	b := &nearbyCatalog{}
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	run := func(s botState, d botDecision) botTurn {
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), b, m, s, "В 12ч., в 13ч.", botID(), now, true)
	}
	request := botDecision{RequestedService: "маникюр", Alternatives: []BookingAlternative{{
		BranchIDs: []int64{1}, MasterNames: []string{"Анна"},
		DateRanges:  []BookingDateRange{{"2026-12-22", "2026-12-22"}},
		TimeWindows: []BookingTimeWindow{{From: "12:00", To: "12:00"}, {From: "13:00", To: "13:00"}},
	}}}
	first := run(botState{}, request)
	if !strings.Contains(first.Reply, "22 декабря на 12:00 и 13:00 свободных мест нет") || len(first.State.Options) < 2 {
		t.Fatalf("unexpected offer %q, options %v", first.Reply, first.State.Options)
	}
	for i, clock := range []string{"12:30", "14:00"} {
		s := first.State.Options[i]
		if s.MasterID != 1 || s.BranchID != 1 || s.ServiceID != 1 || s.StartAt.Format("2006-01-02 15:04") != "2026-12-22 "+clock || !strings.Contains(first.Reply, clock) {
			t.Fatalf("wrong alternative %v %q", s, first.Reply)
		}
	}
	b.queries = nil
	pick := run(first.State, botDecision{Time: "12:30"})
	if len(b.queries) != 1 || pick.State.Selected == nil || !sameBotSlot(*pick.State.Selected, first.State.Options[0]) {
		t.Fatalf("selection %q, queries %v", pick.Reply, b.queries)
	}
	b.empty = true
	if stale := run(first.State, botDecision{Time: "12:30"}); stale.State.Selected != nil || stale.Reply == "" {
		t.Fatal("stale choice must not be accepted")
	}
	if empty := run(botState{}, request); !strings.Contains(empty.Reply, "12:00 и 13:00") || len(empty.State.Options) != 0 || empty.DraftFailed {
		t.Fatalf("empty search %q", empty.Reply)
	}
	b.empty = false
	request.Alternatives[0].TimeWindows = []BookingTimeWindow{{From: "14:00", To: "14:00"}}
	if exact := run(botState{}, request); len(exact.State.Options) != 1 || strings.Contains(exact.Reply, "мест нет") {
		t.Fatalf("exact match %q", exact.Reply)
	}
	request.Alternatives[0].TimeWindows = []BookingTimeWindow{{From: "10:00", To: "11:00"}}
	if bounded := run(botState{}, request); len(bounded.State.Options) != 0 || bounded.Reply == "" {
		t.Fatalf("range relaxed %q", bounded.Reply)
	}
}

type conflictingDateModel struct{ alternativeFixtureModel }

func (m conflictingDateModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botTimingInstruction {
		return botDecision{Date: "2026-12-27", Time: "17:00", MasterID: 1}, botUsage{}, nil
	}
	return m.alternativeFixtureModel.Extract(ctx, instruction, in)
}

type oneNearbySlot struct{ botFixture }

func (b oneNearbySlot) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := b.botFixture.SearchAvailableSlots(ctx, q)
	if err != nil {
		return nil, err
	}
	slots[0].StartAt = slots[0].StartAt.Add(-100 * time.Minute)
	slots[0].EndAt = slots[0].StartAt.Add(time.Hour)
	return slots[:1], nil
}

func TestNearbyConflictingDay(t *testing.T) {
	m := conflictingDateModel{alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}},
		botDecision{BranchIDs: []int64{1}, RequestedService: "маникюр", Date: "2026-12-19", Time: "17:00"}}}
	turn := botRun(context.Background(), oneNearbySlot{}, m, botState{}, "Можно 19 числа в 17?", botID(), time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), true)
	if turn.State.Date != "2026-12-19" || len(turn.State.Options) != 1 || !strings.Contains(turn.Reply, "19 декабря на 17:00") ||
		!strings.Contains(turn.Reply, "Для подтверждения записи напишите +") || !strings.Contains(turn.Reply, "16:50") {
		t.Fatalf("%s %+v", turn.Reply, turn.State.Options)
	}
}

func TestNearbySingleTime(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchID: 1, ServiceID: 1, Date: "2026-12-08", Time: "19:10"}}
	turn := botRun(context.Background(), botFixture{}, model, botState{}, "Можно на 19:10?", botID(), now, true)
	if !strings.Contains(turn.Reply, "8 декабря на 19:10 свободных мест нет") || len(turn.State.Options) != 1 || turn.State.Options[0].StartAt.Format("15:04") != "19:00" {
		t.Fatalf("single %q %v", turn.Reply, turn.State.Options)
	}
	model.decision.Time = "19:11"
	far := botRun(context.Background(), botFixture{}, model, botState{}, "Можно на 19:11?", botID(), now, true)
	if len(far.State.Options) != 1 || far.State.Step != "confirmation" || far.State.Selected == nil || !strings.Contains(far.Reply, "19:00") {
		t.Fatal(far.Reply)
	}
}

type closeTimeCatalog struct {
	botFixture
	reads int
	fail  bool
}

func (b *closeTimeCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	b.reads++
	if b.fail {
		return nil, context.DeadlineExceeded
	}
	slots, err := b.botFixture.SearchAvailableSlots(ctx, q)
	if err != nil {
		return nil, err
	}
	slots[1].StartAt = slots[1].StartAt.Add(-10 * time.Minute)
	slots[1].EndAt = slots[1].EndAt.Add(-10 * time.Minute)
	return slots, nil
}

func TestCloseTimeConfirmation(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	b := &closeTimeCatalog{}
	run := func(s botState, d botDecision, message string) botTurn {
		d.Intent = "intent_booking_create"
		return botRun(context.Background(), b, scriptedBotModel{decision: d}, s, message, botID(), now, false)
	}
	offer := run(botState{}, botDecision{BranchID: 1, ServiceID: 1, Date: "2026-12-19", Time: "19:00"}, "В 19")
	if offer.State.Step != "confirmation" || offer.State.Selected == nil || offer.State.Selected.StartAt.Format("15:04") != "18:50" ||
		offer.State.ConfirmedOfferID != "" || !strings.Contains(offer.Reply, "18:50") || strings.Contains(offer.Reply, "18:30") {
		t.Fatal(offer.Reply)
	}
	for _, yes := range []string{" + ", "да", "Подтверждаю", "Да, подтверждаю запись!", "согласна", "согласен", "Подходит"} {
		b.reads = 0
		confirmed := run(offer.State, botDecision{}, yes)
		if confirmed.State.ConfirmedOfferID != offer.State.OfferID || b.reads != 1 {
			t.Fatalf("%s %s %s reads=%d", yes, confirmed.Reply, confirmed.State.Step, b.reads)
		}
	}
	for _, text := range []string{"да, но позже", "не подтверждаю", "+7", "+ перенесите", "нет"} {
		if botPattern("booking_consent").MatchString(text) {
			t.Fatal(text)
		}
	}
	b.fail = true
	failed := run(offer.State, botDecision{}, "+")
	if failed.State.ConfirmedOfferID != "" || !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Result == "error" && e.Reason == "slot_query_failed" }) {
		t.Fatal("failed recheck must be logged")
	}
}

func TestBookingAlternativesEndToEnd(t *testing.T) {
	b := &planCatalog{}
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	day := func(n string) BookingDateRange { return BookingDateRange{"2026-12-" + n, "2026-12-" + n} }
	run := func(s botState, d botDecision) botTurn {
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), b, m, s, "проверка", botID(), now, true)
	}
	first := run(botState{}, botDecision{RequestedService: "маникюр", Alternatives: []BookingAlternative{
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
	if !slices.ContainsFunc(first.DebugRows(), func(r botDebugRow) bool {
		return r.Outcome.Reason == "alternative_plan_ready" && strings.Contains(r.Outcome.Payload.Output, "2026-12-17")
	}) {
		t.Fatal("plan absent from Debug")
	}
	b.queries = nil
	next := run(first.State, botDecision{Time: "09:00"})
	if len(first.State.Options) >= 3 && (len(b.queries) != 1 || next.State.Selected == nil || next.State.Selected.BranchID != 2 || len(next.State.Alternatives) > 0) {
		t.Fatalf("wrong recheck %+v %+v", b.queries, next.State)
	}
	b.queries = nil
	picked := run(first.State, botDecision{Date: "2026-12-17", Time: "15:00"})
	if len(b.queries) != 1 || b.queries[0].Date != "2026-12-17" || picked.State.Selected == nil || picked.State.Master.ID != 1 {
		t.Fatalf("lost selected day or staff: %+v %+v", b.queries, picked.State)
	}
	b.queries = nil
	changed := run(first.State, botDecision{After: "13:00", AfterExclusive: true})
	if len(b.queries) != 3 || len(changed.State.Alternatives) != 2 || len(first.State.Alternatives[0].TimeWindows) != 1 {
		t.Fatal("lost constraints or changed prior state")
	}
	for _, s := range changed.State.Options {
		if s.StartAt.Hour() <= 13 {
			t.Fatal("ignored correction")
		}
	}
	b.queries = nil
	many := run(botState{}, botDecision{Participants: []BookingParticipant{{Services: []string{"стрижка", "маникюр"}, Match: "all"}}})
	if many.State.Handoff == nil || len(b.queries) != 0 {
		t.Fatal("unsupported group must not become one service")
	}
}

func TestBookingScalarReplacesDates(t *testing.T) {
	s := botState{Alternatives: []BookingAlternative{{DateRanges: []BookingDateRange{{"2026-12-15", "2026-12-15"}, {"2026-12-21", "2026-12-21"}}}}}
	if err := updateAlternatives(&s, &botDecision{Date: "2026-12-25"}, nil); err != nil || len(s.Alternatives) != 0 {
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
	slots, err := f.searchAlternatives(branches[:1], botState{Alternatives: alts}, nil)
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
