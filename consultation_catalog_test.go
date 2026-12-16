package main

import (
	"context"
	"errors"
	"maps"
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
		return botDecision{BranchIDs: m.decision.BranchIDs, MasterLevel: m.decision.MasterLevel, Consultation: m.decision.Consultation}, botUsage{}, nil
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

func TestConsultationUsesCurrentLevel(t *testing.T) {
	a, b, e := 1790., 2290., 2990.
	menu := []BookingService{
		{ID: 1, Name: "Женская стрижка", PriceMin: &a, PriceMax: &a},
		{ID: 2, Name: "Женская стрижка — Топ-мастер", PriceMin: &b, PriceMax: &b},
		{ID: 3, Name: "Женская стрижка — Мастер-эксперт", PriceMin: &e, PriceMax: &e},
	}
	c := &consultationFixture{menus: map[int64][]BookingService{1: menu, 2: menu[:2]}}
	prev := botState{Intent: "intent_booking_create", Branch: BookingBranch{ID: 1}, Service: menu[2]}
	prev.MasterLevel = "expert"
	for _, tc := range []struct {
		level string
		branch int64
		price string
	}{
		{"standard", 1, "1790"}, {"top", 1, "2290"}, {"expert", 1, "2990"}, {"expert", 2, ""},
	} {
		d := botDecision{Intent: "intent_consultation", BranchIDs: []int64{tc.branch}, MasterLevel: tc.level,
			ServiceID: 1, Consultation: botConsultation{PriceRequested: true}}
		turn := botRun(context.Background(), c, consultationModel{scriptedBotModel{decision: d}}, prev, "Сколько стоит?", botID(), time.Now(), false)
		if turn.State.MasterLevel != "expert" || turn.State.Service.ID != 3 {
			t.Fatal("consultation replaced booking", turn.State)
		}
		for _, price := range []string{"1790", "2290", "2990"} {
			if strings.Contains(turn.Reply, price+" ₽") != (price == tc.price) {
				t.Fatal(tc, turn.Reply)
			}
		}
	}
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

type mixedBookingModel struct{ scriptedBotModel }

func (m mixedBookingModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if in.State.Intent == "intent_consultation" {
		return (consultationModel{m.scriptedBotModel}).Extract(ctx, instruction, in)
	}
	return m.scriptedBotModel.Extract(ctx, instruction, in)
}

func TestBookingCatalogBeforeBranch(t *testing.T) {
	const service = "Маникюр с укреплением и покрытием"
	const message = "Я впервые, хочу записаться на маникюр с укреплением и покрытием 25 декабря. Сколько будет стоить?"
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	a, b := 2500., 2900.
	first := BookingService{ID: 1, Name: service, PriceMin: &a, PriceMax: &a, DurationSeconds: 5400}
	second := BookingService{ID: 2, Name: service, PriceMin: &b, PriceMax: &b, DurationSeconds: 5400}
	c := &consultationFixture{menus: map[int64][]BookingService{1: {first}, 2: {second}}}
	d := botDecision{Intent: "intent_booking_create", Secondary: []string{"intent_consultation"},
		RequestedService: service, Date: "2026-12-25", ChangeService: true, ServiceID: 1,
		Consultation: botConsultation{PriceRequested: true}}
	run := func() botTurn {
		c.read = nil
		return botRun(context.Background(), c, mixedBookingModel{scriptedBotModel{decision: d}},
			botState{RequestedService: "Педикюр"}, message, botID(), now, false)
	}
	turn := run()
	if !strings.HasPrefix(turn.Reply, "Тверская — "+service+" — 2500 ₽\nАрбат — "+service+" — 2900 ₽\n") ||
		!strings.Contains(turn.Reply, "?") || len(c.read) != 2 || turn.State.Step != "branch" ||
		turn.State.RequestedService != service || turn.State.Intent != d.Intent || turn.State.Date != d.Date ||
		turn.State.Service.ID != 0 || turn.State.Branch.ID != 0 {
		t.Fatalf("mixed booking: %+v", turn)
	}
	next := botRun(context.Background(), c, scriptedBotModel{decision: botDecision{
		Intent: d.Intent, BranchID: 1, ServiceID: 1,
	}}, turn.State, "На Тверской", botID(), now, false)
	if next.State.Date != d.Date || next.State.Service.ID != 1 || next.State.Branch.ID != 1 || len(next.State.Options) == 0 {
		t.Fatalf("lost booking: %+v", next)
	}
	c.menus[2] = []BookingService{first}
	if got := run(); strings.Count(got.Reply, "2500 ₽") != 1 || !strings.HasPrefix(got.Reply, service) {
		t.Fatal(got.Reply)
	}
	d.Consultation = botConsultation{DurationRequested: true}
	if got := run(); !strings.Contains(got.Reply, "90 мин.") || strings.Contains(got.Reply, "₽") {
		t.Fatal(got.Reply)
	}
	d.Consultation = botConsultation{PriceRequested: true}
	d.Secondary = nil
	if got := run(); len(c.read) != 2 || got.State.Step != "branch" || strings.Contains(got.Reply, "₽") ||
		!strings.Contains(got.Reply, "Тверская") || !strings.Contains(got.Reply, "Арбат") {
		t.Fatal("expected one availability check per branch without quoting prices", got.Reply, c.read)
	}
	d.Secondary = []string{"intent_consultation"}
	delete(c.menus, 2)
	failed := run()
	for _, event := range failed.Events {
		if event.Result == "error" && event.Reason == "catalog_unavailable" && failed.State.Handoff != nil && !strings.Contains(failed.Reply, "₽") {
			return
		}
	}
	t.Fatal("missing error without debug or partial quote", failed)
}

func TestBookingConsultationMatrix(t *testing.T) {
	sources := maps.Clone(activeSpecBundle.Sources)
	const key = "booking_consultation"
	for _, replacement := range []string{"schedule_supplied, service_unresolved, consultation_requested", "service_unresolved"} {
		sources[transitionSpecPath] = strings.Replace(activeSpecBundle.Sources[transitionSpecPath],
			"consultation_requested, service_unresolved", replacement, 1)
		bundle, err := compileSpecBundle(specBundle{Sources: sources})
		if replacement == "service_unresolved" {
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatal("missing consultation guard", err)
			}
			continue
		}
		facts := map[string]bool{"consultation_requested": true, "service_unresolved": true}
		if err != nil || selectBookingDecision(bundle.bookingDecisions[key], facts).Action != "continue_booking" {
			t.Fatal("matrix change ignored", err)
		}
	}
}
