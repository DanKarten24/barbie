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

type addressCatalog struct{ botFixture }

func (addressCatalog) GetServices(_ context.Context, branch int64) ([]BookingService, error) {
	return []BookingService{{ID: branch, Name: "Маникюр без покрытия"}}, nil
}

func (addressCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{
		{ID: 1, Name: "Barbie Studio на Гоголя 33"},
		{ID: 2, Name: "Сакко", Address: "Сакко 16"},
		{ID: 3, Name: "Barbie Studio на Говорова 50/1"},
	}, nil
}

func TestBranchQuestionAddresses(t *testing.T) {
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", Date: "2026-12-15", RequestedService: "маникюр"}}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	turn := botRun(context.Background(), addressCatalog{}, model, botState{}, "На маникюр завтра", botID(), now, true)
	if turn.State.Step != "branch" || turn.State.Date != "2026-12-15" || turn.State.RequestedService != "маникюр" ||
		!strings.Contains(turn.Reply, "Гоголя 33, Сакко 16, Говорова 50/1") || strings.Contains(turn.Reply, "Barbie") {
		t.Fatalf("unexpected branch question %q step=%s", turn.Reply, turn.State.Step)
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
		model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", Date: "2026-12-14"}}
		turn := botRun(context.Background(), botFixture{}, model, botState{}, "Хочу записаться завтра", botID(), time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), true)
		if turn.State.Step != step || turn.State.Date != "2026-12-14" {
			t.Fatalf("want %s and saved date, got %s %s", step, turn.State.Step, turn.State.Date)
		}
	}
}

func TestDecisionGuards(t *testing.T) {
	source := strings.ReplaceAll(activeSpecBundle.Sources[transitionSpecPath], "\r\n", "\n")
	for _, tc := range []struct{ point, old, new string }{
		{"appointment_lookup_scope", "    - {id: identity_missing, all: [identity_missing], action: ask_appointment_phone}\n", ""},
		{"appointment_mutation_result", "    - {id: record_unresolved, all: [record_unresolved], action: handoff}\n    - {id: reschedule_supported", "    - {id: unsafe, all: [reschedule_supported, record_unresolved], action: check_replacement_slots}\n    - {id: record_unresolved, all: [record_unresolved], action: handoff}\n    - {id: reschedule_supported"},
		{"consultation_facts", "all: [price_requested, price_missing]", "all: [price_requested, price_missing, duration_requested]"},
		{"after_search", "all: [unique_selected_slot], action: ask_confirmation", "all: [no_slots], action: ask_confirmation"},
		{"flexible_saved_parameters", "all: [branch_snapshot_available]", "all: [same_saved_branch]"},
		{"date_clarification", "all: [history_month_conflict], action: ask_date_month", "all: [history_month_conflict], action: ask_date_days"},
		{"after_booking_parameter_change", "all: [date_changed]", "all: [date_changed, master_changed]"},
	} {
		t.Run(tc.point, func(t *testing.T) {
			changed := strings.Replace(source, tc.old, tc.new, 1)
			if _, err := loadBookingDecisions(changed); err == nil || !strings.Contains(err.Error(), tc.point) {
				t.Fatalf("expected guard error for %s, got %v", tc.point, err)
			}
		})
	}
}

func TestServiceQuestionCanHandOffFromYAML(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	source := original.Sources[transitionSpecPath]
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchID: 1}}
	for _, action := range []string{"ask_service", "handoff"} {
		changed := strings.Replace(source, "all: [service_missing], action: ask_service", "all: [service_missing], action: "+action, 1)
		bundle := *original
		var err error
		bundle.bookingDecisions, err = loadBookingDecisions(changed)
		if err != nil {
			t.Fatal(err)
		}
		activeSpecBundle = &bundle
		turn := botRun(context.Background(), botFixture{}, model, botState{}, "Запись на Тверской", botID(), time.Now(), true)
		if (turn.State.Handoff != nil) != (action == "handoff") || (action == "ask_service" && turn.State.Step != "service") {
			t.Fatalf("expected %s, got %s", action, turn.State.Step)
		}
	}
}
