package main

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

// YAML chooses the order and combinations. Go exposes facts available at each
// call site and enforces the prerequisites of the handlers it can invoke.
type decisionCapability struct {
	facts            []string
	requiredByAction map[string][]string
	fallback         string
	// Each combination must be intercepted before the fallback can run.
	blockFallback [][]string
	// These facts require a protective decision before any other action.
	preempt map[string]string
	// An action can accept alternative sources for the same prerequisite.
	anyByAction map[string][]string
}

var decisionCapabilities = map[string]decisionCapability{
	"booking_branch_default": {
		facts: []string{"history_choice", "visit_lookup_allowed"},
		requiredByAction: map[string][]string{
			"use_history_choice": {"history_choice"},
			"lookup_visit_branch": {"visit_lookup_allowed"},
		},
		fallback: "leave_branch_unresolved",
	},
	"promo_information": {
		facts: []string{"general_welcome_question"},
		requiredByAction: map[string][]string{
			"explain_general_welcome": {"general_welcome_question"},
			"handoff":                 {},
		},
		fallback: "handoff",
	},
	"loyalty_information": {
		facts: []string{"samosale_unavailable"},
		requiredByAction: map[string][]string{
			"handoff": {},
		},
		fallback: "handoff",
	},
	"appointment_lookup_scope": {
		facts: []string{"records_adapter_missing", "lookup_mode_unsupported", "requested_fact_unsupported", "mutation_scope_unsupported", "target_date_invalid", "identity_missing", "branch_unresolved"},
		requiredByAction: map[string][]string{
			"handoff":               {},
			"ask_appointment_phone": {"identity_missing"},
		},
		fallback:      "lookup_appointment",
		blockFallback: [][]string{{"records_adapter_missing"}, {"lookup_mode_unsupported"}, {"requested_fact_unsupported"}, {"mutation_scope_unsupported"}, {"target_date_invalid"}, {"identity_missing"}, {"branch_unresolved"}},
		preempt:       map[string]string{"records_adapter_missing": "handoff", "lookup_mode_unsupported": "handoff", "requested_fact_unsupported": "handoff", "mutation_scope_unsupported": "handoff", "target_date_invalid": "handoff"},
	},
	"cancellation_disambiguation": {
		facts: []string{"cancel_requested", "several_current_records", "no_previous_cancel_question"},
		requiredByAction: map[string][]string{
			"ask_cancel_choice":        {"cancel_requested", "several_current_records", "no_previous_cancel_question"},
			"continue_mutation_result": {},
		},
		fallback: "continue_mutation_result",
	},
	"appointment_mutation_result": {
		facts: []string{"record_unresolved", "reschedule_supported"},
		requiredByAction: map[string][]string{
			"handoff":                 {},
			"check_replacement_slots": {"reschedule_supported"},
		},
		fallback:      "prepare_cancel_handoff",
		blockFallback: [][]string{{"record_unresolved"}, {"reschedule_supported"}},
		preempt:       map[string]string{"record_unresolved": "handoff"},
	},
	"replacement_search": {
		facts: []string{"target_in_past", "service_scope_missing", "master_scope_missing"},
		requiredByAction: map[string][]string{
			"keep_handoff": {},
		},
		fallback:      "search_slots",
		blockFallback: [][]string{{"target_in_past"}, {"service_scope_missing"}, {"master_scope_missing"}},
	},
	"history_group_scope": {
		facts: []string{"group_unresolved", "category_coverage_incomplete"},
		requiredByAction: map[string][]string{
			"handoff": {},
		},
		fallback:      "use_group_matches",
		blockFallback: [][]string{{"group_unresolved"}, {"category_coverage_incomplete"}},
	},
	"appointment_record_selection": {
		facts: []string{"records_missing", "current_record_ambiguous", "latest_visit_ambiguous"},
		requiredByAction: map[string][]string{
			"handoff": {},
		},
		fallback:      "select_record",
		blockFallback: [][]string{{"records_missing"}, {"current_record_ambiguous"}, {"latest_visit_ambiguous"}},
	},
	"appointment_lookup_result": {
		facts: []string{"record_unresolved"},
		requiredByAction: map[string][]string{
			"handoff": {},
		},
		fallback:      "answer_appointment_information",
		blockFallback: [][]string{{"record_unresolved"}},
	},
	"complaint_triage": {
		facts: []string{"escalation_required", "missing_context_safe_to_ask"},
		requiredByAction: map[string][]string{
			"handoff":               {},
			"ask_complaint_context": {"missing_context_safe_to_ask"},
		},
		fallback: "handoff",
		preempt:  map[string]string{"escalation_required": "handoff"},
	},
	"booking_consultation": {
		facts: []string{"consultation_requested", "service_unresolved", "schedule_supplied"},
		requiredByAction: map[string][]string{
			"read_service_information": {"consultation_requested"},
		},
		fallback: "continue_booking",
	},
	"consultation_scope": {
		facts:            []string{"requires_human", "no_catalog_fact_requested"},
		requiredByAction: map[string][]string{"handoff": {}},
		fallback:         "read_service_catalog",
		blockFallback:    [][]string{{"requires_human"}, {"no_catalog_fact_requested"}},
		preempt:          map[string]string{"requires_human": "handoff"},
	},
	"service_match": {
		facts: []string{"not_specified", "multiple", "needs_clarification", "partial", "not_found", "exact"},
		requiredByAction: map[string][]string{
			"ask_service": {"not_specified"},
			"present_service_options": {"multiple"},
			"clarify_service_parameter": {"needs_clarification"},
			"explain_related_services": {"partial"},
			"service_not_found": {"not_found"},
		},
		fallback: "use_exact_service",
		blockFallback: [][]string{{"not_specified"}, {"multiple"}, {"needs_clarification"}, {"partial"}, {"not_found"}},
	},
	"consultation_facts": {
		facts: []string{"service_unresolved", "price_requested", "price_missing", "duration_requested", "duration_missing"},
		requiredByAction: map[string][]string{
			"ask_service": {"service_unresolved"},
			"handoff":     {},
		},
		fallback:      "answer_service_information",
		blockFallback: [][]string{{"service_unresolved"}, {"price_requested", "price_missing"}, {"duration_requested", "duration_missing"}},
	},
	"branch_information": {
		facts: []string{"special_schedule_or_access_issue", "no_matching_branches", "no_branch_fact_requested", "facts_unavailable"},
		requiredByAction: map[string][]string{
			"handoff":        {},
			"clarify_intent": {},
		},
		fallback:      "answer_branch_information",
		blockFallback: [][]string{{"special_schedule_or_access_issue"}, {"no_matching_branches"}, {"no_branch_fact_requested"}, {"facts_unavailable"}},
		preempt:       map[string]string{"special_schedule_or_access_issue": "handoff"},
	},
	"booking_path": {
		anyByAction: map[string][]string{"use_flexible_search": {"branch_available", "several_branches"}},
		facts:       []string{"several_branches", "branch_available", "staff_preference", "wants_nearest", "has_date_range", "previously_flexible"},
		requiredByAction: map[string][]string{
			"use_flexible_search": {},
		},
		fallback:      "use_single_branch_search",
		blockFallback: [][]string{{"several_branches"}},
	},
	"booking_advisory": {
		facts: []string{"model_suggests_clarification", "date_context_resolved", "no_new_date_range", "no_new_branch", "no_new_date", "no_new_time", "no_master_preference_change", "no_alternative", "no_secondary_intent", "awaiting_slot"},
		requiredByAction: map[string][]string{
			"handoff":      {},
			"clarify_slot": {"awaiting_slot", "model_suggests_clarification"},
		},
		fallback: "continue_booking",
	},
	"day_reference": {
		facts: []string{"explicit_month_present", "ordinal_day_unresolved", "conflicting_history", "valid_history_date", "valid_current_month_date"},
		requiredByAction: map[string][]string{
			"leave_date_unresolved":  {},
			"use_history_date":       {"valid_history_date"},
			"use_current_month_date": {"valid_current_month_date"},
		},
		fallback: "leave_date_unresolved",
		preempt:  map[string]string{"explicit_month_present": "leave_date_unresolved", "ordinal_day_unresolved": "leave_date_unresolved", "conflicting_history": "leave_date_unresolved"},
	},
	"date_clarification": {
		anyByAction: map[string][]string{"ask_date_days": {"month_known", "history_month_known"}},
		facts:       []string{"month_known", "history_month_conflict", "history_month_known"},
		requiredByAction: map[string][]string{
			"ask_date_days":  {},
			"ask_date_month": {},
		},
		fallback: "ask_date_month",
	},
	"timing_resolution": {
		facts: []string{"no_branch_date", "date_needs_clarification", "date_range_present"},
		requiredByAction: map[string][]string{
			"clarify_date":        {"no_branch_date"},
			"use_flexible_search": {"no_branch_date", "date_range_present"},
		},
		fallback:      "merge_timing",
		blockFallback: [][]string{{"no_branch_date", "date_needs_clarification"}},
	},
	"branch_scope_source": {
		facts: []string{"explicit_branch_scope"},
		requiredByAction: map[string][]string{
			"use_explicit_scope": {"explicit_branch_scope"},
		},
		fallback:      "retain_branch_scope",
		blockFallback: [][]string{{"explicit_branch_scope"}},
	},
	"single_branch_source": {
		facts: []string{"explicit_branch", "saved_branch", "only_catalog_branch"},
		requiredByAction: map[string][]string{
			"use_explicit_branch":     {"explicit_branch"},
			"validate_saved_branch":   {"saved_branch"},
			"use_catalog_branch":      {"only_catalog_branch"},
			"leave_branch_unresolved": {},
		},
		fallback:      "leave_branch_unresolved",
		blockFallback: [][]string{{"explicit_branch"}},
	},
	"base_service_fallback": {
		facts: []string{"single_variant", "multiple_variants", "ranking_enabled", "service_absent_in_branch"},
		requiredByAction: map[string][]string{
			"offer_other_branches": {"service_absent_in_branch"},
			"use_single_variant": {"single_variant"},
			"rank_variants":      {"multiple_variants", "ranking_enabled"},
		},
		fallback: "ask_service",
	},
	"service_source": {
		facts: []string{"explicit_service"},
		requiredByAction: map[string][]string{
			"use_explicit_service": {"explicit_service"},
		},
		fallback:      "validate_saved_service",
		blockFallback: [][]string{{"explicit_service"}},
	},
	"master_source": {
		facts: []string{"explicit_master", "any_master"},
		requiredByAction: map[string][]string{
			"use_explicit_master": {"explicit_master"},
			"clear_master":        {"any_master"},
		},
		fallback:      "validate_saved_master",
		blockFallback: [][]string{{"explicit_master"}, {"any_master"}},
	},
	"timing_source": {
		facts: []string{"timing_value_present", "extracted_date_conflict"},
		requiredByAction: map[string][]string{
			"use_branch_value": {"extracted_date_conflict"},
			"use_timing_value": {"timing_value_present"},
		},
		fallback:      "use_branch_value",
		blockFallback: [][]string{{"timing_value_present"}},
	},
	"flexible_search_day": {
		facts: []string{"matches_found"},
		requiredByAction: map[string][]string{
			"return_matches": {"matches_found"},
		},
		fallback: "continue_search",
	},
	"after_initial_parameters": {
		facts: []string{"date_context_resolved", "service_wording_missing", "saved_service_missing", "no_branch_resolution", "no_saved_branch", "multiple_branches"},
		requiredByAction: map[string][]string{
			"ask_service": {"service_wording_missing", "saved_service_missing", "no_branch_resolution"},
			"ask_branch":  {"no_branch_resolution", "no_saved_branch", "multiple_branches"},
		},
		fallback: "continue_booking",
	},
	"after_branch_resolution": {
		facts: []string{"branch_changed"},
		requiredByAction: map[string][]string{
			"reset_branch_dependents": {"branch_changed"},
		},
		fallback:      "keep_parameters",
		blockFallback: [][]string{{"branch_changed"}},
	},
	"branch_question": {
		facts: []string{"branch_missing"},
		requiredByAction: map[string][]string{
			"handoff":    {},
			"ask_branch": {"branch_missing"},
		},
		fallback:      "read_service_catalog",
		blockFallback: [][]string{{"branch_missing"}},
	},
	"after_service_resolution": {
		facts: []string{"service_changed"},
		requiredByAction: map[string][]string{
			"reset_service_dependents": {"service_changed"},
		},
		fallback:      "keep_parameters",
		blockFallback: [][]string{{"service_changed"}},
	},
	"service_question": {
		facts: []string{"service_missing"},
		requiredByAction: map[string][]string{
			"handoff":     {},
			"ask_service": {"service_missing"},
		},
		fallback:      "read_master_directory",
		blockFallback: [][]string{{"service_missing"}},
	},
	"after_booking_parameter_change": {
		facts: []string{"date_changed", "time_constraint_changed", "master_changed", "alternative_requested"},
		requiredByAction: map[string][]string{
			"clear_offer": {},
		},
		fallback:      "keep_offer",
		blockFallback: [][]string{{"date_changed"}, {"time_constraint_changed"}, {"master_changed"}, {"alternative_requested"}},
	},
	"before_search": {
		facts: []string{"price_requested", "offer_unchanged", "step_unchanged", "no_new_date", "no_new_time", "no_new_time_bound", "no_confirmation", "date_missing"},
		requiredByAction: map[string][]string{
			"answer_price": {"price_requested", "no_confirmation"},
			"ask_date":     {"date_missing"},
		},
		fallback:      "search_slots",
		blockFallback: [][]string{{"date_missing"}},
	},
	"after_search": {
		facts: []string{"no_slots", "unique_selected_slot", "multiple_selected_slots"},
		requiredByAction: map[string][]string{
			"handoff":          {},
			"no_slots":         {"no_slots"},
			"ask_confirmation": {"unique_selected_slot"},
			"ask_master":       {"multiple_selected_slots"},
			"offer_slots":      {"multiple_selected_slots"},
		},
		fallback:      "offer_slots",
		blockFallback: [][]string{{"no_slots"}},
	},
	"flexible_date_source": {
		facts: []string{"exact_date_present", "date_range_present", "nearest_requested"},
		requiredByAction: map[string][]string{
			"replace_with_exact_date": {"exact_date_present"},
			"replace_with_date_range": {"date_range_present"},
			"clear_dates":             {"nearest_requested"},
		},
		fallback:      "retain_dates",
		blockFallback: [][]string{{"exact_date_present"}, {"date_range_present"}, {"nearest_requested"}},
	},
	"flexible_nearest_mode": {
		facts: []string{"exact_date_present", "nearest_requested"},
		requiredByAction: map[string][]string{
			"disable_nearest": {"exact_date_present"},
			"enable_nearest":  {"nearest_requested"},
		},
		fallback:      "retain_nearest",
		blockFallback: [][]string{{"exact_date_present"}, {"nearest_requested"}},
	},
	"flexible_time_source": {
		facts: []string{"time_constraint_present"},
		requiredByAction: map[string][]string{
			"replace_time_constraint": {"time_constraint_present"},
		},
		fallback:      "retain_time_constraint",
		blockFallback: [][]string{{"time_constraint_present"}},
	},
	"flexible_saved_parameters": {
		facts: []string{"same_saved_branch", "branch_snapshot_available"},
		requiredByAction: map[string][]string{
			"use_main_state":      {"same_saved_branch"},
			"use_branch_snapshot": {"branch_snapshot_available"},
		},
		fallback: "start_without_saved_parameters",
	},
	"flexible_before_search": {
		facts: []string{"master_missing", "named_master", "branch_missing", "service_missing", "date_missing"},
		requiredByAction: map[string][]string{
			"handoff":            {},
			"master_unavailable": {"master_missing", "named_master"},
			"ask_branch_for_level": {"master_missing"},
			"ask_branch":         {"branch_missing"},
			"ask_service":        {"service_missing"},
			"ask_date":           {"date_missing"},
		},
		fallback:      "search_slots",
		blockFallback: [][]string{{"service_missing"}, {"date_missing"}},
	},
	"before_confirmation": {
		facts: []string{"explicit_confirmation", "no_new_time", "selected_slot_present", "offer_present", "awaiting_confirmation", "same_offer"},
		requiredByAction: map[string][]string{
			"recheck_slot": {"explicit_confirmation", "no_new_time", "selected_slot_present", "offer_present", "awaiting_confirmation", "same_offer"},
		},
		fallback: "search_slots",
	},
	"after_confirmation_recheck": {
		facts: []string{"read_failed", "selected_slot_available"},
		requiredByAction: map[string][]string{
			"handoff":                {},
			"confirmed_in_test_only": {"selected_slot_available"},
		},
		fallback:      "search_new_slots",
		blockFallback: [][]string{{"read_failed"}},
		preempt:       map[string]string{"read_failed": "handoff"},
	},
	"flexible_before_recheck": {
		facts: []string{"time_requested", "awaiting_selection", "offer_present", "offer_fresh", "same_date_constraints", "same_time_constraint", "no_alternative", "no_nearest_request"},
		requiredByAction: map[string][]string{
			"recheck_slot": {"time_requested", "awaiting_selection", "offer_present", "offer_fresh", "same_date_constraints", "same_time_constraint", "no_alternative", "no_nearest_request"},
		},
		fallback: "search_slots",
	},
	"flexible_after_recheck": {
		facts: []string{"unique_selected_slot", "multiple_selected_slots"},
		requiredByAction: map[string][]string{
			"handoff":          {},
			"ask_confirmation": {"unique_selected_slot"},
			"clarify_slot":     {"multiple_selected_slots"},
			"search_slots":     {},
		},
		fallback: "search_slots",
	},
	"flexible_after_search": {
		facts: []string{"no_slots_in_range", "no_slots"},
		requiredByAction: map[string][]string{
			"handoff":           {},
			"no_slots_in_range": {"no_slots_in_range"},
			"no_slots":          {"no_slots"},
		},
		fallback:      "offer_slots",
		blockFallback: [][]string{{"no_slots"}},
	},
}

var decisionIDPattern = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

func decodeDecisionRules(nodes map[string]yaml.Node) (map[string][]bookingDecisionRule, error) {
	decisions := make(map[string][]bookingDecisionRule, len(nodes))
	for checkpoint, node := range nodes {
		if _, ok := decisionCapabilities[checkpoint]; !ok {
			return nil, fmt.Errorf("%s %s: unknown checkpoint %s", transitionSpecPath, draftBookingDecisionsRuleID, checkpoint)
		}
		data, err := yaml.Marshal(&node)
		if err != nil {
			return nil, err
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		var rules []bookingDecisionRule
		if err := decoder.Decode(&rules); err != nil {
			return nil, fmt.Errorf("%s %s.%s: %w", transitionSpecPath, draftBookingDecisionsRuleID, checkpoint, err)
		}
		decisions[checkpoint] = rules
	}
	for checkpoint, capability := range decisionCapabilities {
		if err := capability.validate(decisions[checkpoint]); err != nil {
			return nil, fmt.Errorf("%s %s.%s: %w", transitionSpecPath, draftBookingDecisionsRuleID, checkpoint, err)
		}
	}
	return decisions, nil
}

func (c decisionCapability) validate(rules []bookingDecisionRule) error {
	if len(rules) == 0 {
		return fmt.Errorf("missing rules")
	}
	seen := make(map[string]bool)

	for i, rule := range rules {
		if !decisionIDPattern.MatchString(rule.ID) || seen[rule.ID] {
			return fmt.Errorf("rule %d requires a unique valid id", i+1)
		}
		seen[rule.ID] = true
		if i == len(rules)-1 {
			if rule.Action != c.fallback || rule.All != nil {
				return fmt.Errorf("%s: expected unconditional %s", rule.ID, c.fallback)
			}
			break
		}
		required, ok := c.requiredByAction[rule.Action]
		if !ok {
			return fmt.Errorf("%s: unsupported action %q", rule.ID, rule.Action)
		}
		if len(rule.All) == 0 {
			return fmt.Errorf("%s: only the final rule can be unconditional", rule.ID)
		}
		for j, fact := range rule.All {
			if !slices.Contains(c.facts, fact) || slices.Contains(rule.All[:j], fact) {
				return fmt.Errorf("%s: unknown or repeated fact %q", rule.ID, fact)
			}
		}
		if options := c.anyByAction[rule.Action]; len(options) > 0 && !slices.ContainsFunc(options, func(f string) bool { return slices.Contains(rule.All, f) }) {
			return fmt.Errorf("%s: action %s requires one of %v", rule.ID, rule.Action, options)
		}
		for _, fact := range required {
			if !slices.Contains(rule.All, fact) {
				return fmt.Errorf("%s: action %s requires %s", rule.ID, rule.Action, fact)
			}
		}
		for _, previous := range rules[:i] {
			if includesFacts(rule.All, previous.All) {
				return fmt.Errorf("%s is shadowed by %s", rule.ID, previous.ID)
			}
		}
	}
	for _, facts := range c.blockFallback {
		if !slices.ContainsFunc(rules[:len(rules)-1], func(r bookingDecisionRule) bool { return includesFacts(facts, r.All) }) {
			return fmt.Errorf("%s requires a guard for %v", c.fallback, facts)
		}
	}
	for fact, protectiveAction := range c.preempt {
		for _, rule := range rules {
			if rule.Action != protectiveAction {
				return fmt.Errorf("%s: %s must take precedence when %s", rule.ID, protectiveAction, fact)
			}
			if len(rule.All) == 0 || (len(rule.All) == 1 && rule.All[0] == fact) {
				break
			}
		}
	}
	return nil
}

func includesFacts(facts, required []string) bool {
	for _, fact := range required {
		if !slices.Contains(facts, fact) {
			return false
		}
	}
	return true
}
