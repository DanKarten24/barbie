package main

import (
	"fmt"
	"regexp"
	"strconv"
	"slices"
	"strings"
	"time"
)

// The YAML supplies the vocabulary and priority. Capture positions are the
// interface between each pattern and its typed consumer below.
type languagePolicy struct {
	Patterns map[string]string `yaml:"patterns"`
	Months   []struct {
		Name    string `yaml:"name"`
		Pattern string `yaml:"pattern"`
	} `yaml:"months"`
	Routes []struct {
		Rule string   `yaml:"rule"`
		From []string `yaml:"from"`
	} `yaml:"route_corrections"`
	HaircutRoot        string            `yaml:"haircut_root"`
	CorrectionPrefix   string            `yaml:"correction_prefix"`
	HaircutCorrections map[string]string `yaml:"haircut_corrections"`
	GenderWords        map[string]string `yaml:"gender_words"`
	MasterTitles       []string          `yaml:"master_titles"`
	AnyLevel           string `yaml:"any_level"`
	LevelAliases       map[string]string `yaml:"level_aliases"`
	DefaultClient      string            `yaml:"default_client_name"`
	NameWords          int               `yaml:"max_name_words"`
	SpecialtyEndings   string            `yaml:"specialty_endings"`
	ServiceEndings     string            `yaml:"service_endings"`
	SpecialtyWord      int               `yaml:"min_specialty_word"`
	SpecialtyStem      int               `yaml:"min_specialty_stem"`
	ServiceStem        int               `yaml:"min_service_stem"`
	MaxParticipants    int               `yaml:"max_participants"`
	MaxServices        int               `yaml:"max_services_per_participant"`
	MaxServiceBytes    int               `yaml:"max_service_bytes"`
	UnavailableTimes   int               `yaml:"max_unavailable_times"`
	compiled           map[string]*regexp.Regexp
	monthNames         []*regexp.Regexp
}

func (p *languagePolicy) compile(source string, levels map[string]string) error {
	if err := validateSpecSection(source, routerSpecPath, "bot_language", p); err != nil {
		return err
	}
	invalid := func(field string) error { return fmt.Errorf("%s: invalid bot_language.%s", routerSpecPath, field) }
	if len(p.Months) != 12 {
		return invalid("months")
	}
	var months []string
	for _, m := range p.Months {
		re, err := regexp.Compile("(?i)^(?:" + m.Pattern + ")$")
		if err != nil || re.NumSubexp() != 0 || re.MatchString("") || m.Name == "" || !re.MatchString(m.Name) {
			return invalid("months")
		}
		months = append(months, m.Pattern)
		p.monthNames = append(p.monthNames, re)
	}
	captures := map[string]int{"appointment_phone_yes": 0, "appointment_phone_no": 0, "opening_greeting": 0, "existing_service_change": 0, "assigned_master": 0, "master_change_request": 0, "past_master_reference": 0, "appointment_named_service": 1, "appointment_terms": 0, "russian_months": 3, "named_day": 5, "ordinal_day": 4, "haircut_gender_word": 1, "staff_words": 0, "branch_brand": 0, "open_availability": 0, "calendar_hint": 0, "street_prefix": 0, "house_suffix": 0}
	captures["any_master"] = 0
	captures["staff_level_question"] = 1
	captures["staff_service_variant"] = 0
	captures["extra_service_facts"] = 0
	captures["extra_branch_facts"] = 0
	captures["combined_services"] = 2
	captures["offer_first"], captures["offer_second"], captures["schedule_evening"] = 0, 0, 0
	captures["booking_consent"] = 0
	captures["booking_phone_request"] = 0
	captures["standard_staff_request"] = 0
	captures["payment_report_handoff"] = 0
	for _, key := range []string{"optional_refusal", "optional_offer", "main_arranged", "revised_offer", "agreement_only"} {
		captures[key] = 0
	}
	captures["phone_followup"] = 0
	captures["phone_other_person"] = 0
	captures["phone_correction"] = 0
	captures["phone_new_request"] = 0
	captures["replacement_source_day"] = 1
	captures["replacement_target_day"] = 1
	captures["history_agreement"] = 0
	captures["history_preference"] = 0
	captures["history_term"] = 0
	p.compiled = make(map[string]*regexp.Regexp)
	for key, raw := range p.Patterns {
		count, ok := captures[key]
		re, err := regexp.Compile(strings.ReplaceAll(raw, "{months}", strings.Join(months, "|")))
		if !ok || strings.TrimSpace(raw) == "" || err != nil || re.NumSubexp() != count || key != "street_prefix" && re.MatchString("") {
			return invalid("patterns." + key)
		}
		if (key == "offer_first" || key == "offer_second" || key == "booking_consent" || key == "payment_report_handoff") && (!strings.HasPrefix(raw, "(?i)^") && !strings.HasPrefix(raw, "^") || !strings.HasSuffix(raw, "$")) {
			return invalid("patterns." + key)
		}
		p.compiled[key] = re
	}
	for key := range captures {
		if p.compiled[key] == nil {
			return invalid("patterns." + key)
		}
	}
	if p.Routes == nil {
		return invalid("route_corrections")
	}
	seen := map[string]bool{}
	for _, rule := range p.Routes {
		if seen[rule.Rule] || len(rule.From) == 0 || !slices.Contains([]string{"assigned_master", "existing_service_change", "replacement_days", "optional_close", "explicit_decline", "price_only"}, rule.Rule) {
			return invalid("route_corrections." + rule.Rule)
		}
		seen[rule.Rule] = true
		for _, intent := range rule.From {
			if !(rule.Rule == "optional_close" && intent == "booking_declined") && !slices.Contains([]string{"intent_booking_create", "intent_consultation", "unknown", "no_reply"}, intent) {
				return invalid("route_corrections.from")
			}
		}
	}
	if p.HaircutRoot == "" || p.CorrectionPrefix == "" || len(p.HaircutCorrections) == 0 || len(p.GenderWords) == 0 {
		return invalid("haircut_corrections")
	}
	for k, v := range p.HaircutCorrections {
		if serviceKey(k) != k || k == "" || strings.TrimSpace(v) == "" {
			return invalid("haircut_corrections")
		}
	}
	for k, v := range p.GenderWords {
		if k == "" || (v != "мужской" && v != "женский") {
			return invalid("gender_words")
		}
	}
	if len(p.LevelAliases) == 0 || len(p.MasterTitles) == 0 {
		return invalid("level_aliases")
	}
	if p.AnyLevel == "" || levels[p.AnyLevel] != "" || p.LevelAliases[p.AnyLevel] != p.AnyLevel {
		return invalid("any_level")
	}
	for k, v := range p.LevelAliases {
		if k == "" || serviceKey(k) != k || v != p.AnyLevel && levels[v] == "" {
			return invalid("level_aliases." + k)
		}
	}
	if p.DefaultClient == "" || p.ServiceEndings == "" || p.SpecialtyEndings == "" {
		return invalid("vocabulary")
	}
	for _, limit := range []struct {
		key        string
		value, max int
	}{
		{"max_name_words", p.NameWords, 10}, {"min_specialty_word", p.SpecialtyWord, 32}, {"min_specialty_stem", p.SpecialtyStem, 32}, {"min_service_stem", p.ServiceStem, 32},
		{"max_participants", p.MaxParticipants, 32}, {"max_services_per_participant", p.MaxServices, 50}, {"max_service_bytes", p.MaxServiceBytes, 8192}, {"max_unavailable_times", p.UnavailableTimes, 24},
	} {
		if limit.value < 1 || limit.value > limit.max {
			return invalid(limit.key)
		}
	}
	return nil
}

func botPattern(key string) *regexp.Regexp { return activeSpecBundle.language.compiled[key] }

func botMonthNumber(name string) time.Month {
	for i, re := range activeSpecBundle.language.monthNames {
		if re.MatchString(name) {
			return time.Month(i + 1)
		}
	}
	return 0
}

// Only adjacent customer turns can supply the other half of a replacement.
// The extractor still resolves month and year using the branch's calendar.
func (p languagePolicy) replacementDays(message string, history []dialogPreviewLine) (int, int) {
	m := p.compiled["replacement_source_day"].FindStringSubmatchIndex(message)
	if m == nil || m[2] < 0 {
		return 0, 0
	}
	prefix := strings.TrimSpace(message[:m[0]])
	if prefix == "" && len(history) > 0 && history[len(history)-1].Role == "client" {
		prefix = history[len(history)-1].Text
	}
	target := p.compiled["replacement_target_day"].FindStringSubmatch(prefix)
	if target == nil {
		return 0, 0
	}
	from, err := strconv.Atoi(message[m[2]:m[3]])
	to, targetErr := strconv.Atoi(target[1])
	if err != nil || targetErr != nil || from == to || from < 1 || from > 31 || to < 1 || to > 31 {
		return 0, 0
	}
	return from, to
}

// Correct only an unambiguous close. Leave other discourse patterns to the router.
// Look backwards through at most one accepted correction and the adjacent salon replies.
func (p languagePolicy) optionalClose(message string, history []dialogPreviewLine) bool {
	matches := func(key, text string) bool { return p.compiled[key].MatchString(text) }
	if !matches("optional_refusal", message) || len(history) == 0 {
		return false
	}
	i := len(history)-1
	if history[i].Role == "client" {
		if !matches("agreement_only", history[i].Text) || i < 2 || history[i-1].Role != "operator" ||
			!matches("revised_offer", history[i-1].Text) || strings.Count(history[i-1].Text, "?") != 1 {
			return false
		}
		i -= 2
	}
	if history[i].Role != "operator" || !matches("optional_offer", history[i].Text) || strings.Count(history[i].Text, "?") > 1 {
		return false
	}
	if matches("main_arranged", history[i].Text) {
		return true
	}
	return i > 0 && history[i-1].Role == "operator" && !strings.Contains(history[i-1].Text, "?") &&
		matches("main_arranged", history[i-1].Text)
}

// Only the registered handlers may correct an intent. None authorizes a write.
func (p languagePolicy) correctRoute(d *botDecision, previous botState, message string, history ...dialogPreviewLine) string {
	for _, r := range p.Routes {
		if !slices.Contains(r.From, d.Intent) {
			continue
		}
		switch r.Rule {
		case "replacement_days":
			if d.PriceOnly || previous.Intent == "intent_booking_create" && previous.Step != "" && previous.ConfirmedOfferID == "" {
				continue
			}
			if from, _ := p.replacementDays(message, history); from == 0 {
				continue
			}
			*d = botDecision{Intent: "intent_booking_reschedule"}
		case "assigned_master":
			if d.PriceOnly || !assignedMasterQuestion(message) {
				continue
			}
			*d = botDecision{Intent: "intent_appointment_check"}
		case "existing_service_change":
			if d.PriceOnly || !p.compiled["existing_service_change"].MatchString(message) {
				continue
			}
			*d = botDecision{Intent: "intent_booking_reschedule"}
		case "optional_close":
			if d.PriceOnly || d.NewBooking || len(d.Secondary) > 0 || len(previous.Pending) > 0 ||
				previous.ExpectedAnswerFor != "" || !p.optionalClose(message, history) {
				continue
			}
			*d = botDecision{Intent: "no_reply"}
		case "explicit_decline":
			if len(d.Secondary) != 0 || d.PriceOnly || previous.ConfirmedOfferID != "" || !activeSpecBundle.bookingContext.decline.MatchString(strings.TrimSpace(message)) {
				continue
			}
			d.Intent, d.NewBooking = "booking_declined", false
		case "price_only":
			if !d.PriceOnly || previous.Intent == "intent_booking_create" && previous.Branch.ID != 0 {
				continue
			}
			d.Intent, d.NewBooking = "intent_consultation", false
		}
		return r.Rule
	}
	return ""
}

type dialogPolicy struct {
	Choices preferencePolicy `yaml:"choices"`
	VisitBranch           *bool `yaml:"automatic_visit_branch"`
	StaffHistory          *bool `yaml:"named_master_history"`
	StaffBranch           *bool `yaml:"branch_by_master"`
	RememberedSchedule    *bool `yaml:"use_remembered_schedule"`
	ConsultationBooking   *bool `yaml:"consultation_booking_branch"`
	ConsultationMemory    *bool `yaml:"consultation_memory_branch"`
	Nearest               *bool `yaml:"nearest_for_open_availability"`
	KeepSlot              *bool `yaml:"retain_time_on_haircut_change"`
	BranchAddresses       *bool `yaml:"list_branch_addresses"`
	SingleOffer           *bool `yaml:"omit_single_offer_heading"`
	PreferredBranchWeight int   `yaml:"preferred_branch_weight"`
	PreferredMasterWeight int   `yaml:"preferred_master_weight"`
}

func (p *dialogPolicy) compile(source string) error {
	if err := validateSpecSection(source, routerSpecPath, "bot_dialog_policy", p); err != nil {
		return err
	}
	if err:=p.Choices.compile(); err!=nil {return err}
	if p.VisitBranch == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.automatic_visit_branch", routerSpecPath)
	}
	if p.StaffHistory == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.named_master_history", routerSpecPath)
	}
	if p.StaffBranch == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.branch_by_master", routerSpecPath)
	}
	if p.RememberedSchedule == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.use_remembered_schedule", routerSpecPath)
	}
	if p.ConsultationBooking == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.consultation_booking_branch", routerSpecPath)
	}
	if p.ConsultationMemory == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.consultation_memory_branch", routerSpecPath)
	}
	if p.Nearest == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.nearest_for_open_availability", routerSpecPath)
	}
	if p.KeepSlot == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.retain_time_on_haircut_change", routerSpecPath)
	}
	if p.BranchAddresses == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.list_branch_addresses", routerSpecPath)
	}
	if p.SingleOffer == nil {
		return fmt.Errorf("%s: missing bot_dialog_policy.omit_single_offer_heading", routerSpecPath)
	}
	if p.PreferredBranchWeight < 1 || p.PreferredBranchWeight > 100 || p.PreferredMasterWeight < 1 || p.PreferredMasterWeight > 100 {
		return fmt.Errorf("%s: bot_dialog_policy weights must be in 1..100", routerSpecPath)
	}
	return nil
}
