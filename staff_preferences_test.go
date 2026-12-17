package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type preferenceCatalog struct {
	botFixture
	primary, fail, missing bool
	queries                []BookingSlotQuery
}

func (c *preferenceCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	price := 3200.0
	return []BookingService{
		{ID: 1, Name: "Женская стрижка"},
		{ID: 2, Name: "Женская стрижка — Топ-мастер", PriceMin: &price, PriceMax: &price},
		{ID: 3, Name: "Женская стрижка — Мастер-эксперт"},
	}, nil
}

func (c *preferenceCatalog) GetMasters(_ context.Context, branch, id int64) ([]BookingMaster, error) {
	if id == 1 && c.missing {
		return []BookingMaster{{ID: 9, Name: "Ирина", Specialization: "Стилист"}}, nil
	}
	return []BookingMaster{{ID: id, Name: "Ирина", Specialization: []string{"", "Мастер", "Топ-мастер", "Эксперт"}[id]}}, nil
}

func (c *preferenceCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.queries = append(c.queries, q)
	if q.ServiceID == 1 && !c.primary {
		return nil, nil
	}
	if c.fail {
		return nil, bookingError(BookingInvalidInput)
	}
	start, _ := time.ParseInLocation(time.DateTime, q.Date+" 16:30:00", organizationLocation(ctx))
	var slots []BookingSlot
	for _, offset := range []time.Duration{0, 2 * time.Hour, 3 * time.Hour} {
		at := start.Add(offset)
		slots = append(slots, BookingSlot{q.BranchID, q.ServiceID, q.ServiceID, at, at.Add(time.Hour)})
	}
	return slots, nil
}

type sharedTierCatalog struct{ preferenceCatalog }

func (c *sharedTierCatalog) GetMasters(_ context.Context, branch, id int64) ([]BookingMaster, error) {
	return []BookingMaster{
		{ID: 1, Name: "Ирина Б. ТОП-мастер", Specialization: "Стрижки", ServiceIDs: []int64{1, 2}},
		{ID: 2, Name: "Анна", Specialization: "Стрижки", ServiceIDs: []int64{1}},
	}, nil
}

func (c *sharedTierCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := c.preferenceCatalog.SearchAvailableSlots(ctx, q)
	for i := range slots {
		slots[i].MasterID = 1
	}
	return slots, err
}

func TestSharedTierAlternative(t *testing.T) {
	c := &sharedTierCatalog{}
	c.primary = true
	for _, strict := range []bool{false, true} {
		c.queries = nil
		d := botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, RequestedService: "женская стрижка", ServiceID: 1, MasterLevel: "standard", LevelRequired: strict, Date: "2026-12-24"}
		turn := botRun(context.Background(), c, scriptedBotModel{decision: d}, botState{}, "24 декабря, просто мастер", botID(), time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), false)
		if strict {
			if len(turn.State.Options) != 0 || len(c.queries) != 1 {
				t.Fatal(turn.Reply, c.queries)
			}
			continue
		}
		if len(c.queries) != 2 || c.queries[1].ServiceID != 2 || turn.State.OfferTier != "top" || turn.State.MasterLevel != "standard" || len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != 2 {
			t.Fatal(turn.Reply, c.queries)
		}
		for _, part := range []string{"У мастера подходящих окошек", "топ-мастер", "3200"} {
			if !strings.Contains(turn.Reply, part) {
				t.Fatal(turn.Reply)
			}
		}
	}
}

func TestAnyLevelMemory(t *testing.T) {
	input := memoryInput{New: []memoryLine{{"1", "client", "Любой", time.Now()}}}
	for _, tc := range []struct{ field, value, want string }{
		{"Level", "любой уровень", "any"}, {"Master", "любой", "any"}, {"Level", "any", "any"}, {"Level", "standart", "standard"},
	} {
		facts, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{tc.field, tc.value, "1"}}})
		if err != nil || facts["Level"].Value != tc.want {
			t.Fatal(facts, err)
		}
		d := botDecision{}
		memoryDefaults(context.WithValue(context.Background(), memoryFactsKey{}, facts), &d)
		if d.AnyMaster != (tc.want == "any") || d.MasterLevel == "any" || d.LevelRequired {
			t.Fatal(d)
		}
	}
	facts, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"Master", "любой", "1"}, {"Level", "top", "1"}}})
	if err != nil || facts["Level"].Value != "top" || facts["Master"].AnyMaster {
		t.Fatal(facts, err)
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, routerSpecPath, "top", "bot_language", "any_level")
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "any_level") {
		t.Fatal(err)
	}
}

func TestStaffPreference(t *testing.T) {
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	d := botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, RequestedService: "женская стрижка", ServiceID: 1, MasterLevel: "standard", Date: "2026-12-17", After: "16:30", AfterExclusive: true}
	c := &preferenceCatalog{}
	run := func(prev botState, choice botDecision) botTurn {
		c.queries = nil
		return botRun(context.Background(), c, scriptedBotModel{decision: choice}, prev, "Стрижка в четверг после 16:30", botID(), now, false)
	}
	for _, missing := range []bool{false, true} {
		c.missing = missing
		offer := run(botState{}, d)
		if len(offer.State.Options) == 0 || offer.State.Options[0].ServiceID != 2 || !strings.Contains(offer.Reply, "3200") || !strings.Contains(offer.Reply, "топ-мастер") || !strings.Contains(offer.Reply, "после 16:30") || offer.State.Options[0].StartAt.Format("15:04") == "16:30" {
			t.Fatalf("missing=%v reply=%s step=%s queries=%v", missing, offer.Reply, offer.State.Step, c.queries)
		}
		pick := botDecision{Intent: d.Intent, Time: offer.State.Options[0].StartAt.Format("15:04"), ServiceID: 1}
		selected := run(offer.State, pick)
		if selected.State.Selected == nil || selected.State.Selected.ServiceID != 2 {
			t.Fatalf("selection %s step=%s queries=%v", selected.Reply, selected.State.Step, c.queries)
		}
		confirmed := run(selected.State, botDecision{Intent: d.Intent, Confirm: true})
		if confirmed.State.Step != "confirmed_draft" || len(c.queries) != 1 || c.queries[0].ServiceID != 2 {
			t.Fatalf("confirmation %s step=%s queries=%v", confirmed.Reply, confirmed.State.Step, c.queries)
		}
		hard := d
		hard.LevelRequired = true
		result := run(botState{}, hard)
		if len(result.State.Options) > 0 || slices.ContainsFunc(c.queries, func(q BookingSlotQuery) bool { return q.ServiceID != 1 }) {
			t.Fatal("strict level relaxed")
		}
	}
	c.missing, c.primary = false, true
	if offer := run(botState{}, d); len(offer.State.Options) == 0 || len(c.queries) != 1 || c.queries[0].ServiceID != 1 {
		t.Fatalf("primary match skipped %v", c.queries)
	}
	c.primary, c.fail = false, true
	failed := run(botState{}, d)
	if !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Result == "error" && e.Reason == "slot_query_failed" }) || len(failed.State.Options) > 0 {
		t.Fatal("missing error without debug")
	}
}

func TestChangeSavedHaircutLevel(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	const day = "2026-12-17"
	prev := botState{
		Intent: "intent_booking_create", Step: "branch", RequestedService: "женская стрижка",
		BranchChoices: []int64{2}, FlexibleBooking: []botBranchBooking{{2, 2, 2}},
		Alternatives: []BookingAlternative{{DateRanges: []BookingDateRange{{day, day}}, TimeWindows: []BookingTimeWindow{{To: "14:00"}}}},
	}
	prev.MasterLevel = "top"
	change := botDecision{Intent: prev.Intent, BranchIDs: []int64{2}, Date: day, ClearAlternatives: true, MasterLevel: "standard"}
	c := &preferenceCatalog{primary: true}
	run := func(catalog BookingCatalog, state botState, choice botDecision, message string) botTurn {
		c.queries = nil
		return botRun(context.Background(), catalog, scriptedBotModel{decision: choice}, state, message, botID(), now, false)
	}
	const request = "нет нужно завтра, ну давайте обычного тогда"
	regular := run(c, prev, change, request)
	if len(regular.State.Options) == 0 || regular.State.Options[0].ServiceID != 1 {
		t.Fatalf("available standard variant skipped: %s %v", regular.Reply, c.queries)
	}
	men := &mensTierCatalog{c}
	prev.RequestedService = "мужская стрижка"
	offer := run(men, prev, change, request)
	if len(offer.State.Options) == 0 || offer.State.OfferTier != "expert" || !strings.Contains(offer.Reply, "мастер-эксперт") || !strings.Contains(offer.Reply, "1790") {
		t.Fatalf("expert must be labelled as an alternative: %s %v", offer.Reply, c.queries)
	}
	if len(c.queries) != 1 || c.queries[0].ServiceID != 3 || c.queries[0].BranchID != 2 || c.queries[0].Date != day {
		t.Fatalf("wrong scope: %v", c.queries)
	}
	clock := offer.State.Options[0].StartAt.Format("15:04")
	selected := run(men, offer.State, botDecision{Intent: prev.Intent, Time: clock}, clock)
	if selected.State.Selected == nil || selected.State.Selected.ServiceID != 3 {
		t.Fatalf("selection: %s %v", selected.Reply, c.queries)
	}
	confirmed := run(men, selected.State, botDecision{Intent: prev.Intent, Confirm: true}, "да")
	if confirmed.State.Step != "confirmed_draft" || len(c.queries) != 1 || c.queries[0].ServiceID != 3 {
		t.Fatalf("confirmation: %s %v", confirmed.Reply, c.queries)
	}
	change.LevelRequired = true
	strict := run(men, prev, change, "только обычного")
	if len(strict.State.Options) != 0 || len(c.queries) != 0 {
		t.Fatalf("strict standard must not select an expert: %v %s", c.queries, strict.Reply)
	}
}

func TestThreeMasterLevels(t *testing.T) {
	p := activeSpecBundle.bookingContext
	if len(p.Levels) != 3 {
		t.Fatal(p.Levels)
	}
	input := memoryInput{New: []memoryLine{{"1", "client", "К мастеру", time.Now()}}}
	for _, alias := range []string{"обычный", "мастер", "эксперт", "мастер–эксперт", "standard", "expert", "топ", "ТОП-мастер"} {
		want := "standard"
		if alias == "эксперт" || alias == "мастер–эксперт" || alias == "expert" {
			want = "expert"
		}
		if alias == "топ" || alias == "ТОП-мастер" {
			want = "top"
		}
		patch := memoryPatch{Set: []memoryChange{{"Level", alias, "1"}}, LevelRequired: true}
		facts, err := applyMemoryPatch(input, patch)
		if err != nil || facts["Level"].Value != want || !facts["Level"].LevelRequired {
			t.Fatal(alias, facts, err)
		}
	}
	if _, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"Level", "invalid", "1"}}}); err == nil || !strings.Contains(err.Error(), "unknown_master_level") {
		t.Fatal("invalid memory level accepted", err)
	}
	staff := []BookingMaster{{ID: 1, Specialization: "Мастер–эксперт"}, {ID: 2, Specialization: "ТОП-мастер"}}
	if got := p.eligible(staff, "standard"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := p.eligible(staff, "expert"); len(got) != 1 || got[0].ID != 1 {
		t.Fatal(got)
	}
	var policy baseServicePolicy
	src := activeSpecBundle.Sources[servicePolicyPath]
	const title = "Мужская стрижка — Мастер-эксперт"
	if err := policy.compile(strings.Replace(src, title, "Тестовая услуга", 1), p.Levels); err != nil {
		t.Fatal(err)
	}
	in := botModelInput{Services: []BookingService{{ID: 5, Name: "Тестовая услуга"}}}
	in.State.RequestedService, in.State.MasterLevel = "мужская стрижка", "expert"
	if _, id, _ := policy.resolve(in); id != 5 {
		t.Fatal("ignored expert mapping")
	}
	if err := policy.compile(strings.Replace(src, title, "Мужская стрижка — Топ-мастер", 1), p.Levels); err == nil || !strings.Contains(err.Error(), "level mapping") {
		t.Fatal("conflicting levels accepted", err)
	}
}

type mensTierCatalog struct{ *preferenceCatalog }

func (c *mensTierCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	price := 1790.0
	return []BookingService{
		{ID: 2, Name: "Мужская стрижка — Топ-мастер"},
		{ID: 3, Name: "Мужская стрижка — Мастер-эксперт", PriceMin: &price, PriceMax: &price},
	}, nil
}

func TestSingleTierOffer(t *testing.T) {
	price := 2290.0
	candidate := botFlexibleBranch{
		Branch:  BookingBranch{ID: 2, Name: "Гоголя 33"},
		Service: BookingService{ID: 2, Name: "Женская стрижка — Топ-мастер", PriceMin: &price, PriceMax: &price},
		Masters: []BookingMaster{{ID: 8, Name: "Мария И. ТОП-мастер"}},
	}
	s := botState{Date: "2026-12-17", After: "16:30"}
	s.MasterLevel, s.OfferTier = "standard", "top"
	s.Options = []BookingSlot{{BranchID: 2, ServiceID: 2, MasterID: 8, StartAt: time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC)}}
	reply := singleTierOffer(s, candidate, true)
	for _, part := range []string{"Гоголя 33", "17 декабря", "у мастера ", "19:00", "Женская стрижка", "топ-мастер Мария И.", "2290 ₽", "другом филиале"} {
		if !strings.Contains(reply, part) {
			t.Fatal(reply)
		}
	}
	if strings.Count(strings.ToLower(reply), "топ-мастер") != 1 || strings.Contains(reply, "{") || strings.Contains(reply, "..") || strings.Contains(reply, "вместо") {
		t.Fatal(reply)
	}
	if got := singleTierOffer(s, candidate, false); strings.Contains(got, "вместо") || strings.Contains(got, "другом филиале") || !strings.Contains(got, "2290") {
		t.Fatal(got)
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, slotOfferSpecPath, "TEST {price}", "bot_prompts", "tier_cost")
	prompts, err := loadBotPrompts(sources)
	if err != nil || prompts["tier_cost"] != "TEST {price}" {
		t.Fatal("changed tier_cost not loaded", err)
	}
	setSpecTestValue(t, sources, slotOfferSpecPath, "TEST", "bot_prompts", "tier_cost")
	if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), "tier_cost") {
		t.Fatal("missing price accepted", err)
	}
	var policy bookingContextPolicy
	setSpecTestValue(t, sources, routerSpecPath, "TEST", "bot_booking_context", "level_genitive", "standard")
	if err := policy.compile(sources[routerSpecPath]); err != nil || policy.TierGenitive["standard"] != "TEST" {
		t.Fatal("changed level_genitive not loaded", err)
	}
	setSpecTestValue(t, sources, routerSpecPath, "", "bot_booking_context", "level_genitive", "standard")
	if err := policy.compile(sources[routerSpecPath]); err == nil || !strings.Contains(err.Error(), "level_genitive.standard") {
		t.Fatal("empty level accepted", err)
	}
}

func TestCatalogQualificationByProcedure(t *testing.T) {
	for _, title := range []string{"Женская стрижка", "Стрижка челки", "Сложное окрашивание - До лопаток", "Контуринг, скрытое окрашивание, цветные пряди"} {
		menu := []BookingService{
			{ID: 1, Name: title},
			{ID: 2, Name: title + " — Топ-мастер"},
			{ID: 3, Name: title + " — Мастер-эксперт"},
			{ID: 4, Name: "Сложное окрашивание - Каре — Мастер-эксперт"},
		}
		in := botModelInput{Services: menu, State: botState{Service: menu[2], Intent: "intent_booking_create"}}
		in.State.MasterLevel = "standard"
		if d, ok := savedTierChange(in); !ok || d.ServiceID != 1 {
			t.Fatal("expert instead of standard", title, d)
		}
		c := botFlexibleBranch{Service: menu[0], Catalog: menu}
		if got := tierService(c, "standard", "top"); got.ID != 2 {
			t.Fatal("wrong top service", title, got)
		}
		if got := tierService(c, "standard", "expert"); got.ID != 3 {
			t.Fatal("wrong expert service", title, got)
		}
		c.Catalog = []BookingService{menu[0], menu[1], menu[3]}
		if got := tierService(c, "standard", "expert"); got.ID != 0 {
			t.Fatal("unavailable expert or different length", title, got)
		}
	}
	menu := []BookingService{{ID: 1, Name: "Японский маникюр"}, {ID: 2, Name: "Японский маникюр - Топ-мастер"}}
	all := []BookingMaster{{ID: 42, Specialization: "Ногтевой сервис", ServiceIDs: []int64{2}}}
	if got := serviceStaff(all, menu[1], "top", menu...); len(got) != 1 {
		t.Fatal("missing service binding", got)
	}
	if got := serviceStaff(all, menu[1], "standard", menu...); len(got) != 0 {
		t.Fatal("top staff classified as standard")
	}
}

func TestCatalogLevelPolicy(t *testing.T) {
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, routerSpecPath, "top", "bot_booking_context", "catalog_base_level")
	setSpecTestValue(t, sources, routerSpecPath, " (TEST)$", "bot_booking_context", "catalog_level_suffix")
	setSpecTestValue(t, sources, routerSpecPath, " (TAG)$", "bot_booking_context", "staff_level_suffix")
	var p bookingContextPolicy
	if err := p.compile(sources[routerSpecPath]); err != nil || !p.staffSuffix.MatchString("X TAG") || p.CatalogBaseLevel != "top" || !p.levelSuffix.MatchString("X TEST") {
		t.Fatal("ignored catalog level settings", err)
	}
	for _, key := range []string{"catalog_base_level", "catalog_level_suffix", "staff_level_suffix"} {
		bad := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, bad, routerSpecPath, "", "bot_booking_context", key)
		var invalid bookingContextPolicy
		if err := invalid.compile(bad[routerSpecPath]); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}

func TestLevelConsistency(t *testing.T) {
	for _, alias := range []string{"мастеру-эксперту", "мастер—эксперт", "топ-мастеру", "топмастер", "мастеру"} {
		code := normalizeMemoryValue("Level", alias)
		if activeSpecBundle.bookingContext.Levels[code] == "" {
			t.Fatal(alias)
		}
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, routerSpecPath, "standard", "bot_language", "level_aliases", "мастер-эксперт")
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "level_aliases") {
		t.Fatal("inconsistent memory level accepted", err)
	}
	sources = maps.Clone(activeSpecBundle.Sources)
	sources[servicePolicyPath] = strings.Replace(sources[servicePolicyPath], "expert: Женская стрижка — Мастер-эксперт", "expert: Женская стрижка - Топ-мастер", 1)
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "by_level.expert") {
		t.Fatal("inconsistent service level accepted", err)
	}
}

func TestRecheckTierAndStaff(t *testing.T) {
	c := &preferenceCatalog{}
	menu, _ := c.GetServices(context.Background(), 1)
	if ids := servicesAtLevel(menu, []int64{3, 1, 2}, "top"); !slices.Equal(ids, []int64{2}) {
		t.Fatal(ids)
	}
	if got := serviceStaff([]BookingMaster{{ID: 2, Specialization: "топмастер", ServiceIDs: []int64{1}}}, menu[0], "standard", menu...); len(got) != 0 {
		t.Fatal("contradictory level", got)
	}
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	choice := botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, RequestedService: "женская стрижка", Date: "2026-12-17", MasterLevel: "standard"}
	run := func(prev botState, d botDecision) botTurn {
		c.queries = nil
		return botRun(context.Background(), c, scriptedBotModel{decision: d}, prev, "Стрижка", botID(), now, false)
	}
	offer := run(botState{}, choice)
	if len(offer.State.Options) == 0 || offer.State.OfferTier != "top" {
		t.Fatal(offer.Reply)
	}
	selected := run(offer.State, botDecision{Intent: choice.Intent, Time: offer.State.Options[0].StartAt.Format("15:04")})
	if selected.State.Selected == nil {
		t.Fatal(selected.Reply)
	}
	selected.State.Service.Name = menu[2].Name
	confirmed := run(selected.State, botDecision{Intent: choice.Intent, Confirm: true})
	if confirmed.State.Selected != nil || confirmed.State.Step == "confirmed_draft" || len(c.queries) != 0 {
		t.Fatal("confirmed changed service", confirmed.Reply)
	}
}

func TestPreferenceSpec(t *testing.T) {
	for _, order := range []string{"[top, standard, expert]", "[top, top, expert]"} {
		sources := maps.Clone(activeSpecBundle.Sources)
		sources[routerSpecPath] = strings.Replace(sources[routerSpecPath], "alternative_level_order: [standard, top, expert]", "alternative_level_order: "+order, 1)
		b, err := compileSpecBundle(specBundle{Sources: sources})
		if order == "[top, standard, expert]" {
			if err != nil || b.bookingContext.TierOrder[0] != "top" {
				t.Fatalf("changed spec: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "alternative_level_order") {
			t.Fatalf("invalid order: %v", err)
		}
	}
}
func TestOptionalNameAndMemory(t *testing.T) {
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	input := memoryInput{New: []memoryLine{{"1", "client", "Желательно к Екатерине", now}}}
	facts, err := applyMemoryPatch(input, memoryPatch{MasterPreferred: true, Set: []memoryChange{{"Master", "Екатерина Е", "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	d := botDecision{Intent: "intent_booking_create", Date: "2026-12-27", BranchIDs: []int64{2}, RequestedService: "маникюр"}
	memoryDefaults(context.WithValue(context.Background(), memoryFactsKey{}, facts), &d)
	if !d.MasterPreferred {
		t.Fatal("lost optional name")
	}
	c := &chosenStaffCatalog{empty: true}
	m := chosenStaffModel{scriptedBotModel{decision: d}}
	turn := botRun(context.Background(), c, m, botState{}, "В воскресенье", botID(), now, false)
	if len(turn.State.Options) == 0 || turn.State.Options[0].MasterID != 2 || !turn.State.OfferOtherStaff {
		t.Fatalf("optional name: %s %v", turn.Reply, c.queries)
	}
	d = botDecision{}
	memoryDefaults(context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Level": {Value: "standard", LevelRequired: true}}), &d)
	if !d.LevelRequired || d.MasterLevel != "standard" {
		t.Fatal("forgot binding level")
	}
}

func TestServiceLevelBinding(t *testing.T) {
	all := []BookingMaster{{ID: 1, Specialization: "Стилист", ServiceIDs: []int64{2}}, {ID: 2, Specialization: "Мастер", ServiceIDs: []int64{2}}, {ID: 3, Specialization: "Стилист", ServiceIDs: []int64{4}}}
	service := BookingService{ID: 2, Name: "Женская стрижка — Топ-мастер"}
	if got := serviceStaff(all, service, "top"); len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("service binding %v", got)
	}
	original := activeSpecBundle
	defer func() { activeSpecBundle = original }()
	sources := maps.Clone(original.Sources)
	setSpecTestValue(t, sources, routerSpecPath, false, "bot_booking_context", "use_service_level_binding")
	changed, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = changed
	if len(serviceStaff(all, service, "top")) != 0 {
		t.Fatal("ignored disabled binding")
	}
	setSpecTestValue(t, sources, routerSpecPath, "bad", "bot_booking_context", "use_service_level_binding")
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil {
		t.Fatal("invalid binding accepted")
	}
}
