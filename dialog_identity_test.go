package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type identityCatalog struct {
	*appointmentLookupFixture
	empty bool
	fail  bool
}

func (a *identityCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Первый"}, {ID: 2, Name: "Второй"}}, nil
}

func (a *identityCatalog) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	a.calls++
	if a.fail {
		return nil, bookingError(BookingUnavailable)
	}
	if q.BranchID != 2 || a.empty || q.Phone != "79991234567" {
		return nil, nil
	}
	return []BookingAppointment{a.appointment}, nil
}

func TestDialogIdentityLookup(t *testing.T) {
	now := time.Now()
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_appointment_check", AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: "branch"}}}
	for _, tc := range []struct {
		name, source, message string
		empty, fail           bool
		calls                 int
		want                  string
	}{
		{"automatic", "umnico", "Когда запись?", false, false, 2, "Второй"},
		{"confirmed", "confirmed", "Когда запись?", false, false, 2, "Второй"},
		{"missing", "", "Когда запись?", false, false, 0, "ask"},
		{"conflict", "conflict", "Когда запись?", false, false, 0, "ask"},
		{"multiple", "umnico", "79991234567 или 79990000000", false, false, 0, "ask"},
		{"alternate", "umnico", "79991234567", false, false, 2, "Второй"},
		{"empty", "umnico", "Когда запись?", true, false, 2, "ask"},
		{"failed", "umnico", "Когда запись?", false, true, 1, "handoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", tc.message, false)
			ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) {
				if tc.name == "alternate" || tc.name == "multiple" {
					t.Fatal("unexpected fallback")
				}
				if tc.source == "" || tc.source == "conflict" {
					return "", tc.source
				}
				return "79991234567", tc.source
			}
			catalog := &identityCatalog{appointmentLookupFixture: &appointmentLookupFixture{appointment: BookingAppointment{BranchID: 2, StartAt: now.Add(time.Hour)}}, empty: tc.empty, fail: tc.fail}
			turn := pilotRun(ctx, catalog, model, pilotState{}, modelText(tc.message), pilotID(), now, true)
			if tc.empty && turn.Reply != pilotPrompt("appointment_alternate_phone_question") {
				t.Error("expected an alternate phone question after an empty profile lookup")
			}
			got := turn.Reply
			if turn.State.Handoff != nil {
				got = "handoff"
			} else if turn.State.Step == "appointment_identity" {
				got = "ask"
			}
			if got != tc.want || catalog.calls != tc.calls {
				t.Errorf("got %q calls %d", got, catalog.calls)
			}
			raw, _ := json.Marshal(turn)
			if strings.Contains(string(raw), "79991234567") {
				t.Error("phone leaked into turn")
			}
		})
	}
}
