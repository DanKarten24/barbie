package main

import (
	"maps"
	"strings"
	"testing"
)

func TestRuntimeSourcesRejectIncompatibleFields(t *testing.T) {
	for _, tc := range []struct {
		path, original, replacement, field string
	}{
		{transitionSpecPath, "ask_confirmation: confirmation", "ask_confirmation: service", "ask_confirmation"},
		{transitionSpecPath, "offer_slots: slot", "offer_slots: date", "offer_slots"},
		{transitionSpecPath, "draft_only_booking_decisions:", "draft_only_booking_decisions_typo: true\n  draft_only_booking_decisions:", "draft_only_booking_decisions_typo"},
		{transitionSpecPath, "draft_only_read_limits:", "draft_only_read_limits:\n    unknown_limit: 1", "unknown_limit"},
		{questionSpecPath, "missing_service: service", "missing_service: branch", "missing_service"},
		{questionSpecPath, "expected_answer_for_contract:", "expected_answer_for_contract:\n    extra_key: true", "extra_key"},
		{"specs/core/orchestrator.yaml", "pilot_model_limits:", "pilot_model_limits:\n  retry_typo: 5", "retry_typo"},
		{"specs/modules/shared/date-normalization.yaml", "first_day: 1,", "first_day: 1, typo: 2,", "typo"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			sources := maps.Clone(activeSpecBundle.Sources)
			if !strings.Contains(sources[tc.path], tc.original) {
				t.Fatal("missing test input")
			}
			sources[tc.path] = strings.Replace(sources[tc.path], tc.original, tc.replacement, 1)
			_, err := compileSpecBundle(specBundle{Sources: sources})
			if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("expected error naming %s and %s, got %v", tc.path, tc.field, err)
			}
		})
	}
}
