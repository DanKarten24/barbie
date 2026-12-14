package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

type staffCatalog struct {
	pilotFixture
	other []BookingMaster
	fail  bool
}

func (c staffCatalog) branchStaff(_ context.Context, branch BookingBranch) ([]BookingMaster, error) {
	if branch.ID == 1 {
		return []BookingMaster{{ID: 1, Name: "Ольга Ф. ТОП-мастер", Specialization: "Стрижки | Окрашивания | Уходовые процедуры"}}, nil
	}
	if c.fail {
		return nil, errors.New("unavailable")
	}
	return c.other, nil
}

func TestMasterBranchLookup(t *testing.T) {
	ctx := context.Background()
	branches, _ := (pilotFixture{}).GetBranches(ctx)
	c := staffCatalog{}
	for _, name := range []string{"Ольга", "Франк О.", "Ольга Франк", "Ольга Ф."} {
		got, err := findStaffBranch(ctx, c, branches, name, "")
		if err != nil || got.branch.ID != 1 {
			t.Fatalf("%s: %v %v", name, got, err)
		}
	}
	c.other = []BookingMaster{{ID: 2, Name: "Ольга Ф.", Specialization: "Ресницы | Брови"}}
	if m, _ := findStaffBranch(ctx, c, branches, "Ольга", ""); m.branch.ID != 0 {
		t.Fatal("namesakes")
	}
	if m, _ := findStaffBranch(ctx, c, branches, "Франк О.", "Стрижка и окрашивание"); m.branch.ID != 1 {
		t.Fatal("specialties")
	}
	c.fail = true
	if m, err := findStaffBranch(ctx, c, branches, "Ольга", ""); m.branch.ID != 0 || err == nil {
		t.Fatal("partial result")
	}
}

func TestMasterBranchBooking(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", RequestedMaster: "Ольга"}}
	for _, fail := range []bool{false, true} {
		turn := pilotRun(context.Background(), staffCatalog{fail: fail}, model, pilotState{}, "К Ольге", pilotID(), time.Now(), false)
		if fail {
			for _, e := range turn.Events {
				if e.Component == "master-directory-read" && e.Result == "error" && turn.State.Branch.ID == 0 && turn.State.Step == "service" {
					return
				}
			}
			t.Fatalf("missing error or clarification: %s", turn.State.Step)
		}
		if turn.State.Branch.ID != 1 || turn.State.Step == "branch" {
			t.Fatalf("branch=%d step=%s", turn.State.Branch.ID, turn.State.Step)
		}
	}
}

func TestMasterBranchMemory(t *testing.T) {
	input := memoryInput{Previous: conversationFacts{"Master": {Value: "Ольга"}, "Branch": {Value: "Гоголя 33", Source: "staff:1"}}}
	next, err := applyMemoryPatch(input, memoryPatch{Clear: []string{"Master"}})
	if err != nil || next["Branch"].Value != "" {
		t.Fatal("stale branch")
	}
}
