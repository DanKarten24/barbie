package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestQuestionRulesRejectInvalidConfiguration(t *testing.T) {
	source := activeSpecBundle.Sources[transitionSpecPath]
	for _, test := range []struct{ old, replacement string }{
		{"id: price_only", "id: date_missing"},
		{"id: price_only", "id: price_only\n      typo: true"},
		{"id: date_missing, all: [date_missing]", "id: date_missing, all: [date_missing, price_requested]"},
		{"id: search, action: search_slots", "id: search, action: ask_date"},
		{"id: date_missing, all: [date_missing], action: ask_date", "id: date_missing, all: [date_missing], action: ask_branch"},
		{"id: price_only", "{id: shadow, all: [price_requested, no_confirmation], action: answer_price}\n    - id: price_only"},
	} {
		changed := strings.Replace(source, test.old, test.replacement, 1)
		if _, err := loadBookingDecisions(changed); err == nil || !strings.Contains(err.Error(), "before_search") {
			t.Errorf("expected before_search error for %q, got %v", test.replacement, err)
		}
	}
}

func TestInitialQuestionActionFromYaml(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	source := strings.ReplaceAll(original.Sources[transitionSpecPath], "\r\n", "\n")
	for _, step := range []string{"service", "branch"} {
		variant := strings.Replace(source, "action: ask_service\n    - {id: continue_initial", "action: ask_"+step+"\n    - {id: continue_initial", 1)
		bundle := *original
		var err error
		bundle.bookingDecisions, err = loadBookingDecisions(variant)
		if err != nil {
			t.Fatal(err)
		}
		activeSpecBundle = &bundle
		model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", Date: "2026-12-14"}}
		turn := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Хочу записаться завтра", pilotID(), time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), true)
		if turn.State.Step != step || turn.State.Date != "2026-12-14" {
			t.Fatalf("want %s and saved date, got %s %s", step, turn.State.Step, turn.State.Date)
		}
	}
}
