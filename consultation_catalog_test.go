package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type consultationFixture struct {
	botFixture
	menus map[int64][]BookingService
	read  []int64
}

func (c *consultationFixture) GetServices(_ context.Context, id int64) ([]BookingService, error) {
	c.read = append(c.read, id)
	menu, ok := c.menus[id]
	if !ok {
		return nil, errors.New("catalog unavailable")
	}
	return menu, nil
}

type consultationModel struct{ scriptedBotModel }

func (m consultationModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botServiceInformationInstruction {
		return botDecision{BranchIDs: m.decision.BranchIDs, Consultation: m.decision.Consultation}, botUsage{}, nil
	}
	return botDecision{ServiceID: m.decision.ServiceID, CandidateIDs: m.decision.CandidateIDs}, botUsage{}, nil
}

func TestNetworkConsultation(t *testing.T) {
	a, b, cost := 890., 1190., 1490.
	first := BookingService{ID: 10, Name: "Коррекция формы", PriceMin: &a, PriceMax: &a, DurationSeconds: 1800}
	second := BookingService{ID: 11, Name: "С прореживанием", PriceMin: &b, PriceMax: &b}
	other := first
	other.ID = 12
	c := &consultationFixture{menus: map[int64][]BookingService{1: {first, second}, 2: {other}}}
	d := botDecision{Intent: "intent_consultation", Consultation: botConsultation{PriceRequested: true}, ServiceID: 10}
	ctx := context.Background()
	run := func() botTurn {
		c.read = nil
		return botRun(ctx, c, consultationModel{scriptedBotModel{decision: d}}, botState{}, "Какие цены?", botID(), time.Now(), false)
	}
	if turn := run(); turn.Reply != "Коррекция формы — 890 ₽" || len(c.read) != 2 || turn.ReplyActionLabel() != "Сообщить стоимость" {
		t.Fatal(turn.Reply, c.read)
	}
	other.PriceMin, other.PriceMax = &cost, &cost
	c.menus[2] = []BookingService{other}
	d.ServiceID, d.CandidateIDs = 0, []int64{10, 11}
	d.Consultation.EligibilityRequested = true
	turn := run()
	for _, s := range []string{"Тверская — Коррекция формы — 890 ₽", "Арбат — Коррекция формы — 1490 ₽", "Тверская — С прореживанием — 1190 ₽", "администратора"} {
		if !strings.Contains(turn.Reply, s) {
			t.Fatal(turn.Reply)
		}
	}
	d.Consultation = botConsultation{DurationRequested: true}
	d.CandidateIDs = nil
	d.ServiceID = 10
	if turn = run(); turn.Reply != "Коррекция формы — 30 мин." {
		t.Fatal(turn.Reply)
	}
	ctx = context.WithValue(ctx, memoryFactsKey{}, conversationFacts{"Branch": {Value: "Арбат"}})
	d.ServiceID = 12
	if turn = run(); len(c.read) != 1 || c.read[0] != 2 || turn.Reply != "Арбат — Коррекция формы — 30 мин." {
		t.Fatal(turn.Reply, c.read)
	}
	d.BranchIDs = []int64{1}
	d.ServiceID = 10
	if turn = run(); len(c.read) != 1 || c.read[0] != 1 {
		t.Fatal(turn.Reply, c.read)
	}
	ctx = context.Background()
	d.BranchIDs = nil
	delete(c.menus, 2)
	turn = run()
	for _, e := range turn.Events {
		if e.Component == "service-catalog-read" && e.Result == "error" && turn.State.Handoff != nil {
			return
		}
	}
	t.Fatal("partial catalog treated as complete")
}

func TestConsultationIDs(t *testing.T) {
	var c consultationCatalog
	c.add(BookingBranch{ID: 1}, []BookingService{{ID: 1, Name: "A"}})
	c.add(BookingBranch{ID: 2}, []BookingService{{ID: 1, Name: "B"}})
	if len(c.options) != 2 || c.options[0].ID == c.options[1].ID {
		t.Fatal("colliding local IDs")
	}
	in := botModelInput{State: botState{Intent: "intent_consultation"}, Services: c.options}
	for _, ids := range [][]int64{{1, 1}, {555}} {
		if botValidate(in, botDecision{Intent: in.State.Intent, CandidateIDs: ids}) == nil {
			t.Fatal(ids)
		}
	}
}
