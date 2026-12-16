package main

import (
	"context"
	"testing"
	"time"
)

func TestBareManicureSearchUsesUncoatedService(t *testing.T) {
	c := &baseRankCatalog{
		menu: []BookingService{
			{ID: 12, Name: "Маникюр + камуфлирующая база"},
			{ID: 13, Name: "Маникюр + укрепление гелем"},
			{ID: 11, Name: "Маникюр без покрытия"},
		},
		counts: map[int64]int{12: 211, 13: 203, 11: 119},
	}
	d := botDecision{BranchIDs: []int64{2}, RequestedService: "маникюр", Nearest: true}
	model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
	turn := botRun(context.Background(), c, model, botState{}, "Маникюр на Гоголя в ближайшее время", botID(), time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC), false)
	if c.lookups != 0 || len(c.searches) == 0 || len(turn.State.Options) == 0 {
		t.Fatalf("step=%s searches=%v popularity=%d", turn.State.Step, c.searches, c.lookups)
	}
	for _, q := range c.searches {
		if q.ServiceID != 11 || q.BranchID != 2 {
			t.Fatal(q)
		}
	}
}

func TestBaseCatalogQualifiers(t *testing.T) {
	menu := []BookingService{
		{ID: 1, Name: "Маникюр без покрытия"},
		{ID: 2, Name: "Маникюр + гель-лак"},
		{ID: 3, Name: "Маникюр без покрытия — Топ-мастер"},
		{ID: 4, Name: "SMART-педикюр всей стопы без покрытия"},
		{ID: 5, Name: "Коррекция формы: пинцет, воск"},
		{ID: 6, Name: "Классическое наращивание ресниц 1D"},
	}
	for _, tc := range []struct {
		query, level string
		want         int64
	}{
		{"обычный маникюр", "", 1}, {"маникюр с покрытием", "", 2},
		{"маникюр", "top", 3}, {"педикюр", "", 4}, {"коррекция бровей", "", 5},
		{"наращивание ресниц", "", 6}, {"маникюр со снятием и покрытием", "", 0},
		{"маникюр и педикюр", "", 0}, {"наращивание ресниц 3D", "", 0},
	} {
		in := botModelInput{Services: menu, State: botState{RequestedService: tc.query}}
		in.State.MasterLevel = tc.level
		if _, id, handled := activeSpecBundle.baseServices.resolve(in); id != tc.want || handled != (tc.want != 0) {
			t.Fatalf("%s: id=%d handled=%t", tc.query, id, handled)
		}
	}
}
