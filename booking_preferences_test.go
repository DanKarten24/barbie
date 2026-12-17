package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type choiceFixture struct{ planCatalog }

func (*choiceFixture) GetServices(context.Context, int64) ([]BookingService, error) {
	price := 2500.
	return []BookingService{{ID: 1, Name: "Укладка", PriceMin: &price, PriceMax: &price}, {ID: 2, Name: "Маникюр", PriceMin: &price, PriceMax: &price}}, nil
}
func (*choiceFixture) GetMasters(_ context.Context, branch, id int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна", Specialization: "Мастер-эксперт", ServiceIDs: []int64{id}}, {ID: 2, Name: "Мария", Specialization: "Топ-мастер", ServiceIDs: []int64{id}}}, nil
}

func TestChoiceOfferWithoutCategory(t *testing.T) {
	price := 1590.
	c := botFlexibleBranch{
		Branch: BookingBranch{ID: 1, Name: "Центр"},
		Service: BookingService{ID: 1, Name: "Укладка", PriceMin: &price, PriceMax: &price},
		Masters: []BookingMaster{{ID: 1, Name: "Ирина"}, {ID: 2, Name: "Ольга ТОП-мастер"}},
	}
	slots := []BookingSlot{
		{BranchID: 1, ServiceID: 1, MasterID: 1, StartAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)},
		{BranchID: 1, ServiceID: 1, MasterID: 2, StartAt: time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC)},
	}
	f := botFlexibleInput{Decision: botDecision{browse: true}}
	reply := f.choiceText(slots, []botFlexibleBranch{c}, botState{})
	if !strings.Contains(reply, "Ирина · 1590") || strings.Contains(reply, "категория не указана") ||
		!strings.Contains(reply, "Ольга") || strings.Count(strings.ToLower(reply), "топ") != 1 {
		t.Fatal(reply)
	}
}

func TestChoiceDialogue(t *testing.T) {
	b := &choiceFixture{}
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	run := func(s botState, d botDecision, text string) botTurn {
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), b, m, s, text, botID(), now, true)
	}
	first := run(botState{}, botDecision{RequestedService: "Укладка", MasterLevel: "standard", Alternatives: []BookingAlternative{{DateRanges: []BookingDateRange{{"2026-12-20", "2026-12-20"}, {"2026-12-21", "2026-12-21"}}}}}, "Хочу на укладку на 20 или 21 после обеда это можно? и лучше к мастеру или топ мастеру")
	if !hasChoices(first.State.Alternatives, "level") || first.State.MasterLevel != "" {
		t.Fatalf("first %s %+v", first.Reply, first.State.Alternatives)
	}
	second := run(first.State, botDecision{BranchIDs: []int64{2}, MasterLevel: "standard"}, "на Арбате")
	if len(b.queries) != 2 || len(second.State.Options) == 0 || !strings.Contains(second.Reply, "Мария") || !strings.Contains(second.Reply, "2500") {
		t.Fatalf("offer %s %+v %+v", second.Reply, b.queries, second.State)
	}
	for _, slot := range second.State.Options {
		if slot.MasterID != 2 || slot.StartAt.Hour() < 12 {
			t.Fatal(slot)
		}
	}
	for _, question := range []string{"а какие другие категории есть?", "а какие вообще варианты есть можете вывести?"} {
		more := run(second.State, botDecision{Alternative: true}, question)
		if !strings.Contains(more.Reply, "Анна") || !strings.Contains(more.Reply, "Мария") || more.State.Alternatives[0].TimeWindows[0].From != "12:00" {
			t.Fatalf("browse %s %+v", more.Reply, more.State)
		}
		second = more
	}
	changed := run(second.State, botDecision{Alternatives: []BookingAlternative{{Preferences: []BookingPreference{{Field: "level", Allowed: []string{"expert"}}}}}}, "только эксперт")
	if !strings.Contains(changed.Reply, "Анна") || strings.Contains(changed.Reply, "Мария") || len(changed.State.Alternatives[0].DateRanges) != 2 {
		t.Fatal(changed.Reply)
	}
	strict := run(second.State, botDecision{MasterLevel: "standard", LevelRequired: true}, "только обычный")
	if len(strict.State.Options) > 0 {
		t.Fatal(strict.Reply)
	}
	fallback := run(botState{}, botDecision{RequestedService: "Укладка", BranchIDs: []int64{2}, Date: "2026-12-20", Alternatives: []BookingAlternative{{Preferences: []BookingPreference{{Field: "level", Preferred: []string{"standard"}}}}}}, "лучше обычный")
	if !strings.Contains(fallback.Reply, botPrompt("choice_partial")) {
		t.Fatal(fallback.Reply)
	}
	both := run(botState{}, botDecision{BranchIDs: []int64{2}, Date: "2026-12-20", Participants: []BookingParticipant{{Services: []string{"Укладка", "Маникюр"}, Match: "any"}}}, "укладка или маникюр")
	if len(both.State.FlexibleBooking) != 2 || len(both.State.Options) == 0 {
		t.Fatalf("service choice %s %+v", both.Reply, both.State)
	}
}

func TestChoiceFilters(t *testing.T) {
	c := botFlexibleBranch{Service: BookingService{ID: 1, Name: "Укладка"}, Masters: []BookingMaster{{ID: 1, Specialization: "Топ-мастер"}}}
	lo, hi := 1500., 2500.
	c.Masters[0].serviceQuote = &BookingService{ID: 1, PriceMin: &lo, PriceMax: &hi}
	s := BookingSlot{MasterID: 1, StartAt: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	a := BookingAlternative{Preferences: []BookingPreference{
		{Field: "level", Allowed: []string{"standard", "top"}}, {Field: "weekday", Allowed: []string{"1"}}, {Field: "price", Allowed: []string{"0..2500"}},
		{Field: "date", Preferred: []string{"2026-12-21"}}, {Field: "time", Excluded: []string{"09:00..13:59"}}, {Field: "service", Allowed: []string{"Укладка"}},
	}}
	if err := activeSpecBundle.searchPolicy.validate([]BookingAlternative{a}, nil); err != nil {
		t.Fatal(err)
	}
	if score, ok := choiceScore(a, c, s); !ok || score == 0 {
		t.Fatal(score)
	}
	hi = 2501
	if _, ok := choiceScore(a, c, s); ok {
		t.Fatal("price")
	}
	hi = 2500
	s.StartAt = s.StartAt.Add(-time.Minute)
	if _, ok := choiceScore(a, c, s); ok {
		t.Fatal("time")
	}
	for _, p := range []BookingPreference{{Field: "level", Allowed: []string{"bogus"}}, {Field: "price", Allowed: []string{"4..1"}}, {Field: "level", Any: true, Excluded: []string{"top"}}, {Field: "level", Allowed: []string{"top"}, Excluded: []string{"top"}}} {
		if _, ok := validatePreferences([]BookingPreference{p}, activeSpecBundle.searchPolicy); ok {
			t.Fatal(p)
		}
	}
	m := memoryResult{After: conversationFacts{"Level": {Value: "standard"}}}
	req := memoryRequest{sandbox: []memoryLine{}}
	if err := req.rememberChoices(context.Background(), m, []BookingAlternative{a}, s.StartAt); err != nil || m.After["Level"].Value != "" || !strings.Contains(m.After["Preferences"].Value, "top") {
		t.Fatal(m.After, err)
	}
}

func TestSelectOfferedDay(t *testing.T) {
	b := &choiceFixture{}
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	run := func(s botState, d botDecision, text string) botTurn {
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), b, m, s, text, botID(), now, false)
	}
	a := BookingAlternative{
		DateRanges: []BookingDateRange{{"2026-12-20", "2026-12-20"}, {"2026-12-21", "2026-12-21"}},
		TimeWindows: []BookingTimeWindow{{From: "12:00"}},
		Preferences: []BookingPreference{{Field: "level", Preferred: []string{"standard"}}},
	}
	offer := run(botState{}, botDecision{RequestedService: "Укладка", BranchIDs: []int64{2}, Alternatives: []BookingAlternative{a}}, "Укладка 20 или 21 после обеда")
	s := offer.State
	if len(s.Options) < 2 {
		t.Fatal(offer.Reply)
	}
	s.Options = slices.DeleteFunc(slices.Clone(s.Options), func(slot BookingSlot) bool { return slot.StartAt.Day() == 20 })
	first := offer.State.Options[0]
	if first.StartAt.Day() != 20 || len(s.Options) == 0 {
		t.Fatal(offer.Reply)
	}
	s.Options = append(s.Options, first)
	a.DateRanges, a.BranchIDs = a.DateRanges[:1], []int64{2}
	d := botDecision{ResumeBooking: true, Alternatives: []BookingAlternative{a}}
	b.queries = nil
	pick := run(s, d, "давайте на 20")
	if len(b.queries) != 1 || pick.State.Step != "confirmation" || pick.State.Selected == nil ||
		!sameBotSlot(*pick.State.Selected, first) || pick.State.ConfirmedOfferID != "" || strings.Contains(pick.Reply, botPrompt("choice_partial")) {
		t.Fatalf("%s %s %+v", pick.State.Step, pick.Reply, b.queries)
	}
	s.Wishes = "после обеда, желательно мастер или топ-мастер"
	for _, wishes := range []string{"", s.Wishes, "предпочтительно мастер или топ-мастер после обеда"} {
		ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{
			"Wishes": {Value: "после обеда; две предпочтительные категории"},
		})
		edit := d
		edit.Wishes = wishes
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, edit}
		b.queries = nil
		got := botRun(ctx, b, m, s, "давайте на 20", botID(), now, false)
		if got.State.Selected == nil || !sameBotSlot(*got.State.Selected, first) || got.State.Step != "confirmation" ||
			got.State.Wishes != s.Wishes || len(b.queries) != 1 || got.State.ConfirmedOfferID != "" {
			t.Errorf("wishes=%q step=%s queries=%v", wishes, got.State.Step, b.queries)
		}
	}
	b.fail = true
	failed := run(s, d, "давайте на 20")
	if failed.State.Selected != nil || !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Result == "error" }) {
		t.Fatal("failed recheck must be logged")
	}
	p := activeSpecBundle.dialogPolicy.Choices
	for _, text := range []string{"а на 20?", "давайте на 20 позже", "давайте на 21"} {
		copy := d
		p.selectOfferedDay(s, &copy, text, now)
		if copy.Time != "" {
			t.Fatal(text)
		}
	}
	s.Options = append(s.Options, first)
	p.selectOfferedDay(s, &d, "давайте на 20", now)
	if d.Time != "" {
		t.Fatal("ambiguous day")
	}
}

func TestChoicePolicy(t *testing.T) {
	for _, pattern := range []string{"^pick ([0-9]+)$", "missing_group"} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, routerSpecPath, pattern, "bot_dialog_policy", "choices", "select_day")
		b, err := compileSpecBundle(specBundle{Sources: src})
		if pattern == "missing_group" {
			if err == nil || !strings.Contains(err.Error(), "choices.select_day") {
				t.Fatal(err)
			}
		} else if err != nil || !b.dialogPolicy.Choices.selectDay.MatchString("pick 20") {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"13:30", "25:30"} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, routerSpecPath, value, "bot_dialog_policy", "choices", "afternoon")
		b, err := compileSpecBundle(specBundle{Sources: src})
		if value == "13:30" {
			if err != nil || b.dialogPolicy.Choices.Afternoon != value {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "choices.afternoon") {
			t.Fatal(err)
		}
	}
}

type failedChoiceFixture struct{ choiceFixture }

func (*failedChoiceFixture) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return nil, context.DeadlineExceeded
}
func TestChoiceReadErrorWithoutDebug(t *testing.T) {
	b := &failedChoiceFixture{}
	m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, botDecision{BranchIDs: []int64{2}, Date: "2026-12-20", Participants: []BookingParticipant{{Services: []string{"Укладка", "Маникюр"}, Match: "any"}}}}
	turn := botRun(context.Background(), b, m, botState{}, "укладка или маникюр", botID(), time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), false)
	for _, event := range turn.Events {
		if event.Result == "error" && event.Reason == "masters_unavailable" {
			return
		}
	}
	t.Fatal("missing directory read error")
}
