package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type selectionCatalog struct {
	*appointmentLookupFixture
	rows []BookingAppointment
}

func TestUpcomingDetailsAndPhoneCheck(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	c := &selectionCatalog{&appointmentLookupFixture{}, []BookingAppointment{
		{BranchID: 1, StartAt: now.Add(9*time.Hour + 30*time.Minute), MasterName: "Елена"},
	}}
	m := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check", Date: "2026-12-14", Time: "18:20", BranchIDs: []int64{1},
		AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "general", MasterFilter: "Елена"}}}
	run := func(prev botState, msg string) botTurn { return botRun(ctx, c, m, prev, msg, botID(), now, false) }
	turn := run(botState{}, "Я записана на 18:20 к Елене?")
	if !strings.Contains(turn.Reply, "18:30") || turn.State.Step != "" {
		t.Fatal(turn.Reply)
	}
	m.decision.Time = "18:30"
	failed := botRun(ctx, c, nameMatchFixture{scriptedBotModel: m}, botState{}, "К Елене?", botID(), now, false)
	if !strings.Contains(failed.Reply, "Елена") || !slices.ContainsFunc(failed.Events, func(e botEvent) bool {
		return e.Result == "error" && e.Reason == "appointment_match_failed"
	}) {
		t.Fatal("missing verified details or match error with debug off")
	}
	c.rows = append(c.rows, BookingAppointment{BranchID: 2, StartAt: now.Add(2*time.Hour), MasterName: "Ольга"},
		BookingAppointment{BranchID: 1, StartAt: now.AddDate(2, 0, 0), MasterName: "Анна"})
	turn = run(botState{}, "Я записана на 18:30 к Елене?")
	if strings.Count(turn.Reply, "•") != 3 || strings.Index(turn.Reply, "Ольга") > strings.Index(turn.Reply, "Елена") ||
		!strings.Contains(turn.Reply, "Анна") || turn.State.Step != "" {
		t.Fatal(turn.Reply)
	}
	c.rows = nil
	turn = run(botState{}, "Я записана на 18:30 к Елене?")
	if turn.State.Step != "appointment_phone_check" || !strings.Contains(turn.Reply, "+7 999 *** 45 67") {
		t.Fatal(turn.Reply)
	}
	if run(turn.State, "да").State.Handoff == nil || run(turn.State, "нет").State.Step != "appointment_identity" {
		t.Fatal("phone clarification loop")
	}
}

func (c *selectionCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "First", TimeZone: "UTC"}, {ID: 2, Name: "Second", TimeZone: "UTC"}}, nil
}

func (c *selectionCatalog) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	var result []BookingAppointment
	for _, row := range c.rows {
		if row.BranchID == q.BranchID {
			result = append(result, row)
		}
	}
	return result, nil
}

type masterComparisonCatalog struct {
	*selectionCatalog
	visits []BookingAppointment
	history []BookingClientQuery
	historyErr error
}

func (c *masterComparisonCatalog) GetVisitHistory(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	c.history = append(c.history, q)
	return c.visits, c.historyErr
}

func TestAssignedMasterQuestion(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	const message = "Подскажите а какой мастер у меня будет?тот который был 11 декабря?"
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	ctx = context.WithValue(ctx, dialogPreviewContextKey{}, []dialogPreviewLine{
		{"operator", "2890, записала вас на 16:00"}, {"client", "Спасибо"},
	})
	current := BookingAppointment{BranchID: 2, MasterID: 6, MasterName: "Валерия", StartAt: now.AddDate(0, 0, 16)}
	past := BookingAppointment{BranchID: 2, MasterID: 9, MasterName: "Ирина", Attendance: 1, StartAt: now.AddDate(0, 0, -3)}
	c := &masterComparisonCatalog{selectionCatalog: &selectionCatalog{&appointmentLookupFixture{}, []BookingAppointment{current}}, visits: []BookingAppointment{past}}
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", Secondary: []string{"intent_consultation"},
		AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "master"}}}
	run := func() botTurn { return botRun(ctx, c, model, botState{}, message, botID(), now, true) }
	turn := run()
	if turn.Intent != "intent_appointment_check" || !strings.Contains(turn.Reply, "Валерия") ||
		!strings.Contains(turn.Reply, "11 декабря — Ирина") || len(c.history) != 2 {
		t.Fatalf("comparison: %s %s %+v", turn.Intent, turn.Reply, c.history)
	}
	for _, query := range c.history {
		if query.DateFrom != "2026-12-11" || query.DateTo != query.DateFrom {
			t.Fatal("wrong comparison date")
		}
	}
	model.decision.Date = "2026-12-11"
	c.visits[0].MasterID, c.visits[0].MasterName = 6, "Валерия"
	if got := run().Reply; !strings.Contains(got, "Да, тот же мастер") {
		t.Fatal(got)
	}
	c.visits = append(c.visits, past)
	if got := run().Reply; !strings.Contains(got, "Не удалось уточнить") || strings.Contains(got, "Ирина") {
		t.Fatal(got)
	}
	c.historyErr = context.DeadlineExceeded
	failed := run()
	if !strings.Contains(failed.Reply, "Валерия") || !slices.ContainsFunc(failed.Events, func(e botEvent) bool {
		return e.Component == "visit-history-read" && e.Result == "error"
	}) {
		t.Fatal("missing current master or history error")
	}
	c.history = nil
	model.decision.AppointmentRequest.Mode = "unsupported"
	if run().State.Handoff == nil || len(c.history) != 0 {
		t.Fatal("unsupported lookup must not disclose visit history")
	}
	for _, other := range []string{"Запишите к тому мастеру, который был 11 декабря", "Какой мастер будет свободен?", "К кому я записана? Хочу поменять мастера"} {
		if assignedMasterQuestion(other) {
			t.Fatal(other)
		}
	}
}

func TestRememberedBranchMustBeUnique(t *testing.T) {
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Branch": {Value: "Говорова 50/1"}})
	branches := []BookingBranch{{ID: 1, Name: "Barbie Studio на Говорова, 50/1"}, {ID: 2, Name: "Гоголя 33"}}
	if id, _ := rememberedBranch(ctx, branches); id != 1 {
		t.Fatal(id)
	}
	branches[1].Address = "Говорова 50/1"
	if id, _ := rememberedBranch(ctx, branches); id != 0 {
		t.Fatal("ambiguous address")
	}
}

func TestCurrentServiceDoesNotHideOtherVisits(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	catalog := &selectionCatalog{&appointmentLookupFixture{}, []BookingAppointment{
		{BranchID: 1, StartAt: time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), Services: []BookingService{{Name: "Женская стрижка — Мастер-эксперт"}}},
		{BranchID: 2, StartAt: time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC), Services: []BookingService{{Name: "Маникюр + гель-лак + укрепление гелем — Топ-мастер"}}},
	}}
	for _, tc := range []struct{ message, filter, want string }{
		{"Здравствуйте! На маникюр я записана?)", "", "21 декабря в 10:30"},
		{"Запись в силе?", "маникюр", "21 декабря в 10:30"},
		{"А на стрижку?", "", "19 декабря в 13:00"},
		{"На педикюр я записана?", "", "19 декабря в 13:00"},
		{"Всё в силе?", "", "19 декабря в 13:00"},
	} {
		model := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check",
			AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "general", ServiceFilter: tc.filter}}}
		turn := botRun(ctx, catalog, model, botState{}, tc.message, botID(), now, true)
		if !strings.Contains(turn.Reply, tc.want) || !strings.Contains(turn.Reply, "19 декабря") || !strings.Contains(turn.Reply, "21 декабря") {
			t.Fatalf("%s: %q, want %q", tc.message, turn.Reply, tc.want)
		}
	}
}

func TestCurrentAppointmentSelection(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	for _, tc := range []struct {
		fact, date, clock, want string
		tie bool
	}{
		{"general", "", "", "Маникюр · Second · 12 декабря в 11:00 · Анна", false},
		{"time", "", "", "11:00", false},
		{"branch", "", "", "Second", false},
		{"master", "", "", "Анна", false},
		{"service", "", "", "Маникюр", false},
		{"master", "2026-12-13", "", "Юлия", false},
		{"master", "", "14:00", "Юлия", false},
		{"master", "", "", "", true},
		{"list", "", "", "", false},
	} {
		t.Run(tc.fact+tc.date+tc.clock, func(t *testing.T) {
			catalog := &selectionCatalog{&appointmentLookupFixture{}, []BookingAppointment{
				{ID: 1, BranchID: 1, StartAt: now.Add(29*time.Hour), MasterName: "Юлия"},
				{ID: 2, BranchID: 1, StartAt: now.Add(-time.Hour)},
				{ID: 3, BranchID: 1, StartAt: now.Add(time.Hour), Attendance: -1},
				{ID: 4, BranchID: 2, StartAt: now.Add(2*time.Hour), MasterName: "Анна", Services: []BookingService{{Name: "Маникюр"}}},
			}}
			if tc.tie {
				catalog.rows[0].StartAt = catalog.rows[3].StartAt
			}
			model := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check", Date: tc.date, Time: tc.clock,
				AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: tc.fact}}}
			turn := botRun(ctx, catalog, model, botState{}, "Моя запись?", botID(), now, true)
			if turn.State.Step != "" || !strings.Contains(turn.Reply, tc.want) ||
				strings.Count(turn.Reply, "•") != 2 || !strings.Contains(turn.Reply, "Анна") || !strings.Contains(turn.Reply, "Юлия") {
				t.Fatalf("step=%s reply=%q want=%q", turn.State.Step, turn.Reply, tc.want)
			}
		})
	}
}
