package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const routerExpectedAnswerRuleID = "router.runtime_contract.validation.message_relation_check.expected_answer_rule"

const uxSpecRuleID = "conversation-ux-layer-spec.prompt_behavior"

const slotOfferSpecPath = "specs/modules/shared/slot-offer-formatting.yaml"
const flexibleRankingRuleID = "slot-offer-formatting.runtime_contract.bot_flexible_ranking"

const slotOfferLimitRuleID = "slot-offer-formatting.runtime_contract.max_offer_options"

const nextQuestionRuleID = "next-best-question-builder.runtime_contract.expected_answer_for_contract.source_mapping"

const draftIntentActionsRuleID = "transitions.spec.draft_only_intent_actions"

const draftBookingStepsRuleID = "transitions.spec.draft_only_booking_steps"

const draftOfferTTLRuleID = "transitions.spec.draft_only_selection_ttl_minutes"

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
	ID string `yaml:"id"`
	All []string `yaml:"all"`
	Action string `yaml:"action"`
}

const draftFailureActionsRuleID = "transitions.spec.draft_only_failure_actions"

type botReadLimits struct {
	NearestDays              int `yaml:"nearest_days"`
	ExplicitRangeDays        int `yaml:"explicit_range_days"`
	AppointmentLookaheadDays int `yaml:"appointment_lookahead_days"`
	AppointmentHistoryDays   int `yaml:"appointment_history_days"`
}

type botModelLimits struct {
	DraftWorkers int `yaml:"draft_workers"`
	DraftClaims int `yaml:"draft_claim_attempts"`
	DraftDelay int `yaml:"draft_delay_minutes"`
	DraftFreshHours int `yaml:"draft_fresh_hours"`
	DraftWarnMinutes int `yaml:"draft_warn_minutes"`
	DraftJobSeconds int `yaml:"draft_job_seconds"`
	QualityHistoryMessages int `yaml:"quality_history_messages"`
	QualityOutputTokens int `yaml:"quality_output_tokens"`
	QualityConcurrency int `yaml:"quality_concurrency"`
	QualityBatchSeconds int `yaml:"quality_batch_seconds"`
	QualityCheckSeconds int `yaml:"quality_check_seconds"`
	MemoryBatchMessages int `yaml:"memory_batch_messages"`
	MemoryBatchBytes int `yaml:"memory_batch_bytes"`
	MemoryContextMessages int `yaml:"memory_context_messages"`
	MemoryValueCharacters int `yaml:"memory_value_characters"`
	RecentMessages int `yaml:"recent_messages"`
	HistoryContextBytes int `yaml:"history_context_bytes"`
	HistoryReferenceLines int `yaml:"history_reference_lines"`
	HistoryReferenceRadius int `yaml:"history_reference_radius"`
	HistoryRefreshAttempts int `yaml:"history_refresh_attempts"`
	ProfileTimeoutSeconds int `yaml:"profile_timeout_seconds"`
	RetryInitialSeconds int `yaml:"retry_initial_seconds"`
	MaxCorrections int `yaml:"max_corrections"`
	NormalizationIdenticalRepeats *int `yaml:"normalization_identical_repeats"`
	RouterOutputTokens *int `yaml:"router_output_tokens"`
	MaxAttempts int `yaml:"max_attempts"`
	AttemptTimeoutSeconds int `yaml:"attempt_timeout_seconds"`
	RetryDelayCapSeconds int `yaml:"retry_delay_cap_seconds"`
	TurnComponentTimeoutSeconds int `yaml:"turn_component_timeout_seconds"`
	NonRouterOutputTokens int `yaml:"non_router_output_tokens"`
	DraftOutputTokens int `yaml:"draft_output_tokens"`
	DraftAttemptTimeoutSeconds int `yaml:"draft_attempt_timeout_seconds"`
	NormalizationOutputTokens *int `yaml:"normalization_output_tokens"`
	DraftMaxCharacters int `yaml:"draft_max_characters"`
	CorrectionInstruction string `yaml:"correction_instruction"`
}


const botCalendarRuleID = "date-normalization.runtime_contract.bot_calendar"

type botMonthPart struct {
	FirstDay int `yaml:"first_day"`
	LastDay int `yaml:"last_day"`
}

type botDayRelation struct {
	Field string `yaml:"field"`
	OffsetDays int `yaml:"offset_days"`
}

type botCalendar struct {
	MonthParts map[string]botMonthPart `yaml:"month_parts"`
	DayRelations map[string]botDayRelation `yaml:"day_relations"`
}

type dailyGreetingPolicy struct {
	Enabled bool `yaml:"enabled"`
	Named string `yaml:"named"`
	FirstNames firstNamePolicy `yaml:"first_names"`
	Periods []struct {
		FromHour int    `yaml:"from_hour"`
		Text     string `yaml:"text"`
	} `yaml:"periods"`
}

func (p *dailyGreetingPolicy) compile(source string) error {
	if err := validateSpecSection(source, uxSpecPath, "runtime_contract.daily_greeting", p); err != nil {
		return err
	}
	if strings.Count(p.Named, "{greeting}") != 1 || strings.Count(p.Named, "{name}") != 1 || botDraftClock.MatchString(p.Named) {
		return errors.New("invalid daily_greeting.named")
	}
	if err := p.FirstNames.compile(); err != nil {
		return err
	}
	if len(p.Periods) == 0 || p.Periods[0].FromHour != 0 {
		return errors.New("daily_greeting must start at midnight")
	}
	last := -1
	for _, period := range p.Periods {
		if period.FromHour <= last || period.FromHour > 23 || strings.TrimSpace(period.Text) == "" || botDraftClock.MatchString(period.Text) {
			return errors.New("invalid daily_greeting period")
		}
		last = period.FromHour
	}
	return nil
}

type specBundle struct {
	replies replyPolicy
	language languagePolicy
	dialogPolicy dialogPolicy
	qualityCapacity chan struct{}
	alternativeExample BookingAlternative
	dailyGreeting dailyGreetingPolicy
	profile clientProfilePolicy
	bookingContext bookingContextPolicy
	baseServices baseServicePolicy
	historyOrdinals []string
	historyFilters []string
	flexibleRanking string
	timeSpread      slotTimeSpread
	calendar botCalendar
	searchPolicy bookingSearchPolicy
	readLimits botReadLimits
	modelLimits botModelLimits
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
	openRange openRangePolicy
	normalizationSpecs map[string][]string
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
	if err := validateRuntimeSources(bundle.Sources); err != nil {
		return nil, err
	}
	var err error
	bundle.prompts, err = loadBotPrompts(bundle.Sources)
	if err != nil {
		return nil, err
	}
	var router struct {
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
	context := router.RuntimeContract.Validation.OutboundContext
	if len(context.Rules) == 0 || len(context.Precedence) == 0 {
		return nil, errors.New("missing " + routerOutboundContextRuleID)
	}
	bundle.outboundContextRules = append(slices.Clone(context.Rules), bundle.prompts["context_precedence"])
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
	bundle.uxRules = append(bundle.uxRules, bundle.prompts["response_order"])
	bundle.uxRules = append(bundle.uxRules, behavior.ResponseShape.PreferredOrder...)
	bundle.uxRules = append(bundle.uxRules, behavior.ResponseShape.Rules...)
	var offer struct {
		RuntimeContract struct {
			MaxOfferOptions int `yaml:"max_offer_options"`
			OpenRange openRangePolicy `yaml:"open_range"`
			FlexibleRanking string `yaml:"bot_flexible_ranking"`
			TimeSpread *slotTimeSpread `yaml:"bot_time_spread"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources[slotOfferSpecPath]), &offer); err != nil {
		return nil, errors.New("invalid slot offer spec")
	}
	if spread := offer.RuntimeContract.TimeSpread; spread == nil || spread.SingleOfferSpanMinutes < 1 || spread.SingleOfferSpanMinutes >= 24*60 {
		return nil, errors.New("invalid slot-offer-formatting.runtime_contract.bot_time_spread.single_offer_span_minutes")
	} else {
		if spread.AfternoonHour < 1 || spread.EveningHour <= spread.AfternoonHour || spread.EveningHour > 23 ||
			spread.PreferredGapMinutes < 1 || spread.PreferredGapMinutes >= 24*60 {
			return nil, errors.New("invalid slot-offer-formatting.runtime_contract.bot_time_spread")
		}
		bundle.timeSpread = *spread
	}
	bundle.flexibleRanking = offer.RuntimeContract.FlexibleRanking
	if bundle.flexibleRanking != "diverse" && bundle.flexibleRanking != "earliest_per_branch" && bundle.flexibleRanking != "earliest" {
		return nil, errors.New("invalid " + flexibleRankingRuleID)
	}
	bundle.maxOfferOptions = offer.RuntimeContract.MaxOfferOptions
	bundle.openRange = offer.RuntimeContract.OpenRange
	if err := bundle.openRange.compile(); err != nil {
		return nil, err
	}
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
			OfferTTLMinutes int `yaml:"draft_only_selection_ttl_minutes"`
			SearchPolicy bookingSearchPolicy `yaml:"draft_only_search_policy"`
			ReadLimits botReadLimits `yaml:"draft_only_read_limits"`
			Steps map[string]string `yaml:"draft_only_booking_steps"`
			Actions map[string]string `yaml:"draft_only_intent_actions"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/matrices/transitions.yaml"]), &transitions); err != nil {
		return nil, errors.New("invalid transition matrix")
	}
	for _, module := range transitions.Spec.IntentCatalog.Modules {
		if module.TargetModuleID == "" || slices.Contains(bundle.intents, module.TargetModuleID) ||
			module.TargetModuleID == "handoff" || module.TargetModuleID == "unknown" || module.TargetModuleID == "no_reply" || module.TargetModuleID == "booking_declined" {
			return nil, errors.New("invalid or duplicate transition matrix intent")
		}
		bundle.intents = append(bundle.intents, module.TargetModuleID)
	}
	if len(bundle.intents) == 0 {
		return nil, errors.New("empty transition matrix intent catalog")
	}
	bundle.intents = append(bundle.intents, "handoff", "unknown", "no_reply", "booking_declined")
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
		case "close_booking_search":
			if intent != "booking_declined" {
				return nil, errors.New("close_booking_search transition incompatible with intent " + intent)
			}
		case "no_reply":
			if intent != "no_reply" {
				return nil, errors.New("no_reply transition incompatible with intent " + intent)
			}
		case "clarify_intent", "handoff":
			if intent == "no_reply" || intent == "booking_declined" {
				return nil, errors.New("invalid transition action for intent " + intent)
			}
		default:
			return nil, errors.New("invalid transition action for intent " + intent)
		}
	}
	bundle.searchPolicy = transitions.Spec.SearchPolicy
	bundle.readLimits = transitions.Spec.ReadLimits
	read := bundle.readLimits
	if read.NearestDays < 1 || read.NearestDays > read.ExplicitRangeDays || read.ExplicitRangeDays > 31 ||
		read.AppointmentLookaheadDays < 1 || read.AppointmentLookaheadDays > 365 ||
		read.AppointmentHistoryDays < 1 || read.AppointmentHistoryDays > 365 {
		return nil, errors.New("invalid draft_only_read_limits in " + transitionSpecPath)
	}
	var orchestrator struct {
		ModelLimits yaml.Node `yaml:"bot_model_limits"`
	}
	const orchestratorPath = "specs/core/orchestrator.yaml"
	source := bundle.Sources[orchestratorPath]
	if err := yaml.Unmarshal([]byte(source), &orchestrator); err != nil {
		return nil, errors.New("invalid bot_model_limits in orchestrator spec")
	}
	node := orchestrator.ModelLimits
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if key != "correction_instruction" && node.Content[i+1].ShortTag() != "!!int" {
			return nil, errors.New(orchestratorPath + ": expected integer in bot_model_limits." + key)
		}
	}
	var limits botModelLimits
	if err := node.Decode(&limits); err != nil {
		return nil, err
	}
	if limits.MaxAttempts < 1 || limits.MaxAttempts > 10 || limits.AttemptTimeoutSeconds < 1 ||
		limits.AttemptTimeoutSeconds > 120 || limits.RetryDelayCapSeconds < 1 || limits.RetryDelayCapSeconds > 120 ||
		limits.TurnComponentTimeoutSeconds < limits.AttemptTimeoutSeconds || limits.TurnComponentTimeoutSeconds > 900 ||
		limits.DraftOutputTokens < 1 || limits.DraftOutputTokens > 8192 ||
		limits.DraftAttemptTimeoutSeconds < 1 || limits.DraftAttemptTimeoutSeconds > min(120, limits.TurnComponentTimeoutSeconds) ||
		limits.NonRouterOutputTokens < 1 || limits.NonRouterOutputTokens > 8192 ||
		limits.NormalizationOutputTokens == nil || *limits.NormalizationOutputTokens < 0 || *limits.NormalizationOutputTokens > 8192 ||
		limits.DraftMaxCharacters < 1 || limits.DraftMaxCharacters > 8192 || strings.TrimSpace(limits.CorrectionInstruction) == "" {
		return nil, errors.New("invalid bot_model_limits in orchestrator spec")
	}
	if limits.QualityHistoryMessages < 1 || limits.QualityHistoryMessages > 500 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.quality_history_messages")
	}
	if limits.QualityOutputTokens < 1 || limits.QualityOutputTokens > 8192 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.quality_output_tokens")
	}
	if limits.QualityConcurrency < 1 || limits.QualityConcurrency > 64 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.quality_concurrency")
	}
	if limits.QualityBatchSeconds < 1 || limits.QualityBatchSeconds > 900 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.quality_batch_seconds")
	}
	if limits.QualityCheckSeconds < 1 || limits.QualityCheckSeconds > 300 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.quality_check_seconds")
	}
	if limits.MemoryBatchMessages < 1 || limits.MemoryBatchMessages > 500 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.memory_batch_messages")
	}
	if limits.MemoryBatchBytes < 1 || limits.MemoryBatchBytes > 1000000 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.memory_batch_bytes")
	}
	if limits.MemoryContextMessages < 1 || limits.MemoryContextMessages > 100 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.memory_context_messages")
	}
	if limits.MemoryValueCharacters < 1 || limits.MemoryValueCharacters > 8192 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.memory_value_characters")
	}
	if limits.RecentMessages < 1 || limits.RecentMessages > 500 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.recent_messages")
	}
	if limits.HistoryContextBytes < 1024 || limits.HistoryContextBytes > 262144 {
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.history_context_bytes")
	}
	if limits.HistoryReferenceLines < 1 || limits.HistoryReferenceLines > 100 {
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.history_reference_lines")
	}
	if limits.HistoryReferenceRadius < 1 || limits.HistoryReferenceRadius > limits.HistoryReferenceLines {
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.history_reference_radius")
	}
	for _, setting := range []struct {
		key string
		value, upper int
	}{
		{"draft_workers", limits.DraftWorkers, 8},
		{"draft_claim_attempts", limits.DraftClaims, 5},
		{"draft_fresh_hours", limits.DraftFreshHours, 24},
		{"draft_warn_minutes", limits.DraftWarnMinutes, 1440},
		{"draft_job_seconds", limits.DraftJobSeconds, 7200},
	} {
		if setting.value < 1 || setting.value > setting.upper {
			return nil, errors.New(orchestratorPath + ": invalid bot_model_limits." + setting.key)
		}
	}
	switch limits.DraftDelay {
	case 1, 2, 5, 10:
	default:
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.draft_delay_minutes")
	}
	if limits.HistoryRefreshAttempts < 1 || limits.HistoryRefreshAttempts > 4 {
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.history_refresh_attempts")
	}
	if limits.ProfileTimeoutSeconds < 1 || limits.ProfileTimeoutSeconds > 60 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.profile_timeout_seconds")
	}
	if limits.RetryInitialSeconds < 1 || limits.RetryInitialSeconds > 120 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.retry_initial_seconds")
	}
	if n := limits.NormalizationIdenticalRepeats; n == nil || *n < 0 || *n > 1 {
		return nil, errors.New(orchestratorPath + ": invalid bot_model_limits.normalization_identical_repeats")
	}
	if limits.MaxCorrections < 1 || limits.MaxCorrections > 10 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.max_corrections")
	}
	if limits.RouterOutputTokens == nil || *limits.RouterOutputTokens < 0 || *limits.RouterOutputTokens > 8192 {
		return nil, errors.New("specs/core/orchestrator.yaml: invalid bot_model_limits.router_output_tokens")
	}
	if limits.QualityCheckSeconds > limits.QualityBatchSeconds || limits.RetryInitialSeconds > limits.RetryDelayCapSeconds || limits.MaxCorrections > limits.MaxAttempts {
		return nil, errors.New("inconsistent timeouts or retries in orchestrator.bot_model_limits")
	}
	bundle.qualityCapacity = make(chan struct{}, limits.QualityConcurrency)
	bundle.modelLimits = limits
	var example struct {
		Dates []string `yaml:"dates"`
		After string `yaml:"after"`
	}
	if err := validateSpecSection(source, orchestratorPath, "bot_alternative_example", &example); err != nil {
		return nil, err
	}
	if _, err := time.Parse("15:04", example.After); err != nil || len(example.Dates) == 0 {
		return nil, errors.New("invalid bot_alternative_example")
	}
	for _, date := range example.Dates {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return nil, errors.New("invalid bot_alternative_example.dates")
		}
		bundle.alternativeExample.DateRanges = append(bundle.alternativeExample.DateRanges, BookingDateRange{From: date, To: date})
	}
	bundle.alternativeExample.TimeWindows = []BookingTimeWindow{{From: example.After, FromExclusive: true}}
	bundle.offerTTLMinutes = transitions.Spec.OfferTTLMinutes
	if bundle.offerTTLMinutes < 1 || bundle.offerTTLMinutes > 30 {
		return nil, errors.New("invalid " + draftOfferTTLRuleID + ": expected 1 to 30 minutes")
	}
	bundle.bookingSteps = transitions.Spec.Steps
	bundle.failureActions, err = loadFailureActions(bundle.Sources[transitionSpecPath])
	if err != nil {
		return nil, err
	}
	bundle.bookingDecisions, err = loadBookingDecisions(bundle.Sources[transitionSpecPath])
	if err != nil {
		return nil, err
	}
	bundle.calendar, err = loadBotCalendar(bundle.Sources["specs/modules/shared/date-normalization.yaml"])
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
	if err := bundle.dailyGreeting.compile(bundle.Sources[uxSpecPath]); err != nil {
		return nil, err
	}
	if err := bundle.replies.compile(bundle.Sources[orchestratorPath]); err != nil {
		return nil, err
	}
	if err := bundle.profile.compile(bundle.Sources[routerSpecPath]); err != nil {
		return nil, err
	}
	if err := bundle.bookingContext.compile(bundle.Sources[routerSpecPath]); err != nil {
		return nil, err
	}
	if err := bundle.dialogPolicy.compile(bundle.Sources[routerSpecPath]); err != nil {
		return nil, err
	}
	for _,level:=range bundle.dialogPolicy.Choices.PairLevels {
		if bundle.bookingContext.Levels[level]=="" {return nil,fmt.Errorf("%s: invalid bot_dialog_policy.choices.pair_levels",routerSpecPath)}
	}
	if err := bundle.language.compile(bundle.Sources[routerSpecPath], bundle.bookingContext.Levels); err != nil {
		return nil, err
	}
	if err := bundle.baseServices.compile(bundle.Sources[servicePolicyPath], bundle.bookingContext.Levels); err != nil {
		return nil, err
	}
	for code, label := range bundle.bookingContext.TierNames {
		if bundle.language.LevelAliases[serviceKey(label)] != code || bundle.language.LevelAliases[code] != code {
			return nil, fmt.Errorf("%s: bot_language.level_aliases conflicts with level_labels.%s", routerSpecPath, code)
		}
	}
	for _, rule := range bundle.baseServices.Rules {
		for code, title := range rule.ByLevel {
			m := bundle.bookingContext.levelSuffix.FindStringSubmatch(serviceKey(title))
			if m != nil && bundle.language.LevelAliases[m[1]] != code || m == nil && code != bundle.bookingContext.CatalogBaseLevel {
				return nil, fmt.Errorf("%s: by_level.%s for %s conflicts with catalog_level_suffix", servicePolicyPath, code, rule.ID)
			}
		}
	}
	if err := compilePromptBindings(&bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}


func renderBotPrompt(key string, fields ...string) string {
	return strings.NewReplacer(fields...).Replace(botPrompt(key))
}

func botPrompt(key string) string {
	return activeSpecBundle.prompts[key]
}

func loadBotPrompts(sources map[string]string) (map[string]string, error) {
	prompts := make(map[string]string)
	for _, source := range []struct {
		path string
		keys []string
	}{
		{routerSpecPath, []string{botRouterInstruction, "response_needed", "profile_branch", "profile_services", "profile_unavailable", "profile_slot_scope",
			"staff_level_answer", "staff_service_level_answer", "staff_level_check", "combined_service_check",
			"service_options_list", "service_options_line", "service_options_level", "service_options_question", "service_options_single", "service_options_more",
			"staff_levels", "staff_strength", "salon_clock", "visit_branch", "booking_branch_focus", "service_fragments", "booking_calendar", "booking_availability",
			"untrusted_context", "price_only", "prior_preferences", "structured_normalization", "calendar_relations", "ordinals", "history_filters", "context_precedence", botBranchInstruction, botServiceInstruction, botTimingInstruction, "master_only", "correction", "ambiguous_relation", "conversation_memory", "memory_usage"}},
		{"specs/core/orchestrator.yaml", []string{"clarify",
			"quality_step", "quality_final", "quality_route",
			"quality_check", "example_prefix", "alternative_example", "output_contract", "array_type", "date_type", "time_type", "month_type", "fix_preamble", "fix_object", "fix_syntax", "fix_duplicate", "fix_trailing", "fix_extra", "fix_incomplete", "fix_type", "fix_format", "fix_repeat", "fix_parent", "fix_missing", "example_intent", "example_text", "example_severity", "example_mode", "example_fact"}},
		{uxSpecPath, []string{"ux",
			"master_unavailable_instruction", "response_order", "missing_branch_name", "missing_master_name", "unknown_price", "eligibility_note", "replacement_slots_found", "change_service_summary", "cancel_summary", "reschedule_summary", "current_master", "unknown_past_master", "same_master", "different_master", "past_master", "handoff_summary", "price_exact", "price_range", "duration_minutes", "service_details", "branch_details", "slot_line", "slot_master", "day_label", "visit_time", "last_time_pair", "clarify_visit_services", "ask_branch_addresses", "ask_previous_branch", "booking_confirmation", "close_booking_search"}},
		{transitionSpecPath, []string{"alternative_expired", "recovery_clarify_intent", "recovery_ask_branch", "recovery_ask_service", "recovery_service_match", "recovery_ask_master", "recovery_ask_date"}},
		{slotOfferSpecPath, []string{"flexible_offer_heading", "flexible_clarify_heading", "flexible_offer_question", "flexible_single_question", "flexible_empty_range", "unavailable_day", "nearby_single", "unavailable_times", "unavailable_generic", "nearby_heading", "named_master_service", "named_master_empty", "tier_missing", "tier_unresolved", "tier_after", "tier_alternative", "staff_alternative", "tier_price", "no_matching_slots", "other_date_question"}},
		{uxSpecPath, []string{"service_branch_addresses", "service_single_address", "service_missing_in_branch", "service_missing_in_network"}},
		{routerSpecPath, []string{"payment_report_summary"}},
		{uxSpecPath, []string{"booking_contact_ready", "booking_contact_confirmed", "booking_contact_explicit", "booking_contact_check"}},
		{slotOfferSpecPath, []string{"tier_single", "tier_cost", "tier_other_branch"}},
		{slotOfferSpecPath, []string{"range_gap","range_span","range_scope","range_master","range_row","range_choose_time","range_earlier","range_cost","range_other_staff"}},
		{slotOfferSpecPath, []string{"choice_slot","choice_partial","choice_browse","choice_empty"}},
		{slotOfferSpecPath, []string{"master_choice_at", "master_choice_day", "master_choice_catalog", "master_choice_price", "master_choice_name", "master_choice_level", "master_choice_question", "master_choice_single", "master_choice_unavailable"}},
		{uxSpecPath, []string{"proposal_line", "proposal_named", "proposal_cost", "proposal_times", "proposal_question", "proposal_multiple"}},
		{branchInformationSpecPath, []string{botBranchInformationInstruction}},
		{consultationSpecPath, []string{botServiceInformationInstruction}},
		{complaintSpecPath, []string{botComplaintInstruction, "complaint_context_question"}},
		{appointmentSpecPath, []string{botAppointmentInstruction, "appointment_dates", "appointment_phone_question", "appointment_choice_question", "appointment_alternate_phone_question", "appointment_active_reply", "appointment_service_missing", "appointment_match", "appointment_list", "appointment_row", "appointment_matching_row", "appointment_difference", "appointment_time_difference", "appointment_check_phone", "appointment_mask"}},
		{cancelSpecPath, []string{"prepare_cancel", "ask_cancel_choice", "cancel_reply"}},
		{promoSpecPath, []string{botPromoInstruction, "welcome_explanation"}},
		{rescheduleSpecPath, []string{"prepare_reschedule"}},
	} {
		var document struct {
			Prompts map[string]string `yaml:"bot_prompts"`
		}
		if err := yaml.Unmarshal([]byte(sources[source.path]), &document); err != nil {
			return nil, errors.New("invalid bot_prompts in " + source.path)
		}
		for _, key := range source.keys {
			if strings.TrimSpace(document.Prompts[key]) == "" {
				return nil, errors.New("missing bot_prompts." + key + " in " + source.path)
			}
			prompts[key] = document.Prompts[key]
		}
	}
	for key, rules := range map[string][]string{
		botRouterInstruction: {"response_needed"},
		"quality_route": {"response_needed"},
		"conversation_memory":  {"staff_levels", "staff_strength", "visit_branch", "booking_branch_focus", "service_fragments"},
		"memory_usage":         {"visit_branch"},
		"prior_preferences":    {"visit_branch"},
		botBranchInstruction:  {"staff_levels", "staff_strength", "salon_clock", "booking_calendar", "booking_availability", "service_fragments", "booking_branch_focus"},
		botTimingInstruction:  {"salon_clock", "booking_calendar", "booking_availability"},
		botServiceInstruction: {"staff_levels", "service_fragments"},
		botServiceInformationInstruction: {"staff_levels"},
		"quality_final": {"staff_levels"},
		botAppointmentInstruction: {"salon_clock"},
		"prepare_cancel": {"salon_clock", "appointment_dates"},
		"prepare_reschedule": {"salon_clock", "appointment_dates"},
	} {
		for _, rule := range rules {
			ref := "{rule:" + rule + "}"
			if strings.Count(prompts[key], ref) != 1 || strings.Contains(prompts[rule], "{rule:") {
				return nil, errors.New("expected one direct " + ref + " in bot_prompts." + key)
			}
			prompts[key] = strings.Replace(prompts[key], ref, prompts[rule], 1)
		}
	}
	for key, prompt := range prompts {
		if strings.Contains(prompt, "{rule:") {
			return nil, errors.New("unresolved rule in bot_prompts." + key)
		}
	}
	for key, required := range map[string][]string{
		"profile_branch": {"{branch}"},
		"profile_services": {"{branch}", "{service}"},
		"profile_slot_scope": {"{branch}"},
		"service_options_list": {"{rows}", "{question}"},
		"service_options_line": {"{service}", "{price}"},
		"service_options_level": {"{service}", "{level}"},
		"fix_type": {"{type}", "{field}"},
		"fix_format": {"{field}"},
		"fix_repeat": {"{field}"},
		"fix_parent": {"{field}"},
		"fix_missing": {"{fields}"},
		"appointment_alternate_phone_question": {"{phone}"},
		"appointment_list": {"{rows}"},
		"appointment_row": {"{details}"},
		"appointment_matching_row": {"{details}"},
		"appointment_difference": {"{details}"},
		"appointment_time_difference": {"{time}", "{details}"},
		"appointment_check_phone": {"{phone}"},
		"appointment_mask": {"{prefix}", "{suffix}"},
		"appointment_active_reply": {"{details}"},
		"change_service_summary": {"{details}", "{change}"},
		"cancel_summary": {"{branch}", "{time}"},
		"reschedule_summary": {"{branch}", "{time}", "{target}"},
		"named_master_service": {"{master}"},
		"named_master_empty": {"{master}"},
		"range_gap": {"{days}"},
		"range_span": {"{first}","{last}"},
		"range_scope": {"{branch}","{service}"},
		"range_master": {"{scope}", "{master}"},
		"range_row": {"{day}","{times}"},
		"range_choose_time": {"{times}"},
		"range_cost": {"{price}"},
		"range_other_staff": {"{master}"},
		"tier_price": {"{level}", "{price}"},
		"master_choice_at": {"{branch}", "{day}", "{time}", "{service}"},
		"master_choice_day": {"{branch}", "{day}", "{service}"},
		"master_choice_catalog": {"{branch}", "{service}"},
		"choice_slot": {"{slot}","{master}","{service}","{price}"},
		"nearby_single": {"{day}", "{time}", "{master}", "{branch}"},
		"unavailable_day": {"{day}", "{times}"},
		"master_choice_price": {"{master}", "{price}"},
		"master_choice_name": {"{master}"},
		"master_choice_level": {"{master}", "{level}"},
		"tier_after": {"{day}", "{after}", "{requested}"},
		"tier_alternative": {"{requested}"},
		"tier_single": {"{branch}", "{day}", "{requested}", "{time}", "{service}", "{level}", "{master}", "{cost}", "{question}"},
		"tier_cost": {"{price}"},
		"tier_other_branch": {"{requested}"},
		"current_master": {"{master}"},
		"staff_level_answer": {"{master}", "{level}"},
		"staff_service_level_answer": {"{master}", "{level}", "{service}"},
		"combined_service_check": {"{branch}", "{services}"},
		"unknown_past_master": {"{day}"},
		"same_master": {"{master}"},
		"different_master": {"{master}"},
		"past_master": {"{day}", "{master}"},
		"handoff_summary": {"{intent}", "{step}", "{branch}", "{service}", "{date}"},
		"price_exact": {"{amount}"},
		"proposal_line": {"{day}", "{branch}", "{times}", "{service}", "{cost}"},
		"proposal_named": {"{day}", "{branch}", "{times}", "{service}", "{cost}"},
		"proposal_cost": {"{price}"},
		"proposal_times": {"{first}", "{last}"},
		"price_range": {"{min}", "{max}"},
		"duration_minutes": {"{minutes}"},
		"service_details": {"{service}", "{details}"},
		"branch_details": {"{branches}", "{details}"},
		"slot_line": {"{branch}", "{day}", "{time}"},
		"slot_master": {"{slot}", "{master}"},
		"day_label": {"{day}", "{month}"},
		"visit_time": {"{day}", "{time}"},
		"last_time_pair": {"{first}", "{last}"},
	} {
		for _, field := range required {
			if !strings.Contains(prompts[key], field) {
				return nil, errors.New("missing "+field+" in bot_prompts."+key)
			}
		}
	}
	return prompts, nil
}

func loadBookingDecisions(source string) (map[string][]bookingDecisionRule, error) {
	var matrix struct {
		Spec struct {
			Decisions map[string]yaml.Node `yaml:"draft_only_booking_decisions"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(source), &matrix); err != nil {
		return nil, err
	}
	return decodeDecisionRules(matrix.Spec.Decisions)
}

type bookingDecider func(string, map[string]bool) string

func selectBookingDecision(rules []bookingDecisionRule, facts map[string]bool) bookingDecisionRule {
	for _, rule := range rules {
		if !slices.ContainsFunc(rule.All, func(fact string) bool { return !facts[fact] }) {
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
	// Bad output cannot authorize a catalog lookup, a slot selection or a
	// mutation. Only a compatible question or escalation is safe here.
	recovery := map[string]string{
		"router_output_invalid": "clarify_intent", "branch_output_invalid": "ask_branch",
		"service_output_invalid": "ask_service", "master_output_invalid": "ask_master",
		"timing_output_invalid": "ask_date", "auxiliary_output_invalid": "handoff",
	}
	if len(actions) != len(terminalReasons)+len(recovery)+2 {
		return nil, errors.New("incomplete or unknown reasons in " + draftFailureActionsRuleID)
	}
	for reason, question := range recovery {
		if actions[reason] != question && actions[reason] != "handoff" {
			return nil, errors.New("invalid failure action for " + reason)
		}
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

func loadBotCalendar(source string) (botCalendar, error) {
	var spec struct {
		Runtime struct {
			Calendar botCalendar `yaml:"bot_calendar"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(source), &spec); err != nil {
		return botCalendar{}, err
	}
	rules := spec.Runtime.Calendar
	if len(rules.MonthParts) != 4 || len(rules.DayRelations) != 4 {
		return botCalendar{}, errors.New("incomplete " + botCalendarRuleID)
	}
	for _, name := range []string{"whole", "start", "middle", "end"} {
		part := rules.MonthParts[name]
		for days := 28; days <= 31; days++ {
			from, to := calendarDay(part.FirstDay, days), calendarDay(part.LastDay, days)
			if from < 1 || to > days || from > to {
				return botCalendar{}, errors.New("invalid calendar interval for " + name)
			}
		}
	}
	for _, word := range []string{"после", "с", "до", "по"} {
		relation := rules.DayRelations[word]
		if (relation.Field != "from" && relation.Field != "to") || relation.OffsetDays < -1 || relation.OffsetDays > 1 {
			return botCalendar{}, errors.New("invalid calendar relation for " + word)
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
