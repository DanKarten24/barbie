package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type choiceCatalog struct {
	botFixture
	queries []BookingSlotQuery
	fail, empty bool
}

func (c *choiceCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	price := 2290.
	return []BookingService{{ID: 8, Name: "Женская стрижка — Топ-мастер", PriceMin: &price, PriceMax: &price}}, nil
}

func (c *choiceCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	price := 2490.
	return []BookingMaster{
		{ID: 1, Name: "Анна", ServiceIDs: []int64{8}},
		{ID: 2, Name: "Мария", ServiceIDs: []int64{8}, serviceQuote: &BookingService{ID: 8, PriceMin: &price, PriceMax: &price}},
		{ID: 3, Name: "Другой час", ServiceIDs: []int64{8}},
		{ID: 4, Name: "Другая услуга", ServiceIDs: []int64{9}},
		{ID: 5, Name: "Другой филиал", ServiceIDs: []int64{8}},
		{ID: 6, Name: "Другой день", ServiceIDs: []int64{8}},
	}, nil
}

func (c *choiceCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.queries = append(c.queries, q)
	if c.fail {
		return nil, errors.New("private provider error")
	}
	if c.empty {
		return nil, nil
	}
	start, _ := time.ParseInLocation(time.DateTime, q.Date+" 19:30:00", organizationLocation(ctx))
	var out []BookingSlot
	for _, id := range []int64{1, 2, 2, 3, 4, 5, 6} {
		at, branch := start, q.BranchID
		switch id {
		case 3:
			at = at.Add(time.Hour)
		case 5:
			branch++
		case 6:
			at = at.AddDate(0, 0, 1)
		}
		out = append(out, BookingSlot{branch, q.ServiceID, id, at, at.Add(time.Hour)})
	}
	return out, nil
}

type choiceModel struct {
	alternativeFixtureModel
	invalid bool
}

func (m choiceModel) Extract(ctx context.Context, stage string, in botModelInput) (botDecision, botUsage, error) {
	if stage == botServiceInstruction {
		return botDecision{ServiceID: 8}, botUsage{}, nil
	}
	if stage == botTimingInstruction && m.invalid {
		return botDecision{MasterID: 999}, botUsage{}, nil
	}
	return m.alternativeFixtureModel.Extract(ctx, stage, in)
}

func TestVerifiedMasterChoice(t *testing.T) {
	c := &choiceCatalog{}
	m := choiceModel{alternativeFixtureModel: alternativeFixtureModel{scriptedBotModel: scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}}}
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	run := func(prev botState, d botDecision) botTurn {
		m.branch = d
		return botRun(context.Background(), c, m, prev, "В 19:30", botID(), now, false)
	}
	d := botDecision{RequestedService: "стрижка каскад, волосы ниже лопаток", BranchIDs: []int64{2}, Date: "2026-12-17", Time: "19:30"}
	for _, level := range []string{"топ-мастер", "топ мастер", "top", ""} {
		d.MasterLevel = level
		turn := run(botState{}, d)
		if turn.State.Step != "master" || len(turn.State.Options) != 2 || turn.State.Selected != nil ||
			level != "" && turn.State.MasterLevel != "top" || strings.Count(turn.Reply, "Мария") != 1 {
			t.Fatal(level, turn.State.Step, turn.Reply, turn.State.Options)
		}
		for _, part := range []string{"Арбат", "17 декабря", "19:30", "Анна · топ-мастер — 2290 ₽", "Мария · топ-мастер — 2490 ₽"} {
			if !strings.Contains(turn.Reply, part) {
				t.Fatal(part, turn.Reply)
			}
		}
		if strings.Contains(turn.Reply, "Друг") || strings.Contains(turn.Reply, "20:30") {
			t.Fatal(turn.Reply)
		}
		c.queries = nil
		next := run(turn.State, botDecision{RequestedMaster: "Мария"})
		if len(c.queries) == 0 || next.State.Selected == nil || next.State.Selected.MasterID != 2 || next.State.Step != "confirmation" {
			t.Fatal("master selection", level, next.State.Step, next.Reply, c.queries)
		}
	}
	d.MasterLevel = "unknown"
	bad := run(botState{}, d)
	if !slices.ContainsFunc(bad.Events, func(e botEvent) bool { return e.Result == "error" && e.Reason == "master_output_invalid" }) {
		t.Fatal("unknown level was not rejected")
	}
	d.MasterLevel, m.invalid = "", true
	c.fail = true
	failed := run(botState{}, d)
	if !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Result == "error" && e.Reason == "slot_query_failed" }) ||
		strings.Contains(failed.Reply, "Анна") || strings.Contains(failed.Reply, "private") {
		t.Fatal("missing error without debug", failed.Reply)
	}
	c.fail, c.empty = false, true
	if got := run(botState{}, d); strings.Contains(got.Reply, "Анна") || got.State.Step == "master" {
		t.Fatal("no slots", got.Reply)
	}
}

func TestMasterChoiceLevels(t *testing.T) {
	c := botFlexibleBranch{
		Branch: BookingBranch{ID: 1, Name: "Филиал"},
		Service: BookingService{ID: 8, Name: "Уход"},
		Masters: []BookingMaster{
			{ID: 1, Name: "Анна", Specialization: "Мастер"},
			{ID: 2, Name: "Мария Е. ТОП-мастер", Specialization: "Топ-мастер"},
			{ID: 3, Name: "Ирина К.  Мастер–эксперт", Specialization: "Эксперт"},
			{ID: 4, Name: "Елена", Specialization: "Стилист"},
		},
	}
	reply, _ := masterChoice(c, "", "", nil)
	if !strings.Contains(reply, "• Анна · мастер\n• Мария Е. · топ-мастер\n• Ирина К. · мастер-эксперт\n• Елена\n") {
		t.Fatal(reply)
	}
	c.Service.Name = "Женская стрижка — Мастер-эксперт"
	c.Masters = []BookingMaster{{ID: 5, Name: "Лидия", ServiceIDs: []int64{8}}}
	reply, _ = masterChoice(c, "", "", nil)
	if strings.Count(strings.ToLower(reply), "мастер-эксперт") != 1 || !strings.Contains(reply, "Лидия · мастер-эксперт") {
		t.Fatal(reply)
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, slotOfferSpecPath, "{level} {master}", "bot_prompts", "master_choice_level")
	prompts, err := loadBotPrompts(sources)
	if err != nil || prompts["master_choice_level"] != "{level} {master}" {
		t.Fatal("changed master label ignored", err)
	}
	setSpecTestValue(t, sources, slotOfferSpecPath, "{master}", "bot_prompts", "master_choice_level")
	if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), "master_choice_level") {
		t.Fatal("missing level accepted", err)
	}
}

func TestMasterChoiceCatalog(t *testing.T) {
	c := &choiceCatalog{}
	masters, _ := c.GetMasters(context.Background(), 2, 8)
	candidate := botFlexibleBranch{Branch: BookingBranch{ID: 2, Name: "Филиал"}, Service: BookingService{ID: 8, Name: "Стрижка"}, Masters: masters}
	reply, slots := masterChoice(candidate, "", "", nil)
	if len(slots) != 0 || !strings.Contains(reply, "Анна") || strings.Contains(reply, "Другая услуга") || strings.Contains(reply, "0 ₽\n• Мария") {
		t.Fatal(reply)
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, slotOfferSpecPath, "TEST {master} {price}", "bot_prompts", "master_choice_price")
	if prompts, err := loadBotPrompts(sources); err != nil || prompts["master_choice_price"] != "TEST {master} {price}" {
		t.Fatal(err)
	}
	setSpecTestValue(t, sources, slotOfferSpecPath, "{master}", "bot_prompts", "master_choice_price")
	if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), "master_choice_price") {
		t.Fatal("missing price field accepted", err)
	}
}
