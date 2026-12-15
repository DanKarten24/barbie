package main

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestAutomaticVisitBranch(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	base := context.WithValue(context.Background(), botPhoneContextKey{}, "79991234567")
	run := func(ctx context.Context, d botDecision, fail bool) (botTurn, int) {
		c := visitContextCatalog{appointmentLookupFixture: &appointmentLookupFixture{}, fail: fail}
		d.Intent, d.RequestedService, d.ServiceID = "intent_booking_create", "маникюр", 1
		turn := botRun(ctx, c, scriptedBotModel{decision: d}, botState{}, "Хочу на маникюр", botID(), now, false)
		return turn, c.calls
	}
	if turn, calls := run(base, botDecision{}, false); calls != 2 || turn.State.Branch.ID != 2 || !turn.State.BranchFromVisit {
		t.Fatalf("default branch=%d reads=%d", turn.State.Branch.ID, calls)
	}
	if turn, calls := run(base, botDecision{BranchID: 1}, false); calls != 0 || turn.State.Branch.ID != 1 {
		t.Fatal("explicit choice must win")
	}
	if turn, _ := run(base, botDecision{}, true); turn.State.Branch.ID != 0 || !slices.ContainsFunc(turn.Events, func(e botEvent) bool {
		return e.Component == "visit-history-read" && e.Result == "error" && e.Reason != ""
	}) {
		t.Fatal("failed lookup must be logged even with debug off")
	}
	for _, d := range []botDecision{{BranchUnclear: true}, {RequestedMaster: "Ольга"}} {
		if _, calls := run(base, d, false); calls != 0 {
			t.Fatal("must not override a location correction or master preference")
		}
	}
	other := context.WithValue(base, memoryFactsKey{}, conversationFacts{"OtherRecipient": {Value: "да"}})
	for _, ctx := range []context.Context{context.Background(), other} {
		if turn, calls := run(ctx, botDecision{}, false); calls != 0 || turn.State.Branch.ID != 0 {
			t.Fatal("must not use sender history for unknown identity or someone else")
		}
	}
}

func TestAutomaticVisitLaterMaster(t *testing.T) {
	previous := botState{Intent: "intent_booking_create", Branch: BookingBranch{ID: 2}}
	previous.BranchFromVisit = true
	model := scriptedBotModel{decision: botDecision{Intent: previous.Intent, RequestedMaster: "Ольга"}}
	turn := botRun(context.Background(), staffCatalog{}, model, previous, "К Ольге", botID(), time.Now(), false)
	if turn.State.Branch.ID != 1 || turn.State.BranchFromVisit {
		t.Fatal("master choice should override an inferred branch")
	}
}

func TestAutomaticVisitMemory(t *testing.T) {
	branches, _ := (botFixture{}).GetBranches(context.Background())
	facts := conversationFacts{"Branch": {Value: shortBranchName(branches[0].Name), Source: "visit:1"}}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, facts)
	if id, _ := rememberedBranch(ctx, branches); id != 0 {
		t.Fatal("a visit is not an explicit branch choice")
	}
	input := memoryInput{Previous: facts, New: []memoryLine{{ID: "2", Role: "client", Text: "К Ольге"}}}
	for _, change := range []memoryChange{{"Master", "Ольга", "2"}, {"OtherRecipient", "да", "2"}} {
		next, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{change}})
		if err != nil || next["Branch"].Value != "" {
			t.Fatal("inferred branch survived a conflicting preference")
		}
	}
}
