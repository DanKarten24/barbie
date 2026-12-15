package main

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

type memoryBranchFixture struct{ botFixture }

func (memoryBranchFixture) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Barbie Studio на Сакко 16", Address: "переулок Сакко 16", TimeZone: "Asia/Tomsk"}, {ID: 2, Name: "Barbie Studio на Гоголя 33", TimeZone: "Asia/Tomsk"}, {ID: 3, Name: "Говорова 50/1"}}, nil
}

func TestCanonicalBranchMemory(t *testing.T) {
	catalog := memoryBranchFixture{}
	branches, _ := catalog.GetBranches(context.Background())
	facts := conversationFacts{}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, facts)
	for name, want := range map[string]int64{"Сакко": 1, "на Сакко": 1, "пер. Сакко, 16": 1, "Гоголя": 2, "Говорова": 3, "Сакко 17": 0, "Сак": 0, "16": 0, "Говорова 50": 0} {
		facts["Branch"] = memoryFact{Value: name, Source: "3449"}
		if id, _ := rememberedBranch(ctx, branches); id != want {
			t.Errorf("%s: %d", name, id)
		}
	}
	facts["Branch"] = memoryFact{Value: "Сакко", Source: "3449"}
	turn := botRun(ctx, catalog, scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", RequestedService: "снятие", Date: "2026-12-26"}}, botState{}, "Снятие 26 декабря", botID(), time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), true)
	if turn.State.Branch.ID != 1 || turn.State.Step == "branch" {
		t.Fatal(turn.State.Step, turn.State.Branch)
	}
	branches = append(branches, BookingBranch{ID: 4, Name: "Сакко 18"})
	if id, _ := rememberedBranch(ctx, branches); id != 0 {
		t.Fatal("ambiguous street")
	}
	facts["Branch"] = memoryFact{Value: "Сакко 16", BranchID: 1}
	branches[0].Name = "Новый адрес"
	if id, _ := rememberedBranch(ctx, branches); id != 1 {
		t.Fatal("rename")
	}
	if id, _ := rememberedBranch(ctx, branches[1:]); id != 0 {
		t.Fatal("removed branch")
	}
}

func TestCanonicalPreferences(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	facts, err := applyMemoryPatch(memoryInput{ClientName: "Анна", New: []memoryLine{{"1", "client", "Да", now}}}, memoryPatch{Set: []memoryChange{{"Level", "ТОП-мастер", "1"}, {"Schedule", "2026-12-26 в 9:30", "1"}, {"Wishes", "у   окна", "1"}, {"OtherRecipient", "Да", "1"}}})
	if err != nil || facts["Schedule"].Value != "2026-12-26 09:30" || facts["OtherRecipient"].Value != "да" {
		t.Fatal(facts, err)
	}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, facts)
	d := botDecision{}
	memoryDefaults(ctx, &d)
	if d.MasterLevel != "top" || d.Wishes != "у окна" {
		t.Fatal(d)
	}
	if day, clock := rememberedSchedule(ctx, now); day != "2026-12-26" || clock != "09:30" {
		t.Fatal(day, clock)
	}
	for _, s := range []string{"2026-12-26 после 14:00", "2026-12-26 или 2026-12-27", "2026-12-14", "2026-12-32"} {
		facts["Schedule"] = memoryFact{Value: s}
		if day, _ := rememberedSchedule(ctx, now); day != "" {
			t.Fatal(s)
		}
	}
	f := memoryFact{Value: "снятие", BranchID: 1, CatalogID: 42, CatalogName: "Снятие покрытия"}
	services := []BookingService{{ID: 42, Name: f.CatalogName}}
	if rememberedServiceID(f, 1, services) != 42 || rememberedServiceID(f, 2, services) != 0 {
		t.Fatal("wrong service scope")
	}
	services[0].Name = "Другая услуга"
	if rememberedServiceID(f, 1, services) != 0 {
		t.Fatal("stale service")
	}
	masters := []BookingMaster{{ID: 1, Name: "Анна Иванова"}, {ID: 2, Name: "Анна Петрова"}}
	f = memoryFact{Value: "Анна"}
	if uniqueMemoryMaster(f, 1, masters).ID != 0 || uniqueMemoryMaster(f, 1, masters[:1]).ID != 1 {
		t.Fatal("ambiguous master")
	}
}

func TestCatalogMemoryNoBackfill(t *testing.T) {
	r := memoryRequest{}
	m := memoryResult{After: conversationFacts{"Branch": {Value: "Сакко"}}}
	if err := r.saveCatalogFact(context.Background(), m, "Branch", memoryFact{Value: "Сакко 16", BranchID: 1}); err != nil || m.After["Branch"].BranchID != 0 {
		t.Fatal("old memory changed")
	}
}

func TestCatalogSaveFailure(t *testing.T) {
	db, err := sql.Open("pgx", "")
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	r := memoryRequest{db: db}
	m := memoryResult{Processed: 1, After: conversationFacts{"Branch": {Value: "Сакко", Source: "1"}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = r.saveCatalogFact(ctx, m, "Branch", memoryFact{Value: "Сакко 16", BranchID: 1})
	if err == nil || m.After["Branch"].BranchID != 0 {
		t.Fatal("failed write changed memory")
	}
}

func TestCatalogCorrection(t *testing.T) {
	old := conversationFacts{"Service": {Value: "снятие", CatalogID: 42, BranchID: 1}, "Master": {Value: "Анна", CatalogID: 7, BranchID: 1}}
	next, err := applyMemoryPatch(memoryInput{Previous: old, New: []memoryLine{{"1", "client", "на Гоголя", time.Now()}}}, memoryPatch{Set: []memoryChange{{"Branch", "Гоголя", "1"}}})
	if err != nil || next["Service"].CatalogID != 0 || next["Master"].CatalogID != 0 || next["Master"].Value != "Анна" {
		t.Fatal(next, err)
	}
}
