package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

type selectionCatalog struct {
	*appointmentLookupFixture
	rows []BookingAppointment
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

func TestCurrentServiceBeforeNearest(t *testing.T) {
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
		{"На педикюр я записана?", "", "Не нашла запись"},
		{"Всё в силе?", "", "19 декабря в 13:00"},
	} {
		model := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check",
			AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "general", ServiceFilter: tc.filter}}}
		turn := botRun(ctx, catalog, model, botState{}, tc.message, botID(), now, true)
		if !strings.Contains(turn.Reply, tc.want) {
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
		{"general", "", "", "Да, запись в силе.\nМаникюр · Second · 12 декабря в 11:00 · Анна", false},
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
			if tc.want == "" && turn.State.Step != "appointment_choice" || !strings.Contains(turn.Reply, tc.want) {
				t.Fatalf("step=%s reply=%q want=%q", turn.State.Step, turn.Reply, tc.want)
			}
		})
	}
}
