package main

import "testing"

func TestConsultationScopeWithoutBranch(t *testing.T) {
	rules := activeSpecBundle.bookingDecisions["consultation_scope"]
	for _, tc := range []struct {
		human, missing bool
		want           string
	}{
		{false, false, "read_service_catalog"},
		{true, false, "handoff"},
		{false, true, "handoff"},
		{true, true, "handoff"},
	} {
		facts := map[string]bool{"requires_human": tc.human, "no_catalog_fact_requested": tc.missing, "branch_unresolved": true}
		if got := selectBookingDecision(rules, facts).Action; got != tc.want {
			t.Errorf("consultation %v chose %q, want %q", facts, got, tc.want)
		}
	}
}
