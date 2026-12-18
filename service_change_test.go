package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestExistingServiceChange(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", "79991234567", false)
	ctx = context.WithValue(ctx, memoryFactsKey{}, conversationFacts{"Branch": {Value: "First", Source: "visit:1", SentAt: now}})
	current := BookingAppointment{BranchID: 2, StartAt: now.Add(time.Hour), MasterName: "Анна", Services: []BookingService{{Name: "Френч"}}}
	c := &masterComparisonCatalog{selectionCatalog: &selectionCatalog{&appointmentLookupFixture{}, []BookingAppointment{current}}}
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "general", MutationSupported: true, ServiceChange: "однотонное тёмно-коричневое покрытие"}}}
	run := func() botTurn {
		return botRun(ctx, c, model, botState{}, "Здравствуйте! Я могу поменять запись с френчем на запись с однотонным покрытием (темно коричневый)?", botID(), now, true)
	}
	turn := run()
	if turn.State.Handoff == nil || turn.State.Branch.ID != 2 || len(turn.Messages()) != 0 || !strings.Contains(turn.HandoffReason(), "13:00") || len(c.history) != 0 {
		t.Fatalf("wrong record: %+v", turn)
	}
	for _, part := range []string{"Анна", "Френч", "Second", "тёмно-коричневое"} {
		if !strings.Contains(turn.State.Handoff.Summary, part) {
			t.Fatal(turn.State.Handoff.Summary)
		}
	}
	c.rows = append(c.rows, BookingAppointment{BranchID: 1, StartAt: now.Add(2 * time.Hour)})
	if turn = run(); turn.State.Step != "appointment_choice" {
		t.Fatal(turn.State.Step)
	}
	model.decision.Time = "13:00"
	if turn = run(); turn.State.Branch.ID != 2 || turn.State.Handoff == nil {
		t.Fatal("time selection failed")
	}
	c.rows = nil
	if turn = run(); strings.Contains(turn.Reply, "Вижу") || len(c.history) > 0 {
		t.Fatal("missing record")
	}
	if botPattern("existing_service_change").MatchString("Можно поменять покрытие в предложенном варианте?") {
		t.Fatal("unfinished booking")
	}
}
