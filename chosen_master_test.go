package main

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"
)

type chosenStaffCatalog struct {
	botFixture
	missing, empty bool
	queries        []BookingSlotQuery
}

func (c *chosenStaffCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	staff := []BookingMaster{{ID: 2, Name: "Анна В."}}
	if !c.missing {
		staff = append(staff, BookingMaster{ID: 1, Name: "Екатерина Е."})
	}
	return staff, nil
}
func (c *chosenStaffCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.queries = append(c.queries, q)
	slots, err := c.botFixture.SearchAvailableSlots(ctx, q)
	if err != nil {
		return nil, err
	}
	slots[1].MasterID = 2
	if c.empty {
		return slots[1:], nil
	}
	return slots, nil
}

type chosenStaffModel struct{ scriptedBotModel }

func (m chosenStaffModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	switch instruction {
	case botBranchInstruction:
		return m.decision, botUsage{}, nil
	case botServiceInstruction:
		return botDecision{ServiceID: 1}, botUsage{}, nil
	default:
		return botDecision{MasterID: 2, Time: m.decision.Time}, botUsage{}, nil
	}
}
func TestKeepChosenMaster(t *testing.T) {
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	c := &chosenStaffCatalog{}
	m := chosenStaffModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, RequestedService: "маникюр", RequestedMaster: "Екатерина Е"}}}
	run := func(previous botState) botTurn {
		c.queries = nil
		return botRun(context.Background(), c, m, previous, "Мне желательно вечером", botID(), now, true)
	}
	for _, flex := range []bool{false, true} {
		m.decision.Date = "2026-12-27"
		if flex {
			m.decision.Date = ""
			m.decision.DateFrom = "2026-12-27"
			m.decision.DateTo = "2026-12-28"
		}
		m.decision.Time = ""
		c.missing = true
		turn := run(botState{})
		if len(c.queries) != 0 || turn.State.Step != "service" || !strings.Contains(turn.Reply, "Екатерина Е") || strings.Contains(turn.Reply, "друг") || strings.Contains(turn.Reply, "время") {
			t.Fatalf("unverified rejection %v: %s %s", flex, turn.State.Step, turn.Reply)
		}
		c.missing = false
		c.empty = false
		m.decision.Time = "19:00"
		turn = run(botState{})
		if len(turn.State.Options) == 0 || turn.State.Options[0].MasterID != 1 || !strings.Contains(turn.Reply, "18:30") {
			t.Fatalf("nearby %v: %s %+v", flex, turn.Reply, c.queries)
		}
		for _, q := range c.queries {
			if q.MasterID != 1 {
				t.Fatal(q)
			}
		}
		c.empty = true
		m.decision.Time = ""
		turn = run(botState{})
		if len(c.queries) == 0 || flex && len(c.queries) != 2 || turn.State.RequestedMaster != "Екатерина Е" || !strings.Contains(turn.Reply, "другие даты") || !strings.Contains(turn.Reply, "других мастеров") {
			t.Fatalf("empty %v: %s %+v", flex, turn.Reply, c.queries)
		}
		m.decision.RequestedMaster = ""
		m.decision.Alternative = true
		again := run(turn.State)
		if again.State.RequestedMaster != "Екатерина Е" || len(c.queries) == 0 || c.queries[0].MasterID != 1 {
			t.Fatal("lost master on follow-up", again.Reply, c.queries)
		}
		m.decision.Alternative = false
		m.decision.AnyMaster = true
		any := run(turn.State)
		if any.State.RequestedMaster != "" || len(any.State.Options) == 0 || any.State.Options[0].MasterID != 2 {
			t.Fatal("explicit release failed", flex, any.State.Step, any.State.RequestedMaster, any.Reply, c.queries, any.State.Options)
		}
		m.decision.AnyMaster = false
		m.decision.RequestedMaster = "Екатерина Е"
	}
}
func TestChosenMasterPrompts(t *testing.T) {
	for _, key := range []string{"named_master_service", "named_master_empty"} {
		src := maps.Clone(activeSpecBundle.Sources)
		old := strings.TrimSpace(botPrompt(key))
		src[slotOfferSpecPath] = strings.Replace(src[slotOfferSpecPath], old, "Проверка {master}", 1)
		prompts, err := loadBotPrompts(src)
		if err != nil || !strings.Contains(prompts[key], "Проверка") {
			t.Fatal(key, err)
		}
		src[slotOfferSpecPath] = strings.Replace(src[slotOfferSpecPath], "Проверка {master}", "Проверка", 1)
		if _, err = loadBotPrompts(src); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}

type otherServiceCatalog struct{ chosenStaffCatalog }

func (*otherServiceCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return []BookingService{{ID: 1, Name: "Уход за волосами"}}, nil
}

func TestNamedMasterNearestDifferentService(t *testing.T) {
	c := &otherServiceCatalog{}
	m := chosenStaffModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{1}, RequestedService: "Уход за волосами", RequestedMaster: "Марина К", Nearest: true, Wishes: "желательно вечером"}}}
	turn := botRun(context.Background(), c, m, botState{}, "Какие ещё дни есть?", botID(), time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC), false)
	if turn.State.RequestedMaster != "Марина К" || turn.State.Step != "service" || !strings.Contains(turn.Reply, "Марина К") || len(c.queries) != 0 || turn.ReplyActionLabel() != "Уточнить услугу" {
		t.Fatal(turn.Reply, turn.State.Step, c.queries)
	}
}
