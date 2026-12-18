package main

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestProposalKeepsMasterLevel(t *testing.T) {
	price := 1590.
	key := proposalKey{1, 2}
	menu := proposalMenu{key: {ID: 2, Name: "Укладка", PriceMin: &price, PriceMax: &price}}
	masters := []BookingMaster{
		{ID: 1, Name: "Ирина"},
		{ID: 2, Name: "Ольга ТОП-мастер", Specialization: "Укладки"},
		{ID: 3, Name: "Мария", Specialization: "Мастер-эксперт", ServiceIDs: []int64{2}},
	}
	s := botState{}
	for _, m := range masters {
		s.Options = append(s.Options, BookingSlot{BranchID: 1, ServiceID: 2, MasterID: m.ID, StartAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)})
	}
	reply := menu.reply(&s, []BookingBranch{{ID: 1, Name: "Центр"}}, map[proposalKey][]BookingMaster{key: masters})
	lower := strings.ToLower(reply)
	if !strings.Contains(reply, "Ирина") || strings.Contains(lower, "категория не указана") ||
		strings.Count(lower, "топ") != 1 || strings.Count(lower, "эксперт") != 1 || strings.Count(reply, "1590") != 3 {
		t.Fatal(reply)
	}
}

func TestServiceProposalConversation(t *testing.T) {
	useSeparateSlotOffers(t)
	const combo = "Коррекция бровей пинцетом/воском + окрашивание хной/краской"
	const shape = "Коррекция формы: пинцет, воск"
	price := 1490.0
	c := &categoryCatalog{}
	c.menu = []BookingService{{ID: 11, Name: shape}, {ID: 13, Name: combo, PriceMin: &price, PriceMax: &price}}
	c.counts = map[int64]int{11: 4, 13: 21}
	run := func(prev botState, choice botDecision, msg string) botTurn {
		c.searches = nil
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, choice}
		return botRun(context.Background(), sandboxCatalog{c}, model, prev, msg, botID(), time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), false)
	}
	d := botDecision{RequestedService: "оформление бровей", BranchIDs: []int64{2}, Date: "2026-12-14", After: "18:00", AfterExclusive: true}
	first := run(botState{}, d, "Есть время завтра после 18 на оформление бровей?")
	s := first.State
	if len(s.ProposedServices) != 1 || s.ProposedServices[0].Name != combo || s.RequestedService != d.RequestedService ||
		s.Selected != nil || len(s.Options) == 0 || strings.Count(first.Reply, "?") != 1 || strings.Contains(first.Reply, combo) {
		t.Fatal(first.Reply, s.ProposedServices)
	}
	for _, part := range []string{"Гоголя", "14 декабря", "19:00", "20:00", "1490 ₽", "коррекция бровей с окрашиванием", "только коррекция формы?"} {
		if !strings.Contains(first.Reply, part) {
			t.Fatal(part, first.Reply)
		}
	}
	changed := run(s, botDecision{ChangeService: true, RequestedService: "коррекция бровей без окрашивания"}, "Только форму")
	if len(c.searches) != 1 || c.searches[0].ServiceID != 11 || c.searches[0].BranchID != 2 || c.searches[0].Date != d.Date ||
		changed.State.After != d.After || !changed.State.AfterExclusive || len(changed.State.ProposedServices) != 0 ||
		len(changed.State.Options) == 0 || changed.State.Options[0].ServiceID != 11 || strings.Contains(changed.Reply, "1490") {
		t.Fatal("replacement", c.searches, changed.State.Step, changed.Reply)
	}
	for _, wording := range []string{combo, "коррекция бровей с окрашиванием"} {
		accepted := run(s, botDecision{RequestedService: wording, Time: "20:00"}, "С окрашиванием, давайте в 20")
		if len(c.searches) != 1 || c.searches[0].ServiceID != 13 || accepted.State.Selected == nil ||
			accepted.State.Selected.ServiceID != 13 || accepted.State.Step != "confirmation" || len(accepted.State.ProposedServices) != 0 {
			t.Fatal("selection", wording, accepted.State.Step, c.searches, accepted.Reply)
		}
	}
	price = 1550
	again := run(s, botDecision{}, "Что вы предложили?")
	if !strings.Contains(again.Reply, "1550 ₽") || c.lookups != 1 {
		t.Fatal("proposal must use current price", again.Reply, c.lookups)
	}
	c.menu[1].Name = "Другая процедура"
	stale := run(s, botDecision{RequestedService: combo, Time: "20:00"}, "С окрашиванием, в 20")
	if len(c.searches) != 0 || stale.State.Selected != nil || len(stale.State.Options) > 0 || stale.State.Step != "service" {
		t.Fatal("stale service reused", stale.State.Step, stale.Reply)
	}
	c.menu[1].Name = combo
	d.RequestedService = "коррекция бровей без окрашивания"
	explicit := run(botState{}, d, "Только коррекция без окрашивания")
	if len(explicit.State.ProposedServices) != 0 || strings.Contains(explicit.Reply, "только коррекция формы?") || c.lookups != 1 {
		t.Fatal(explicit.Reply)
	}
}

func TestProposalManicure(t *testing.T) {
	useSeparateSlotOffers(t)
	c := &categoryCatalog{}
	c.menu = []BookingService{{ID: 11, Name: "Маникюр без покрытия"}, {ID: 13, Name: "Маникюр + гель-лак"}}
	c.counts = map[int64]int{11: 4, 13: 21}
	for _, wording := range []string{"маникюр", "маникюр без покрытия", "маникюр с покрытием"} {
		d := botDecision{RequestedService: wording, BranchIDs: []int64{2}, Date: "2026-12-14"}
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		turn := botRun(context.Background(), sandboxCatalog{c}, m, botState{}, wording, botID(), time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), false)
		if c.lookups != 1 || len(turn.State.Options) == 0 || (wording == "маникюр") != strings.Contains(turn.Reply, "Вам с покрытием или без?") ||
			(wording == "маникюр без покрытия") != (turn.State.Options[0].ServiceID == 11) {
			t.Fatal(wording, turn.Reply, c.lookups)
		}
	}
}

func TestProposalRules(t *testing.T) {
	src := activeSpecBundle.Sources[servicePolicyPath]
	var policy baseServicePolicy
	if err := policy.compile(strings.Replace(src, "Вам с покрытием или без?", "TEST?", 1), activeSpecBundle.bookingContext.Levels); err != nil ||
		policy.Rules[policy.lookup["маникюр"]].ProposalQuestion != "TEST?" {
		t.Fatal("proposal question ignored", err)
	}
	for _, tc := range []struct{ old, bad, key string }{
		{"Вам с покрытием или без?", "TEST", "proposal_question"},
		{"broad_phrases: [маникюр, маникюра]", "broad_phrases: [unknown]", "broad_phrases"},
		{"broad_names: [\"Маникюр без покрытия\", \"Маникюр + гель-лак\"]", "broad_names: [a, a]", "broad_names"},
		{": коррекция формы бровей", ": ''", "proposal_labels"},
	} {
		var bad baseServicePolicy
		if err := bad.compile(strings.Replace(src, tc.old, tc.bad, 1), activeSpecBundle.bookingContext.Levels); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Fatal(tc.key, err)
		}
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, uxSpecPath, "TEST {price}", "bot_prompts", "proposal_cost")
	prompts, err := loadBotPrompts(sources)
	if err != nil || prompts["proposal_cost"] != "TEST {price}" {
		t.Fatal("cost template ignored", err)
	}
	setSpecTestValue(t, sources, uxSpecPath, "TEST", "bot_prompts", "proposal_cost")
	if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), "proposal_cost") {
		t.Fatal("missing price field accepted", err)
	}
}
