package main

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

type volumeCatalog struct{ sakkoCatalog }

func (volumeCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return []BookingService{{ID: 11, Name: "Наращивание ресниц 2,5D"}, {ID: 12, Name: "Наращивание 2,5D — Топ-мастер"}, {ID: 13, Name: "Классическое наращивание ресниц 1D"}}, nil
}

func (volumeCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна", ServiceIDs: []int64{12}}}, nil
}

func (volumeCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	start, err := time.ParseInLocation(time.DateTime, q.Date+" 19:20:00", organizationLocation(ctx))
	return []BookingSlot{{q.BranchID, q.ServiceID, 1, start, start.Add(time.Hour)}}, err
}

func TestVolumeMemoryContinuation(t *testing.T) {
	facts := conversationFacts{"Service": {Value: "наращивание ресниц 2.5д"}, "Master": {Value: "Анна"}}
	normalizeServiceFact(facts)
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, facts)
	d := botDecision{BranchIDs: []int64{2}, ResumeBooking: true, RequestedService: "наращивание ресниц", After: "19:00", AfterExclusive: true, Date: "2026-12-17"}
	m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
	turn := botRun(ctx, volumeCatalog{}, m, botState{}, "После 19", botID(), time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC), true)
	if len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != 12 || turn.State.Options[0].BranchID != 2 {
		t.Fatalf("step %s, service %v, options %v, reply %q", turn.State.Step, turn.State.Service, turn.State.Options, turn.Reply)
	}
	for _, change := range []botDecision{{RequestedService: "наращивание ресниц", ChangeService: true}, {RequestedService: "наращивание ресниц 3D"}, {RequestedService: "маникюр"}} {
		want := change.RequestedService
		memoryDefaults(ctx, &change)
		if change.RequestedService != want {
			t.Fatal(change.RequestedService)
		}
	}
}

func TestCachedServiceBinding(t *testing.T) {
	f := memoryFact{Source: "1", Value: "услуга"}
	m := memoryResult{digest: "snapshot", After: conversationFacts{"Service": f, "Branch": {BranchID: 2}}}
	f.CatalogID, f.CatalogName, f.BranchID = 12, "вариант", 2
	if !m.canBindService("Service", f) || m.canBindService("Master", f) {
		t.Fatal("wrong field")
	}
	db, err := sql.Open("pgx", "")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := (memoryRequest{db: db}).saveCatalogFact(context.Background(), m, "Service", f); err == nil || m.After["Service"].CatalogID != 0 {
		t.Fatal("failed cache update")
	}
	f.BranchID = 1
	if m.canBindService("Service", f) {
		t.Fatal("wrong branch")
	}
	f.BranchID = 2
	m.After["Service"] = f
	f.CatalogID++
	if m.canBindService("Service", f) {
		t.Fatal("overwriting existing ID")
	}
}
