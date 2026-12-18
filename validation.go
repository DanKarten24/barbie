package main

import (
	"bytes"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

const questionSpecPath = "specs/modules/shared/next-best-question-builder.yaml"

// Each action determines which input the next turn can consume.
var bookingActionSteps = map[string]string{
	"ask_branch": "branch", "ask_service": "service",
	"ask_date": "date", "ask_date_month": "date", "ask_date_days": "date",
	"ask_master": "master", "master_unavailable": "master", "ask_branch_for_level": "branch",
	"no_slots": "date", "no_slots_in_range": "date",
	"offer_slots": "slot", "clarify_slot": "slot",
	"ask_confirmation": "confirmation", "confirmed_in_test_only": "confirmed_draft",
}

func validateRuntimeSources(sources map[string]string) error {
	var matrix struct {
		Spec map[string]yaml.Node `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(sources[transitionSpecPath]), &matrix); err != nil {
		return fmt.Errorf("%s: %w", transitionSpecPath, err)
	}
	for key := range matrix.Spec {
		if strings.HasPrefix(key, "draft_only_") {
			switch key {
			case "draft_only_selection_ttl_minutes", "draft_only_read_limits", "draft_only_search_policy", "draft_only_failure_actions",
				"draft_only_booking_decisions", "draft_only_booking_steps", "draft_only_intent_actions":
			default:
				return fmt.Errorf("%s: unknown field spec.%s", transitionSpecPath, key)
			}
		}
	}
	var steps map[string]string
	if err := decodeRuntimeBlock(matrix.Spec["draft_only_booking_steps"], transitionSpecPath, "spec.draft_only_booking_steps", &steps); err != nil {
		return err
	}
	if err := validateInputTypes(steps, bookingActionSteps, transitionSpecPath, "spec.draft_only_booking_steps"); err != nil {
		return err
	}
	if err := decodeRuntimeBlock(matrix.Spec["draft_only_read_limits"], transitionSpecPath, "spec.draft_only_read_limits", &botReadLimits{}); err != nil {
		return err
	}

	search := matrix.Spec["draft_only_search_policy"]
	var policy bookingSearchPolicy
	if err := decodeRuntimeBlock(search, transitionSpecPath, "spec.draft_only_search_policy", &policy); err != nil {
		return err
	}
	// yaml.v3 can silently convert a fractional limit into an integer.
	for i := 0; i < len(search.Content); i += 2 {
		field := search.Content[i].Value
		if field == "suggest_nearby_times" {
			if search.Content[i+1].ShortTag() != "!!bool" {
				return fmt.Errorf("%s: spec.draft_only_search_policy.%s requires a boolean", transitionSpecPath, field)
			}
			continue
		}
		if field != "strategy" && search.Content[i+1].ShortTag() != "!!int" {
			return fmt.Errorf("%s: spec.draft_only_search_policy.%s requires an integer", transitionSpecPath, field)
		}
	}
	if err := policy.checkLimits(); err != nil {
		return err
	}

	var contract struct {
		SourceMapping   map[string]string `yaml:"source_mapping"`
		AllowedValues   []string          `yaml:"allowed_values"`
		StatePath       string            `yaml:"state_path"`
		ReplacementRule string            `yaml:"replacement_rule"`
		TTLSource       string            `yaml:"ttl_source"`
	}
	if err := validateSpecSection(sources[questionSpecPath], questionSpecPath, "runtime_contract.expected_answer_for_contract", &contract); err != nil {
		return err
	}
	const orchestrator = "specs/core/orchestrator.yaml"
	if err := validateSpecSection(sources[orchestrator], orchestrator, "bot_model_limits", &botModelLimits{}); err != nil {
		return err
	}
	const dates = "specs/modules/shared/date-normalization.yaml"
	if err := validateSpecSection(sources[dates], dates, "runtime_contract.bot_calendar", &botCalendar{}); err != nil {
		return err
	}
	return validateInputTypes(contract.SourceMapping, map[string]string{
		"missing_service": "service", "missing_branch": "branch", "missing_date": "date",
		"missing_master": "master", "missing_phone": "phone", "missing_time": "time_preference",
		"missing_date_and_time": "date_time_preference",
	}, questionSpecPath, "runtime_contract.expected_answer_for_contract.source_mapping")
}

func validateInputTypes(actual, expected map[string]string, path, key string) error {
	for name, want := range expected {
		if actual[name] != want {
			return fmt.Errorf("%s: %s.%s requires %s", path, key, name, want)
		}
	}
	for name := range actual {
		if _, ok := expected[name]; !ok {
			return fmt.Errorf("%s: unknown field %s.%s", path, key, name)
		}
	}
	return nil
}

// Strict decoding applies only to executable sections in a mixed documentation/spec file.
func decodeRuntimeBlock(node yaml.Node, path, key string, target any) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: %s requires a mapping", path, key)
	}
	data, err := yaml.Marshal(&node)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", path, key, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%s: %s: %w", path, key, err)
	}
	return nil
}

func validateSpecSection(source, path, key string, target any) error {
	var doc map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(source), &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	node := doc[key]
	if field, ok := strings.CutPrefix(key, "runtime_contract."); ok {
		var runtime map[string]yaml.Node
		contract := doc["runtime_contract"]
		if err := contract.Decode(&runtime); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		node = runtime[field]
	}
	return decodeRuntimeBlock(node, path, key, target)
}
