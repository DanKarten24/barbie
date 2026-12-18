package main

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestPaymentReportHandoff(t *testing.T) {
	for _, msg := range []string{"Оплатила", "Уже оплатил!", "Добрый день! Внесла предоплату 🌷", "Предоплату перевела", "Оплата прошла", "Оплачено, спасибо", "Оплатила 1000 ₽"} {
		prev := botState{Intent: "intent_booking_create", Step: "confirmation", OfferID: "previous", Selected: &BookingSlot{}}
		turn := botRun(t.Context(), botFixture{}, nil, prev, msg, botID(), time.Now(), false)
		if turn.State.Handoff == nil || turn.State.Handoff.Summary != botPrompt("payment_report_summary") ||
			turn.State.OfferID != "" || turn.State.Selected != nil || len(turn.Messages()) != 0 || turn.Intent != "handoff" {
			t.Fatal(msg, turn.Intent, turn.State.Step)
		}
	}
	for _, msg := range []string{"Не оплатила", "Можно оплатить?", "Хочу записаться, могу по предоплате", "Отправила", "Оплатила?", "Оплачу завтра"} {
		if botPattern("payment_report_handoff").MatchString(msg) {
			t.Fatal(msg)
		}
	}
	for _, value := range []string{"^paid$", "paid", "("} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, routerSpecPath, value, "bot_language", "patterns", "payment_report_handoff")
		b, err := compileSpecBundle(specBundle{Sources: src})
		if value == "^paid$" {
			if err != nil || !b.language.compiled["payment_report_handoff"].MatchString("paid") {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "payment_report_handoff") {
			t.Fatal(value, err)
		}
	}
}

func TestBookingConsentSpec(t *testing.T) {
	for _, value := range []string{"^ok!$", "(", ""} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, routerSpecPath, value, "bot_language", "patterns", "booking_consent")
		b, err := compileSpecBundle(specBundle{Sources: src})
		if value == "^ok!$" {
			if err != nil || !b.language.compiled["booking_consent"].MatchString("ok!") || b.language.compiled["booking_consent"].MatchString("да") {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "booking_consent") {
			t.Fatal(value, err)
		}
	}
}

func TestNearbyConfirmationMinutes(t *testing.T) {
	const key = "nearby_confirmation_minutes"
	for _, value := range []any{5, 6, 0, 1440, 1.5, nil} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, transitionSpecPath, value, "spec", "draft_only_search_policy", key)
		b, err := compileSpecBundle(specBundle{Sources: src})
		if value != 5 && value != 6 {
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("%v: %v", value, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		n := nearbySearch{times: []string{"19:00"}}
		for _, offset := range []int{6, -6} {
			n.consider(BookingSlot{StartAt: time.Date(2026, 12, 19, 19, offset, 0, 0, time.UTC)}, n.times, botState{})
		}
		options, confirm := n.closest(b.searchPolicy)
		want := 2
		if value == 6 {
			want = 1
		}
		if confirm != (value == 6) || len(options) != want || options[0].StartAt.Format("15:04") != "18:54" {
			t.Fatal(value, options, confirm)
		}
	}
}

func TestSearchPolicySpec(t *testing.T) {
	for _, tc := range []struct{ key, replacement string }{
		{"strategy: balanced", "strategy: arbitrary"},
		{"max_alternatives: 5", "max_alternatives: 0"},
		{"max_date_ranges: 10", "max_date_ranges: 1.5"},
		{"max_search_days: 31", "max_search_days: 32"},
		{"max_requests: 31", "max_requests: 101"},
		{"max_time_windows: 10", "max_time_windows: -1"},
		{"max_master_ids: 10", "max_master_ids: 0"},
		{"max_requests: 31", "typo: 5"},
		{"max_requests: 31", ""},
	} {
		sources := maps.Clone(activeSpecBundle.Sources)
		sources[transitionSpecPath] = strings.Replace(sources[transitionSpecPath], tc.key, tc.replacement, 1)
		if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "draft_only_search_policy") {
			t.Errorf("accepted %q -> %q or unclear diagnostic: %v", tc.key, tc.replacement, err)
		}
	}
	for _, strategy := range []string{"best_match", "first_available"} {
		sources := maps.Clone(activeSpecBundle.Sources)
		sources[transitionSpecPath] = strings.Replace(sources[transitionSpecPath], "strategy: balanced", "strategy: "+strategy, 1)
		bundle, err := compileSpecBundle(specBundle{Sources: sources})
		if err != nil || bundle.searchPolicy.Strategy != strategy {
			t.Fatalf("cannot configure %s: %v", strategy, err)
		}
	}
}

func TestOverlappingBookingWindows(t *testing.T) {
	const day = "2026-12-17"
	state := botState{Branch: BookingBranch{ID: 1}, RequestedService: "Мужская стрижка"}
	state.Date, state.After, state.PreferredTime = day, "13:00", "19:00"
	branches := []BookingBranch{state.Branch}
	var d botDecision
	d.Alternatives = []BookingAlternative{{
		DateRanges:  []BookingDateRange{{From: day, To: day}},
		TimeWindows: []BookingTimeWindow{{From: "11:00", To: "14:00"}, {To: "12:00"}},
	}}
	prepared, err := prepareBookingAlternatives(d.Alternatives, branches)
	if err != nil {
		t.Fatal(err)
	}
	d.Alternatives = prepared
	if err := updateAlternatives(&state, &d, branches); err != nil {
		t.Fatal(err)
	}
	if len(state.Alternatives) != 1 || state.Branch.ID != 1 || state.RequestedService != "Мужская стрижка" || state.After != "" || state.PreferredTime != "" {
		t.Fatal("lost booking context or retained stale time")
	}
	a := state.Alternatives[0]
	if len(a.DateRanges) != 1 || a.DateRanges[0] != (BookingDateRange{From: day, To: day}) {
		t.Fatal("lost requested date")
	}
	for clock, want := range map[string]bool{"09:00": true, "11:30": true, "13:35": true, "14:00": true, "14:01": false, "19:00": false} {
		if alternativeTime(a, state, clock) != want {
			t.Errorf("unexpected availability at %s", clock)
		}
	}
}

func TestSearchPolicyAlternatives(t *testing.T) {
	p := activeSpecBundle.searchPolicy
	if err := p.validate([]BookingAlternative{{TimeWindows: []BookingTimeWindow{{To: "14:00"}, {From: "14:00"}}}}, nil); err != nil {
		t.Fatal(err)
	}
	branches := []BookingBranch{{ID: 1}, {ID: 2}, {ID: 3}}
	if err := p.validate(nil, branches); err != nil {
		t.Fatal(err)
	}
	dates := []BookingDateRange{{"2026-12-21", "2026-12-21"}, {"2026-12-15", "2026-12-17"}}
	alts := []BookingAlternative{
		{BranchIDs: []int64{2, 1}, PreferredBranchIDs: []int64{1}, DateRanges: dates, ExcludedDates: []string{"2026-12-16"}, TimeWindows: []BookingTimeWindow{{From: "14:00", FromExclusive: true}}, MasterNames: []string{"Ирина", "Анна"}, PreferredMasterNames: []string{"Анна"}},
		{BranchIDs: []int64{3}, DateRanges: dates, TimeWindows: []BookingTimeWindow{{To: "12:00", ToExclusive: true}, {From: "17:00", To: "17:00"}}},
	}
	before, _ := json.Marshal(alts)
	if err := p.validate(alts, branches); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(alts)
	if string(before) != string(after) {
		t.Fatal("validation mutated input")
	}
	dup := alts[0]
	dup.BranchIDs = []int64{1, 2}
	dup.MasterNames = []string{" анна ", "ИРИНА"}
	dup.DateRanges = []BookingDateRange{dates[1], dates[0]}
	if err := p.validate(append(alts, dup), branches); err == nil {
		t.Fatal("accepted reordered duplicate")
	}
	for name, a := range map[string]BookingAlternative{
		"empty":                   {},
		"repeated_branch":         {BranchIDs: []int64{1, 1}},
		"unknown_branch":          {PreferredBranchIDs: []int64{4}},
		"incompatible_preference": {BranchIDs: []int64{1}, PreferredBranchIDs: []int64{2}},
		"conflicting_branch":      {BranchIDs: []int64{1}, ExcludedBranchIDs: []int64{1}},
		"no_branches":             {ExcludedBranchIDs: []int64{3, 2, 1}},
		"master_id":               {MasterIDs: []int64{0}},
		"master_conflict":         {PreferredMasterIDs: []int64{2}, ExcludedMasterIDs: []int64{2}},
		"empty_name":              {MasterNames: []string{"   "}},
		"master_name_conflict":    {MasterNames: []string{"АННА"}, ExcludedMasterNames: []string{" Анна "}},
		"many_masters":            {MasterIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}},
		"bad_date":                {DateRanges: []BookingDateRange{{"2026-02-29", "2026-03-01"}}},
		"date_order":              {DateRanges: []BookingDateRange{{"2026-12-20", "2026-12-15"}}},
		"overlap":                 {DateRanges: []BookingDateRange{dates[1], dates[1]}},
		"no_dates":                {DateRanges: []BookingDateRange{dates[0]}, ExcludedDates: []string{"2026-12-21"}},
		"bad_exclusion":           {ExcludedDates: []string{"2026-01-34"}},
		"bad_time":                {TimeWindows: []BookingTimeWindow{{From: "8:00"}}},
		"empty_interval":          {TimeWindows: []BookingTimeWindow{{From: "14:00", To: "14:01", FromExclusive: true, ToExclusive: true}}},
		"missing_bound":           {TimeWindows: []BookingTimeWindow{{To: "14:00", FromExclusive: true}}},
	} {
		if err := p.validate([]BookingAlternative{a}, branches); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for name, limit := range map[string]func(*bookingSearchPolicy){
		"days":         func(p *bookingSearchPolicy) { p.MaxSearchDays = 3 },
		"ranges":       func(p *bookingSearchPolicy) { p.MaxDateRanges = 3 },
		"windows":      func(p *bookingSearchPolicy) { p.MaxTimeWindows = 2 },
		"alternatives": func(p *bookingSearchPolicy) { p.MaxAlternatives = 1 },
	} {
		small := p
		limit(&small)
		if err := small.validate(alts, branches); err == nil {
			t.Errorf("missing limit for %s", name)
		}
	}
}
