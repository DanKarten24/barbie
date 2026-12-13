package main

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

type questionCapability struct {
	facts            []string
	requiredByAction map[string][]string
	fallback         string
}

var questionCapabilities = map[string]questionCapability{
	"after_initial_parameters": {
		facts: []string{"date_context_resolved", "service_wording_missing", "saved_service_missing",
			"no_branch_resolution", "no_saved_branch", "multiple_branches"},
		requiredByAction: map[string][]string{
			"ask_service": {"service_wording_missing", "saved_service_missing", "no_branch_resolution"},
			"ask_branch":  {"no_branch_resolution", "no_saved_branch", "multiple_branches"},
		},
		fallback: "continue_booking",
	},
	"before_search": {
		facts: []string{"price_requested", "offer_unchanged", "step_unchanged", "no_new_date",
			"no_new_time", "no_new_time_bound", "no_confirmation", "date_missing"},
		requiredByAction: map[string][]string{
			"answer_price": {"price_requested", "no_confirmation"},
			"ask_date":     {"date_missing"},
		},
		fallback: "search_slots",
	},
}

var questionIDPattern = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

func decodeDecisionRules(nodes map[string]yaml.Node) (map[string][]bookingDecisionRule, error) {
	decisions := make(map[string][]bookingDecisionRule, len(nodes))
	for checkpoint, node := range nodes {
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
	for checkpoint, capability := range questionCapabilities {
		if err := capability.validate(decisions[checkpoint]); err != nil {
			return nil, fmt.Errorf("%s %s.%s: %w", transitionSpecPath, draftBookingDecisionsRuleID, checkpoint, err)
		}
	}
	return decisions, nil
}

func (c questionCapability) validate(rules []bookingDecisionRule) error {
	if len(rules) == 0 {
		return fmt.Errorf("missing rules")
	}
	seen := make(map[string]bool)
	dateGuard := false
	for i, rule := range rules {
		if !questionIDPattern.MatchString(rule.ID) || seen[rule.ID] || rule.When != "" {
			return fmt.Errorf("rule %d requires a unique id and all instead of when", i+1)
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
		for j, fact := range rule.All {
			if !slices.Contains(c.facts, fact) || slices.Contains(rule.All[:j], fact) {
				return fmt.Errorf("%s: unknown or repeated fact %q", rule.ID, fact)
			}
		}
		for _, fact := range required {
			if !slices.Contains(rule.All, fact) {
				return fmt.Errorf("%s: action %s requires %s", rule.ID, rule.Action, fact)
			}
		}
		for _, previous := range rules[:i] {
			if !slices.ContainsFunc(previous.All, func(fact string) bool { return !slices.Contains(rule.All, fact) }) {
				return fmt.Errorf("%s is shadowed by %s", rule.ID, previous.ID)
			}
		}
		if rule.Action == "ask_date" && len(rule.All) == 1 {
			dateGuard = true
		}
	}
	// The default search must be unreachable whenever a valid date is absent.
	if c.fallback == "search_slots" && !dateGuard {
		return fmt.Errorf("missing date_missing guard before search_slots")
	}
	return nil
}
