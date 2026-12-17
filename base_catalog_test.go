package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBareManicureRanksFullCatalogue(t *testing.T) {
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
	if c.lookups != 1 || !slices.Equal(c.ranked, []int64{12, 13, 11}) || len(c.searches) == 0 || len(turn.State.Options) == 0 {
		t.Fatalf("step=%s searches=%v popularity=%d", turn.State.Step, c.searches, c.lookups)
	}
	for _, q := range c.searches {
		if q.ServiceID != 12 || q.BranchID != 2 {
			t.Fatal(q)
		}
	}
}

func TestCatalogFamilies(t *testing.T) {
	p := activeSpecBundle.baseServices
	in := botModelInput{State: botState{Intent:"intent_booking_create"}, Services: []BookingService{
		{ID:1, Name:"Маникюр + укрепление гелем — Топ-мастер"},
		{ID:2, Name:"Маникюр без покрытия"},
		{ID:3, Name:"Маникюр + педикюр"},
		{ID:4, Name:"Маникюр + укрепление гелем -20%"},
		{ID:5, Name:"SMART-педикюр с покрытием"},
		{ID:6, Name:"Окрашивание бровей"},
		{ID:7, Name:"Окрашивание волос"},
		{ID:8, Name:"Наращивание 2,5D — Топ-мастер"},
		{ID:9, Name:"Снятие наращенных ресниц"},
	}}
	for _, tc := range []struct {
		query, level string
		want []int64
	}{
		{"маникюр", "", []int64{1, 2}},
		{"маникюр", "top", []int64{1}},
		{"педикюр", "", []int64{5}},
		{"окрашивание", "", []int64{7}},
		{"наращивание ресниц", "", []int64{8}},
		{"маникюр без покрытия", "", nil},
		{"маникюр с укреплением", "", nil},
	} {
		in.State.RequestedService, in.State.MasterLevel = tc.query, tc.level
		ids, ok := p.broadIDs(in)
		if ok != (tc.want != nil) || !slices.Equal(ids, tc.want) {
			t.Fatalf("%s/%s got %v, %t", tc.query, tc.level, ids, ok)
		}
	}
	src := activeSpecBundle.Sources[servicePolicyPath]
	for _, pattern := range []string{"[", "", "новая процедура"} {
		var changed baseServicePolicy
		err := changed.compile(strings.Replace(src, "request: 'маникюр[а]?'", "request: '"+pattern+"'", 1), activeSpecBundle.bookingContext.Levels)
		if pattern == "новая процедура" {
			in.State.RequestedService = pattern
			if ids, ok := changed.broadIDs(in); err != nil || !ok || !slices.Equal(ids, []int64{1,2}) {
				t.Fatal(err, ids)
			}
		} else if err == nil || !strings.Contains(err.Error(), "catalog_families") {
			t.Fatal("invalid catalog family accepted", err)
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
