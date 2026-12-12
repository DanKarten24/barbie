package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const routerExpectedAnswerRuleID = "router.runtime_contract.validation.message_relation_check.expected_answer_rule"

const uxSpecRuleID = "conversation-ux-layer-spec.prompt_behavior"

var normalizationSpecs = map[string][]string{
	pilotBranchInstruction:  {"branch-normalization", "date-normalization"},
	pilotServiceInstruction: {"service-normalization"},
	pilotTimingInstruction:  {"master-normalization", "date-normalization"},
}

const slotOfferSpecPath = "specs/modules/shared/slot-offer-formatting.yaml"
const flexibleRankingRuleID = "slot-offer-formatting.runtime_contract.pilot_flexible_ranking"

const slotOfferLimitRuleID = "slot-offer-formatting.runtime_contract.max_offer_options"

const nextQuestionRuleID = "next-best-question-builder.runtime_contract.expected_answer_for_contract.source_mapping"

const draftIntentActionsRuleID = "transitions.spec.draft_only_intent_actions"

const draftBookingStepsRuleID = "transitions.spec.draft_only_booking_steps"

var pilotBookingActions = []string{
	"ask_branch", "ask_service", "ask_date", "ask_date_month", "ask_date_days",
	"ask_master", "master_unavailable", "no_slots", "no_slots_in_range",
	"offer_slots", "ask_confirmation", "clarify_slot", "confirmed_in_test_only",
}

const draftOfferTTLRuleID = "transitions.spec.draft_only_offer_ttl_minutes"

const routerOutboundContextRuleID = "router.runtime_contract.validation.non_bot_outbound_context_check"

const routerSpecPath = "specs/core/router.yaml"
const promoSpecPath = "specs/modules/intent/promo-welcome.yaml"
const cancelSpecPath = "specs/modules/intent/intent-booking-cancel.yaml"
const rescheduleSpecPath = "specs/modules/intent/intent-booking-reschedule.yaml"
const appointmentSpecPath = "specs/modules/intent/appointment-check.yaml"
const complaintSpecPath = "specs/modules/intent/complaint-postservice.yaml"
const consultationSpecPath = "specs/modules/intent/consultation.yaml"
const branchInformationSpecPath = "specs/modules/intent/branch-hours.yaml"
const uxSpecPath = "specs/core/conversation_ux_layer.yaml"

const transitionSpecPath = "specs/matrices/transitions.yaml"
const draftBookingDecisionsRuleID = "transitions.spec.draft_only_booking_decisions"

type bookingDecisionRule struct {
	When string `yaml:"when"`
	All []string `yaml:"all"`
	Action string `yaml:"action"`
}

const draftFailureActionsRuleID = "transitions.spec.draft_only_failure_actions"

type pilotReadLimits struct {
	NearestDays              int `yaml:"nearest_days"`
	ExplicitRangeDays        int `yaml:"explicit_range_days"`
	AppointmentLookaheadDays int `yaml:"appointment_lookahead_days"`
	AppointmentHistoryDays   int `yaml:"appointment_history_days"`
}

type pilotModelLimits struct {
	MaxAttempts int `yaml:"max_attempts"`
	AttemptTimeoutSeconds int `yaml:"attempt_timeout_seconds"`
	RetryDelayCapSeconds int `yaml:"retry_delay_cap_seconds"`
	TurnComponentTimeoutSeconds int `yaml:"turn_component_timeout_seconds"`
	NonRouterOutputTokens int `yaml:"non_router_output_tokens"`
	NormalizationOutputTokens *int `yaml:"normalization_output_tokens"`
	DraftMaxCharacters int `yaml:"draft_max_characters"`
	CorrectionInstruction string `yaml:"correction_instruction"`
}

const routerCourtesyRuleID = "router.pilot_courtesy_pattern"

const pilotCalendarRuleID = "date-normalization.runtime_contract.pilot_calendar"

type pilotMonthPart struct {
	FirstDay int `yaml:"first_day"`
	LastDay int `yaml:"last_day"`
}

type pilotDayRelation struct {
	Field string `yaml:"field"`
	OffsetDays int `yaml:"offset_days"`
}

type pilotCalendar struct {
	MonthParts map[string]pilotMonthPart `yaml:"month_parts"`
	DayRelations map[string]pilotDayRelation `yaml:"day_relations"`
}

type specBundle struct {
	historyOrdinals []string
	historyFilters []string
	flexibleRanking string
	calendar pilotCalendar
	courtesyPattern *regexp.Regexp
	readLimits pilotReadLimits
	modelLimits pilotModelLimits
	failureActions map[string]string
	bookingDecisions map[string][]bookingDecisionRule
	prompts map[string]string
	outboundContextRules []string
	offerTTLMinutes int
	bookingSteps map[string]string
	intents            []string
	intentActions      map[string]string
	expectedAnswerByMissing map[string]string
	maxOfferOptions int
	normalizationRules map[string][]string
	uxRules                  []string
	routerExpectedAnswerRule string
	FormatVersion int               `json:"format_version"`
	Sources       map[string]string `json:"sources"`
	SHA256        string            `json:"sha256,omitempty"`
}

// Loaded once at startup and shared read-only by all turns.
var activeSpecBundle *specBundle

func loadSpecBundle(path string) (*specBundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var bundle specBundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		return nil, err
	}
	if bundle.FormatVersion != 1 || len(bundle.Sources) == 0 {
		return nil, errors.New("unsupported or empty spec bundle")
	}
	digest := bundle.SHA256
	bundle.SHA256 = ""
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(bundle); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(bytes.TrimSuffix(canonical.Bytes(), []byte("\n")))
	if digest != hex.EncodeToString(sum[:]) {
		return nil, errors.New("spec bundle checksum mismatch")
	}
	bundle.SHA256 = digest
	return compileSpecBundle(bundle)
}

func compileSpecBundle(bundle specBundle) (*specBundle, error) {
	var err error
	var router struct {
		CourtesyPattern string `yaml:"pilot_courtesy_pattern"`
		RuntimeContract struct {
			Validation struct {
				OutboundContext struct {
				Rules []string `yaml:"rules"`
				Precedence []string `yaml:"context_precedence"`
			} `yaml:"non_bot_outbound_context_check"`
			MessageRelationCheck struct {
					ExpectedAnswerRule string `yaml:"expected_answer_rule"`
				} `yaml:"message_relation_check"`
			} `yaml:"validation"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/core/router.yaml"]), &router); err != nil {
		return nil, errors.New("invalid Router spec")
	}
	if router.CourtesyPattern == "" {
		return nil, errors.New("missing " + routerCourtesyRuleID)
	}
	bundle.courtesyPattern, err = regexp.Compile(router.CourtesyPattern)
	if err != nil || bundle.courtesyPattern.MatchString("") {
		return nil, errors.New("invalid " + routerCourtesyRuleID)
	}
	context := router.RuntimeContract.Validation.OutboundContext
	if len(context.Rules) == 0 || len(context.Precedence) == 0 {
		return nil, errors.New("missing " + routerOutboundContextRuleID)
	}
	bundle.outboundContextRules = append(slices.Clone(context.Rules), "Context precedence:")
	bundle.outboundContextRules = append(bundle.outboundContextRules, context.Precedence...)
	bundle.routerExpectedAnswerRule = router.RuntimeContract.Validation.MessageRelationCheck.ExpectedAnswerRule
	if bundle.routerExpectedAnswerRule == "" {
		return nil, errors.New("missing " + routerExpectedAnswerRuleID)
	}
	var ux struct {
		PromptBehavior struct {
			Rules         []string `yaml:"rules"`
			ResponseShape struct {
				PreferredOrder []string `yaml:"preferred_order"`
				Rules          []string `yaml:"rules"`
			} `yaml:"response_shape"`
		} `yaml:"prompt_behavior"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/core/conversation_ux_layer.yaml"]), &ux); err != nil {
		return nil, errors.New("invalid Conversation UX spec")
	}
	behavior := ux.PromptBehavior
	if len(behavior.Rules) == 0 || len(behavior.ResponseShape.PreferredOrder) == 0 || len(behavior.ResponseShape.Rules) == 0 {
		return nil, errors.New("missing rules in " + uxSpecRuleID)
	}
	bundle.uxRules = append(bundle.uxRules, behavior.Rules...)
	bundle.uxRules = append(bundle.uxRules, "Preferred response order:")
	bundle.uxRules = append(bundle.uxRules, behavior.ResponseShape.PreferredOrder...)
	bundle.uxRules = append(bundle.uxRules, behavior.ResponseShape.Rules...)
	bundle.normalizationRules = make(map[string][]string, len(normalizationSpecs))
	for stage, modules := range normalizationSpecs {
		for _, module := range modules {
			var spec struct {
				PromptBehavior struct {
					Rules []string `yaml:"rules"`
				} `yaml:"prompt_behavior"`
			}
			path := "specs/modules/shared/" + module + ".yaml"
			if err := yaml.Unmarshal([]byte(bundle.Sources[path]), &spec); err != nil || len(spec.PromptBehavior.Rules) == 0 {
				return nil, errors.New("invalid or missing prompt_behavior.rules in " + path)
			}
			for _, rule := range spec.PromptBehavior.Rules {
				if !slices.Contains(bundle.normalizationRules[stage], rule) {
					bundle.normalizationRules[stage] = append(bundle.normalizationRules[stage], rule)
				}
			}
		}
	}
	var offer struct {
		RuntimeContract struct {
			MaxOfferOptions int `yaml:"max_offer_options"`
			FlexibleRanking string `yaml:"pilot_flexible_ranking"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources[slotOfferSpecPath]), &offer); err != nil {
		return nil, errors.New("invalid slot offer spec")
	}
	bundle.flexibleRanking = offer.RuntimeContract.FlexibleRanking
	if bundle.flexibleRanking != "earliest_per_branch" && bundle.flexibleRanking != "earliest" {
		return nil, errors.New("invalid " + flexibleRankingRuleID)
	}
	bundle.maxOfferOptions = offer.RuntimeContract.MaxOfferOptions
	if bundle.maxOfferOptions < 1 {
		return nil, errors.New("missing or invalid " + slotOfferLimitRuleID)
	}
	var questions struct {
		RuntimeContract struct {
			ExpectedAnswer struct {
				AllowedValues []string          `yaml:"allowed_values"`
				SourceMapping map[string]string `yaml:"source_mapping"`
			} `yaml:"expected_answer_for_contract"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/modules/shared/next-best-question-builder.yaml"]), &questions); err != nil {
		return nil, errors.New("invalid next-best-question-builder spec")
	}
	answers := questions.RuntimeContract.ExpectedAnswer
	for _, key := range []string{"missing_service", "missing_branch", "missing_date", "missing_master"} {
		value := answers.SourceMapping[key]
		if value == "" || !slices.Contains(answers.AllowedValues, value) {
			return nil, errors.New("missing or invalid " + nextQuestionRuleID + "." + key)
		}
	}
	bundle.expectedAnswerByMissing = answers.SourceMapping
	var transitions struct {
		Spec struct {
			IntentCatalog struct {
				Modules []struct {
					TargetModuleID string `yaml:"target_module_id"`
				} `yaml:"modules"`
			} `yaml:"intent_catalog"`
			OfferTTLMinutes int `yaml:"draft_only_offer_ttl_minutes"`
			ReadLimits pilotReadLimits `yaml:"draft_only_read_limits"`
			Steps map[string]string `yaml:"draft_only_booking_steps"`
			Actions map[string]string `yaml:"draft_only_intent_actions"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/matrices/transitions.yaml"]), &transitions); err != nil {
		return nil, errors.New("invalid transition matrix")
	}
	for _, module := range transitions.Spec.IntentCatalog.Modules {
		if module.TargetModuleID == "" || slices.Contains(bundle.intents, module.TargetModuleID) ||
			module.TargetModuleID == "handoff" || module.TargetModuleID == "unknown" {
			return nil, errors.New("invalid or duplicate transition matrix intent")
		}
		bundle.intents = append(bundle.intents, module.TargetModuleID)
	}
	if len(bundle.intents) == 0 {
		return nil, errors.New("empty transition matrix intent catalog")
	}
	bundle.intents = append(bundle.intents, "handoff", "unknown")
	bundle.intentActions = transitions.Spec.Actions
	if len(bundle.intentActions) != len(bundle.intents) {
		return nil, errors.New("incomplete or unknown intents in " + draftIntentActionsRuleID)
	}
	for _, intent := range bundle.intents {
		switch bundle.intentActions[intent] {
		case "start_booking":
			if intent != "intent_booking_create" {
				return nil, errors.New("booking transition incompatible with intent " + intent)
			}
		case "read_promo_information", "check_loyalty_source":
			if (bundle.intentActions[intent] == "read_promo_information" && intent != "intent_promo_welcome") ||
				(bundle.intentActions[intent] == "check_loyalty_source" && intent != "intent_loyalty_samosale") {
				return nil, errors.New("promo or loyalty transition incompatible with intent " + intent)
			}
		case "prepare_cancel", "prepare_reschedule":
			if (bundle.intentActions[intent] == "prepare_cancel" && intent != "intent_booking_cancel") ||
				(bundle.intentActions[intent] == "prepare_reschedule" && intent != "intent_booking_reschedule") {
				return nil, errors.New("mutation preparation incompatible with intent " + intent)
			}
		case "read_appointment_information":
			if intent != "intent_appointment_check" {
				return nil, errors.New("appointment information transition incompatible with intent " + intent)
			}
		case "triage_complaint":
			if intent != "intent_complaint_postservice" {
				return nil, errors.New("complaint transition incompatible with intent " + intent)
			}
		case "read_service_information":
			if intent != "intent_consultation" {
				return nil, errors.New("service information transition incompatible with intent " + intent)
			}
		case "read_branch_information":
			if intent != "intent_branch_hours" {
				return nil, errors.New("branch information transition incompatible with intent " + intent)
			}
		case "clarify_intent", "handoff":
		default:
			return nil, errors.New("invalid transition action for intent " + intent)
		}
	}
	bundle.readLimits = transitions.Spec.ReadLimits
	read := bundle.readLimits
	if read.NearestDays < 1 || read.NearestDays > read.ExplicitRangeDays || read.ExplicitRangeDays > 31 ||
		read.AppointmentLookaheadDays < 1 || read.AppointmentLookaheadDays > 365 ||
		read.AppointmentHistoryDays < 1 || read.AppointmentHistoryDays > 365 {
		return nil, errors.New("invalid draft_only_read_limits in " + transitionSpecPath)
	}
	var orchestrator struct {
		ModelLimits pilotModelLimits `yaml:"pilot_model_limits"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/core/orchestrator.yaml"]), &orchestrator); err != nil {
		return nil, errors.New("invalid pilot_model_limits in orchestrator spec")
	}
	limits := orchestrator.ModelLimits
	if limits.MaxAttempts < 1 || limits.MaxAttempts > 10 || limits.AttemptTimeoutSeconds < 1 ||
		limits.AttemptTimeoutSeconds > 120 || limits.RetryDelayCapSeconds < 1 || limits.RetryDelayCapSeconds > 120 ||
		limits.TurnComponentTimeoutSeconds < limits.AttemptTimeoutSeconds || limits.TurnComponentTimeoutSeconds > 900 ||
		limits.NonRouterOutputTokens < 1 || limits.NonRouterOutputTokens > 8192 ||
		limits.NormalizationOutputTokens == nil || *limits.NormalizationOutputTokens < 0 || *limits.NormalizationOutputTokens > 8192 ||
		limits.DraftMaxCharacters < 1 || limits.DraftMaxCharacters > 8192 || strings.TrimSpace(limits.CorrectionInstruction) == "" {
		return nil, errors.New("invalid pilot_model_limits in orchestrator spec")
	}
	bundle.modelLimits = limits
	bundle.offerTTLMinutes = transitions.Spec.OfferTTLMinutes
	if bundle.offerTTLMinutes < 1 || bundle.offerTTLMinutes > 30 {
		return nil, errors.New("invalid " + draftOfferTTLRuleID + ": expected 1 to 30 minutes")
	}
	bundle.bookingSteps = transitions.Spec.Steps
	if len(bundle.bookingSteps) != len(pilotBookingActions) {
		return nil, errors.New("incomplete or unknown actions in " + draftBookingStepsRuleID)
	}
	for _, action := range pilotBookingActions {
		switch bundle.bookingSteps[action] {
		case "branch", "service", "date", "master", "slot", "confirmation", "confirmed_draft":
		default:
			return nil, errors.New("invalid next step for " + action)
		}
	}
	bundle.failureActions, err = loadFailureActions(bundle.Sources[transitionSpecPath])
	if err != nil {
		return nil, err
	}
	bundle.bookingDecisions, err = loadBookingDecisions(bundle.Sources[transitionSpecPath])
	if err != nil {
		return nil, err
	}
	bundle.calendar, err = loadPilotCalendar(bundle.Sources["specs/modules/shared/date-normalization.yaml"])
	if err != nil {
		return nil, err
	}
	var appointment struct {
		Runtime struct {
			History struct {
				Fields struct {
					Ordinal struct {
						AllowedValues []string `yaml:"allowed_values"`
					} `yaml:"ordinal"`
					Filters struct {
						AllowedValues []string `yaml:"allowed_values"`
					} `yaml:"filters"`
				} `yaml:"fields"`
			} `yaml:"history_query_contract"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources[appointmentSpecPath]), &appointment); err != nil {
		return nil, errors.New("invalid appointment history contract")
	}
	bundle.historyOrdinals = appointment.Runtime.History.Fields.Ordinal.AllowedValues
	for _, implemented := range []string{"date", "date_range", "service", "service_group", "branch", "master"} {
		if slices.Contains(appointment.Runtime.History.Fields.Filters.AllowedValues, implemented) {
			bundle.historyFilters = append(bundle.historyFilters, implemented)
		}
	}
	if !slices.Contains(bundle.historyOrdinals, "last") {
		return nil, errors.New("missing last in appointment history ordinal contract")
	}
	bundle.prompts, err = loadPilotPrompts(bundle.Sources)
	if err != nil {
		return nil, err
	}
	return &bundle, nil
}


func pilotPrompt(key string) string {
	return activeSpecBundle.prompts[key]
}

func loadPilotPrompts(sources map[string]string) (map[string]string, error) {
	prompts := make(map[string]string)
	for _, source := range []struct {
		path string
		keys []string
	}{
		{routerSpecPath, []string{pilotRouterInstruction, pilotBranchInstruction, pilotServiceInstruction, pilotTimingInstruction}},
		{uxSpecPath, []string{"ux"}},
		{slotOfferSpecPath, []string{"flexible_offer_heading", "flexible_clarify_heading", "flexible_offer_question", "flexible_empty_range"}},
		{branchInformationSpecPath, []string{pilotBranchInformationInstruction}},
		{consultationSpecPath, []string{pilotServiceInformationInstruction}},
		{complaintSpecPath, []string{pilotComplaintInstruction, "complaint_context_question"}},
		{appointmentSpecPath, []string{pilotAppointmentInstruction, "appointment_phone_question"}},
		{cancelSpecPath, []string{"prepare_cancel"}},
		{promoSpecPath, []string{pilotPromoInstruction, "welcome_explanation"}},
		{rescheduleSpecPath, []string{"prepare_reschedule"}},
	} {
		var document struct {
			Prompts map[string]string `yaml:"pilot_prompts"`
		}
		if err := yaml.Unmarshal([]byte(sources[source.path]), &document); err != nil {
			return nil, errors.New("invalid pilot_prompts in " + source.path)
		}
		for _, key := range source.keys {
			if strings.TrimSpace(document.Prompts[key]) == "" {
				return nil, errors.New("missing pilot_prompts." + key + " in " + source.path)
			}
			prompts[key] = document.Prompts[key]
		}
	}
	return prompts, nil
}

func loadBookingDecisions(source string) (map[string][]bookingDecisionRule, error) {
	var matrix struct {
		Spec struct {
			Decisions map[string][]bookingDecisionRule `yaml:"draft_only_booking_decisions"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(source), &matrix); err != nil {
		return nil, err
	}
	expected := map[string]map[string]string{
		"flexible_date_source": {"exact_date_present": "replace_with_exact_date", "date_range_present": "replace_with_date_range",
			"nearest_requested": "clear_dates", "": "retain_dates"},
		"flexible_nearest_mode": {"exact_date_present": "disable_nearest", "nearest_requested": "enable_nearest", "": "retain_nearest"},
		"flexible_time_source": {"time_constraint_present": "replace_time_constraint", "": "retain_time_constraint"},
		"flexible_saved_parameters": {"same_saved_branch": "use_main_state", "branch_snapshot_available": "use_branch_snapshot",
			"": "start_without_saved_parameters"},
		"flexible_before_search": {"master_missing": "master_unavailable", "branch_missing": "ask_branch", "service_missing": "ask_service", "date_missing": "ask_date", "": "search_slots"},
		"promo_information": {"general_welcome_question": "explain_general_welcome", "": "handoff"},
		"loyalty_information": {"samosale_unavailable": "handoff", "": "handoff"},
		"appointment_lookup_scope": {"records_adapter_missing": "handoff", "lookup_mode_unsupported": "handoff",
			"requested_fact_unsupported": "handoff", "mutation_scope_unsupported": "handoff", "target_date_invalid": "handoff", "identity_missing": "ask_appointment_phone", "branch_unresolved": "handoff", "": "lookup_appointment"},
		"cancellation_disambiguation": {"first_ambiguous_cancel": "ask_cancel_choice", "": "continue_mutation_result"},
		"appointment_mutation_result": {"record_unresolved": "handoff", "reschedule_supported": "check_replacement_slots", "": "prepare_cancel_handoff"},
		"replacement_search": {"target_in_past": "keep_handoff", "service_scope_missing": "keep_handoff",
			"master_scope_missing": "keep_handoff", "": "search_slots"},
		"history_group_scope": {"group_unresolved": "handoff", "category_coverage_incomplete": "handoff", "": "use_group_matches"},
		"appointment_record_selection": {"records_missing": "handoff", "current_record_ambiguous": "handoff",
			"latest_visit_ambiguous": "handoff", "": "select_record"},
		"appointment_lookup_result": {"record_unresolved": "handoff", "": "answer_appointment_information"},
		"complaint_triage": {"escalation_required": "handoff", "missing_context_safe_to_ask": "ask_complaint_context", "": "handoff"},
		"consultation_scope": {"requires_human": "handoff", "no_catalog_fact_requested": "handoff",
			"branch_unresolved": "ask_branch", "": "read_service_catalog"},
		"consultation_facts": {"service_unresolved": "ask_service", "price_unavailable": "handoff",
			"duration_unavailable": "handoff", "": "answer_service_information"},
		"branch_information": {"special_schedule_or_access_issue": "handoff", "no_matching_branches": "clarify_intent",
			"no_branch_fact_requested": "clarify_intent", "facts_unavailable": "handoff", "": "answer_branch_information"},
		"booking_path": {"several_branches": "use_flexible_search", "nearest_for_known_branch": "use_flexible_search",
			"range_for_known_branch": "use_flexible_search", "prior_flexible_scope": "use_flexible_search", "": "use_single_branch_search"},
		"booking_advisory": {"ambiguous_slot_reply": "clarify_slot", "": "continue_booking"},
		"day_reference": {"explicit_month_present": "leave_date_unresolved", "ordinal_day_unresolved": "leave_date_unresolved",
			"conflicting_history": "leave_date_unresolved", "valid_history_date": "use_history_date",
			"valid_current_month_date": "use_current_month_date", "": "leave_date_unresolved"},
		"date_clarification": {"month_known": "ask_date_days", "history_month_conflict": "ask_date_month",
			"history_month_known": "ask_date_days", "": "ask_date_month"},
		"timing_resolution": {"date_ambiguous": "clarify_date", "range_requested": "use_flexible_search", "": "merge_timing"},
		"branch_scope_source": {"explicit_branch_scope": "use_explicit_scope", "": "retain_branch_scope"},
		"single_branch_source": {"explicit_branch": "use_explicit_branch", "saved_branch": "validate_saved_branch",
			"only_catalog_branch": "use_catalog_branch", "": "leave_branch_unresolved"},
		"service_source": {"explicit_service": "use_explicit_service", "": "validate_saved_service"},
		"master_source": {"explicit_master": "use_explicit_master", "any_master": "clear_master", "": "validate_saved_master"},
		"timing_source": {"timing_value_present": "use_timing_value", "": "use_branch_value"},
		"flexible_search_day": {"matches_found": "return_matches", "": "continue_search"},
		"after_initial_parameters": {"service_request_missing": "ask_service", "": "continue_booking"},
		"after_branch_resolution": {"branch_changed": "reset_branch_dependents", "": "keep_parameters"},
		"branch_question": {"branch_missing": "ask_branch", "": "read_service_catalog"},
		"after_service_resolution": {"service_changed": "reset_service_dependents", "": "keep_parameters"},
		"service_question": {"service_missing": "ask_service", "": "read_master_directory"},
		"after_booking_parameter_change": {"date_changed": "clear_offer", "time_constraint_changed": "clear_offer", "master_changed": "clear_offer", "alternative_requested": "clear_offer", "": "keep_offer"},
		"before_confirmation": {"current_offer_confirmed": "recheck_slot", "": "search_slots"},
		"after_confirmation_recheck": {"read_failed": "handoff", "selected_slot_available": "confirmed_in_test_only", "": "search_new_slots"},
		"flexible_before_recheck": {"selection_matches_current_offer": "recheck_slot", "": "search_slots"},
		"flexible_after_recheck": {"unique_selected_slot": "ask_confirmation", "multiple_selected_slots": "clarify_slot", "": "search_slots"},
		"flexible_after_search": {"no_slots_in_range": "no_slots_in_range", "no_slots": "no_slots", "": "offer_slots"},
		"before_search": {"price_only": "answer_price", "date_missing": "ask_date", "": "search_slots"},
		"after_search": {"no_slots": "no_slots", "unique_selected_slot": "ask_confirmation", "multiple_selected_slots": "ask_master", "": "offer_slots"},
	}
	compoundFacts := map[string][]string{
		"first_ambiguous_cancel": {"cancel_requested", "several_current_records", "no_previous_cancel_question"},
		"price_unavailable": {"price_requested", "price_missing"},
		"duration_unavailable": {"duration_requested", "duration_missing"},
		"date_ambiguous": {"no_branch_date", "date_needs_clarification"},
		"range_requested": {"no_branch_date", "date_range_present"},
		"nearest_for_known_branch": {"branch_available", "wants_nearest"},
		"range_for_known_branch": {"branch_available", "has_date_range"},
		"prior_flexible_scope": {"branch_available", "previously_flexible"},
		"ambiguous_slot_reply": {"model_suggests_clarification", "date_context_resolved", "no_new_date_range",
			"no_new_branch", "no_new_date", "no_new_time", "no_master_preference_change", "no_alternative", "no_secondary_intent", "awaiting_slot"},
		"service_request_missing": {"date_context_resolved", "service_wording_missing", "saved_service_missing",
			"no_branch_resolution", "no_saved_branch", "multiple_branches"},
		"current_offer_confirmed": {"explicit_confirmation", "no_new_time", "selected_slot_present", "offer_present", "awaiting_confirmation", "same_offer"},
		"selection_matches_current_offer": {"time_requested", "awaiting_selection", "offer_present", "offer_fresh",
			"same_date_constraints", "same_time_constraint", "no_alternative", "no_nearest_request"},
		"price_only": {"price_requested", "offer_unchanged", "step_unchanged", "no_new_date",
			"no_new_time", "no_new_time_bound", "no_confirmation"},
	}
	decisions := matrix.Spec.Decisions
	if len(decisions) != len(expected) {
		return nil, errors.New("invalid checkpoints in " + draftBookingDecisionsRuleID)
	}
	for checkpoint, available := range expected {
		rules := decisions[checkpoint]
		seen := make(map[string]bool)
		for index, rule := range rules {
			if rule.Action == "" || available[rule.When] != rule.Action || seen[rule.When] ||
				(rule.When == "") != (index == len(rules)-1) {
				return nil, errors.New("invalid rule in " + draftBookingDecisionsRuleID + "." + checkpoint)
			}
			allowedFacts := compoundFacts[rule.When]
			if (len(allowedFacts) == 0) != (len(rule.All) == 0) {
				return nil, errors.New("unexpected or missing all in " + draftBookingDecisionsRuleID + "." + rule.When)
			}
			seenFacts := make(map[string]bool)
			for _, fact := range rule.All {
				if !slices.Contains(allowedFacts, fact) || seenFacts[fact] {
					return nil, errors.New("invalid or duplicate fact " + fact + " in " + rule.When)
				}
				seenFacts[fact] = true
			}
			switch rule.When {
			case "current_offer_confirmed", "selection_matches_current_offer", "price_unavailable", "duration_unavailable":
				if len(seenFacts) != len(allowedFacts) {
					return nil, errors.New("missing required fact in " + rule.When)
				}
			}
			seen[rule.When] = true
		}
		if len(seen) != len(available) {
			return nil, errors.New("incomplete rules in " + draftBookingDecisionsRuleID + "." + checkpoint)
		}
	}
	return decisions, nil
}

func selectBookingDecision(rules []bookingDecisionRule, facts map[string]bool) bookingDecisionRule {
	for _, rule := range rules {
		if len(rule.All) != 0 {
			matches := true
			for _, fact := range rule.All {
				if !facts[fact] {
					matches = false
					break
				}
			}
			if matches {
				return rule
			}
		} else if rule.When == "" || facts[rule.When] {
			return rule
		}
	}
	panic("booking decisions require a default")
}

func loadFailureActions(source string) (map[string]string, error) {
	var matrix struct {
		Spec struct {
			Actions map[string]string `yaml:"draft_only_failure_actions"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(source), &matrix); err != nil {
		return nil, err
	}
	actions := matrix.Spec.Actions
	terminalReasons := []string{"routing_unavailable", "branch_lookup_failed", "branch_not_configured",
		"normalization_unavailable", "catalog_unavailable", "masters_unavailable", "slot_recheck_failed", "slot_query_failed"}
	if len(actions) != len(terminalReasons)+2 {
		return nil, errors.New("incomplete or unknown reasons in " + draftFailureActionsRuleID)
	}
	for _, reason := range terminalReasons {
		switch actions[reason] {
		case "handoff", "clarify_intent":
		default:
			return nil, errors.New("invalid failure action for " + reason)
		}
	}
	if actions["advice_unavailable"] != "continue" || actions["draft_invalid_or_unavailable"] != "restore_state" {
		return nil, errors.New("invalid advisory or draft action in " + draftFailureActionsRuleID)
	}
	return actions, nil
}

func loadPilotCalendar(source string) (pilotCalendar, error) {
	var spec struct {
		Runtime struct {
			Calendar pilotCalendar `yaml:"pilot_calendar"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(source), &spec); err != nil {
		return pilotCalendar{}, err
	}
	rules := spec.Runtime.Calendar
	if len(rules.MonthParts) != 4 || len(rules.DayRelations) != 4 {
		return pilotCalendar{}, errors.New("incomplete " + pilotCalendarRuleID)
	}
	for _, name := range []string{"whole", "start", "middle", "end"} {
		part := rules.MonthParts[name]
		for days := 28; days <= 31; days++ {
			from, to := calendarDay(part.FirstDay, days), calendarDay(part.LastDay, days)
			if from < 1 || to > days || from > to {
				return pilotCalendar{}, errors.New("invalid calendar interval for " + name)
			}
		}
	}
	for _, word := range []string{"после", "с", "до", "по"} {
		relation := rules.DayRelations[word]
		if (relation.Field != "from" && relation.Field != "to") || relation.OffsetDays < -1 || relation.OffsetDays > 1 {
			return pilotCalendar{}, errors.New("invalid calendar relation for " + word)
		}
	}
	return rules, nil
}

func calendarDay(day, monthLength int) int {
	if day < 0 {
		return monthLength + day + 1
	}
	return day
}
