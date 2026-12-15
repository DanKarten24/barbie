package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type returningCatalog struct {
	*appointmentLookupFixture
	both bool
}

func (c returningCatalog) branchStaff(_ context.Context, b BookingBranch) ([]BookingMaster, error) {
	if b.ID == 1 && !c.both {
		return nil, nil
	}
	return []BookingMaster{{ID: 1, Name: "Екатерина Е. ТОП-мастер", ServiceIDs: []int64{1}}}, nil
}

func (c returningCatalog) GetMasters(ctx context.Context, id, service int64) ([]BookingMaster, error) {
	return c.branchStaff(ctx, BookingBranch{ID: id})
}

func (c returningCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return []BookingService{{ID: 1, Name: "Мужская стрижка — Топ-мастер"}}, nil
}

func (c returningCatalog) GetVisitHistory(ctx context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	c.calls++
	services, _ := c.GetServices(ctx, q.BranchID)
	return []BookingAppointment{{BranchID: 2, MasterID: 1, Attendance: 1, StartAt: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC), Services: services}}, nil
}

func (c returningCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	return c.botFixture.SearchAvailableSlots(ctx, q)
}

func TestReturningStaffBooking(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	ctx := context.WithValue(context.Background(), botPhoneContextKey{}, "79991234567")
	c := returningCatalog{appointmentLookupFixture: &appointmentLookupFixture{}}
	d := botDecision{Intent: "intent_booking_create", RequestedMaster: "Екатерина Е", RequestedService: "стрижка", Date: "2026-12-22"}
	run := func(ctx context.Context) botTurn {
		c.calls = 0
		return botRun(ctx, c, scriptedBotModel{decision: d}, botState{}, "На стрижку 22 декабря к Екатерине Е", botID(), time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), false)
	}
	if turn := run(ctx); turn.State.Branch.ID != 2 || turn.State.RequestedService != "мужская стрижка" || len(turn.State.Options) == 0 {
		t.Fatalf("single location: %+v %s", turn.State, turn.Reply)
	}
	c.both = true
	if turn := run(ctx); turn.State.Step != "branch" || !strings.Contains(turn.Reply, "Арбат") || !strings.Contains(turn.Reply, "прошлой") {
		t.Fatalf("ambiguous location: %s %s", turn.State.Step, turn.Reply)
	}
	other := context.WithValue(ctx, memoryFactsKey{}, conversationFacts{"OtherRecipient": {Value: "да"}})
	if turn := run(other); c.calls != 0 || strings.Contains(turn.Reply, "прошлой") {
		t.Fatal("sender history used for another recipient")
	}
	sources := maps.Clone(previous.Sources)
	setSpecTestValue(t, sources, routerSpecPath, false, "bot_dialog_policy", "named_master_history")
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	if turn := run(ctx); c.calls != 0 || slices.ContainsFunc(turn.Events, func(e botEvent) bool { return e.Component == "confirmation-history" }) {
		t.Fatal("disabled policy ignored")
	}
	setSpecTestValue(t, sources, routerSpecPath, nil, "bot_dialog_policy", "named_master_history")
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "named_master_history") {
		t.Fatalf("missing policy: %v", err)
	}
}
