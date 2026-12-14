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

func TestCurrentAppointmentSelection(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	for _, tc := range []struct {
		fact, date, clock, want string
		tie bool
	}{
		{"general", "", "", "12.12.2026 в 11:00 в силе", false},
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
			model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_appointment_check", Date: tc.date, Time: tc.clock,
				AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: tc.fact}}}
			turn := pilotRun(ctx, catalog, model, pilotState{}, "Моя запись?", pilotID(), now, true)
			if tc.want == "" && turn.State.Step != "appointment_choice" || !strings.Contains(turn.Reply, tc.want) {
				t.Fatalf("step=%s reply=%q want=%q", turn.State.Step, turn.Reply, tc.want)
			}
		})
	}
}
