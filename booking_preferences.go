package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type BookingPreference struct {
	Field                        string
	Allowed, Preferred, Excluded []string
	Any                          bool
}

type preferencePolicy struct {
	SelectDay                                   string   `yaml:"select_day"`
	selectDay                                   *regexp.Regexp
	Weight                                      int      `yaml:"weight"`
	Afternoon                                   string   `yaml:"afternoon"`
	AfternoonPattern                            string   `yaml:"afternoon_pattern"`
	Browse                                      string   `yaml:"browse"`
	Pair                                        string   `yaml:"pair"`
	PairLevels                                  []string `yaml:"pair_levels"`
	Soft                                        string   `yaml:"soft"`
	LevelMention                                string   `yaml:"level_mention"`
	afternoon, browse, pair, soft, levelMention *regexp.Regexp
}

func (p *preferencePolicy) compile() error {
	invalid := func(key string) error {
		return fmt.Errorf("%s: invalid bot_dialog_policy.choices.%s", routerSpecPath, key)
	}
	if p.Weight < 1 || p.Weight > 100 {
		return invalid("weight")
	}
	if _, err := time.Parse("15:04", p.Afternoon); err != nil || len(p.Afternoon) != 5 {
		return invalid("afternoon")
	}
	if len(p.PairLevels) != 2 || p.PairLevels[0] == p.PairLevels[1] {
		return invalid("pair_levels")
	}
	for _, rule := range []struct {
		key, expr string
		out       **regexp.Regexp
	}{
		{"afternoon_pattern", p.AfternoonPattern, &p.afternoon}, {"browse", p.Browse, &p.browse}, {"pair", p.Pair, &p.pair}, {"soft", p.Soft, &p.soft},
		{"level_mention", p.LevelMention, &p.levelMention},
		{"select_day", p.SelectDay, &p.selectDay},
	} {
		re, err := regexp.Compile(rule.expr)
		if err != nil || re.MatchString("") || rule.key == "select_day" && re.NumSubexp() != 1 {
			return invalid(rule.key)
		}
		*rule.out = re
	}
	return nil
}

// A date-only acceptance refers to the displayed options, never to a new
// search result. Leave the original constraints in place for the fresh read.
func (p preferencePolicy) selectOfferedDay(s botState, d *botDecision, message string, now time.Time) {
	if s.Step != "slot" || s.OfferID == "" || now.Before(s.OfferAt) || now.Sub(s.OfferAt) > botOfferTTL() ||
		d.NewBooking || d.ChangeService || d.Alternative || d.Nearest || d.DateNeedsClarification ||
		d.ClearAlternatives || d.ClearTime || d.Time != "" || d.DateFrom != "" || d.DateTo != "" || d.browse {
		return
	}
	match := p.selectDay.FindStringSubmatch(strings.TrimSpace(message))
	if match == nil {
		return
	}
	day, _ := strconv.Atoi(match[1])
	date := d.Date
	for _, a := range d.Alternatives {
		for _, r := range a.DateRanges {
			if r.From != r.To || date != "" && date != r.From {
				return
			}
			date = r.From
		}
	}
	var selected *BookingSlot
	for i, slot := range s.Options {
		if slot.StartAt.Day() != day || slot.StartAt.Format(time.DateOnly) != date {
			continue
		}
		if selected != nil {
			return
		}
		selected = &s.Options[i]
	}
	if selected == nil {
		return
	}
	d.Date, d.Time = date, selected.StartAt.Format("15:04")
	d.Alternatives, d.Confirm = nil, false
	d.RequestedService = s.RequestedService
	// A day-only acceptance cannot edit the wishes attached to this offer.
	// Memory and extraction may paraphrase them between otherwise identical turns.
	d.Wishes, d.ClearWishes = s.Wishes, false
}

func hasChoices(alts []BookingAlternative, field string) bool {
	for _, a := range alts {
		for _, p := range a.Preferences {
			if field == "" || p.Field == field {
				return true
			}
		}
	}
	return false
}

func priceBounds(s string) (float64, float64, bool) {
	a, b, ok := strings.Cut(s, "..")
	lo, e1 := strconv.ParseUint(a, 10, 32)
	hi, e2 := strconv.ParseUint(b, 10, 32)
	return float64(lo), float64(hi), ok && e1 == nil && e2 == nil && lo <= hi
}

func validatePreferences(ps []BookingPreference, limits bookingSearchPolicy) (map[string]map[string]string, bool) {
	keys := map[string]map[string]string{}
	for _, p := range ps {
		n := len(p.Allowed) + len(p.Preferred) + len(p.Excluded)
		if keys[p.Field] != nil || n > limits.MaxTimeWindows || p.Any != (n == 0) {
			return nil, false
		}
		switch p.Field {
		case "service", "level", "weekday", "date", "time", "price":
		default:
			return nil, false
		}
		values, ok := searchPreferences(p.Allowed, p.Preferred, p.Excluded, func(v string) bool {
			a, b, span := strings.Cut(v, "..")
			switch p.Field {
			case "level":
				return activeSpecBundle.bookingContext.Levels[v] != ""
			case "service":
				return serviceKey(v) != "" && len(v) <= activeSpecBundle.language.MaxServiceBytes
			case "price":
				_, _, ok := priceBounds(v)
				return ok
			case "weekday":
				return len(v) == 1 && v >= "1" && v <= "7"
			case "date":
				if !span {
					b = a
				}
				return validBookingRange(a, b, limits.MaxSearchDays-1)
			case "time":
				_, _, ok := searchWindowMinutes(BookingTimeWindow{From: a, To: b})
				return span && a != "" && b != "" && ok
			}
			return false
		})
		if !ok {
			return nil, false
		}
		keys[p.Field] = values
	}
	return keys, true
}

func preferenceService(s BookingService, v string) bool {
	k := serviceKey(v)
	if serviceKey(s.Name) == k {
		return true
	}
	policy := activeSpecBundle.baseServices
	if i, ok := policy.lookup[k]; ok {
		return policy.Rules[i].offered([]BookingService{s}, v)
	}
	return policy.family(v).matches(serviceKey(s.Name))
}

func preferenceLevel(c botFlexibleBranch, m BookingMaster) string {
	for _, code := range activeSpecBundle.bookingContext.TierOrder {
		if len(serviceStaff([]BookingMaster{m}, c.Service, code, c.Catalog...)) > 0 {
			return code
		}
	}
	return ""
}

func staffQuote(c botFlexibleBranch, m BookingMaster) BookingService {
	if q := m.serviceQuote; q != nil && q.ID == c.Service.ID && q.PriceMin != nil && q.PriceMax != nil {
		return *q
	}
	return c.Service
}

func (p BookingPreference) check(match func(string, bool) bool) (bool, bool) {
	hit := func(values []string, exclude bool) bool {
		return slices.ContainsFunc(values, func(v string) bool { return match(v, exclude) })
	}
	return !hit(p.Excluded, true) && (len(p.Allowed) == 0 || hit(p.Allowed, false)), hit(p.Preferred, false)
}

func choiceScore(a BookingAlternative, c botFlexibleBranch, s BookingSlot) (int, bool) {
	score := 0
	for _, p := range a.Preferences {
		if p.Any {
			continue
		}
		var level string
		var q BookingService
		if p.Field == "level" || p.Field == "price" {
			i := slices.IndexFunc(c.Masters, func(m BookingMaster) bool { return m.ID == s.MasterID })
			if i < 0 {
				return 0, false
			}
			m := c.Masters[i]
			if p.Field == "level" {
				level = preferenceLevel(c, m)
			} else {
				q = staffQuote(c, m)
			}
		}
		ok, preferred := p.check(func(v string, exclude bool) bool {
			switch p.Field {
			case "level":
				return level == v || level == "" && exclude
			case "service":
				return preferenceService(c.Service, v)
			case "price":
				if q.PriceMin == nil || q.PriceMax == nil {
					return exclude
				}
				lo, hi, _ := priceBounds(v)
				if exclude {
					return *q.PriceMin <= hi && *q.PriceMax >= lo
				}
				return *q.PriceMin >= lo && *q.PriceMax <= hi
			case "weekday":
				return strconv.Itoa((int(s.StartAt.Weekday())+6)%7+1) == v
			case "date", "time":
				value := s.StartAt.Format(time.DateOnly)
				if p.Field == "time" {
					value = s.StartAt.Format("15:04")
				}
				if lo, hi, span := strings.Cut(v, ".."); span {
					return value >= lo && value <= hi
				}
				return value == v
			}
			return false
		})
		if !ok {
			return 0, false
		}
		if preferred {
			score += activeSpecBundle.dialogPolicy.Choices.Weight
		}
	}
	return score, true
}

// Add a global condition to each linked option without mutating earlier snapshots.
func putChoice(d *botDecision, s botState, p BookingPreference) {
	if len(d.Alternatives) == 0 {
		d.Alternatives = slices.Clone(s.Alternatives)
	}
	if len(d.Alternatives) == 0 {
		d.Alternatives = []BookingAlternative{{}}
	}
	for i, a := range d.Alternatives {
		rest := slices.DeleteFunc(slices.Clone(a.Preferences), func(old BookingPreference) bool { return old.Field == p.Field })
		d.Alternatives[i].Preferences = append(rest, p)
	}
}

// A correction can omit fields common to all old variants. Never project
// a branch-specific or date-specific value onto unrelated alternatives.
func retainCommonChoices(s botState, d *botDecision) {
	if len(s.Alternatives) == 0 || len(d.Alternatives) == 0 || d.NewBooking {
		return
	}
	for _, p := range s.Alternatives[0].Preferences {
		if hasChoices(d.Alternatives, p.Field) || p.Field == "service" && d.ChangeService || p.Field == "time" && d.ClearTime {
			continue
		}
		if !slices.ContainsFunc(s.Alternatives, func(a BookingAlternative) bool {
			return !slices.ContainsFunc(a.Preferences, func(q BookingPreference) bool { return reflect.DeepEqual(p, q) })
		}) {
			putChoice(d, s, p)
		}
	}
}

// A preference-only reply edits the existing plan. Replacing it would
// silently discard the days or cross branch-specific time windows.
func mergeChoiceEdit(s botState, d *botDecision) {
	if len(s.Alternatives) == 0 || len(d.Alternatives) != 1 || d.NewBooking {
		return
	}
	edit := d.Alternatives[0]
	if len(edit.Preferences) == 0 || len(edit.BranchIDs)+len(edit.PreferredBranchIDs)+len(edit.ExcludedBranchIDs)+len(edit.DateRanges)+len(edit.TimeWindows)+len(edit.ExcludedDates) > 0 || alternativeMasters(edit) {
		return
	}
	if _, ok := validatePreferences(edit.Preferences, activeSpecBundle.searchPolicy); !ok {
		return
	}
	d.Alternatives = nil
	for _, p := range edit.Preferences {
		putChoice(d, s, p)
	}
}

func applyChoices(s *botState, d *botDecision, message string, explicitLevel string) {
	rules := activeSpecBundle.dialogPolicy.Choices
	d.browse = rules.browse.MatchString(message) && s.RequestedService != ""
	if d.browse && len(s.Alternatives) > 0 && !d.ChangeService {
		d.ClearAlternatives = false
		if !rules.levelMention.MatchString(message) {
			d.MasterLevel, explicitLevel = "", ""
		}
	}
	if d.ClearAlternatives {
		return
	}
	inherited := len(d.Alternatives) == 0
	mergeChoiceEdit(*s, d)
	if d.browse {
		d.Alternative = false
		if len(s.Alternatives) > 0 && len(d.Alternatives) == 0 {
			d.AnyMaster = false
		}
	}
	if len(d.Participants) == 1 && d.Participants[0].Match == "any" && len(d.Participants[0].Services) > 1 {
		values := d.Participants[0].Services
		if !hasChoices(d.Alternatives, "service") {
			putChoice(d, *s, BookingPreference{Field: "service", Allowed: values})
		}
		d.RequestedService, d.Participants = values[0], nil
	}
	if rules.pair.MatchString(message) && !hasChoices(d.Alternatives, "level") {
		p := BookingPreference{Field: "level", Allowed: rules.PairLevels}
		if rules.soft.MatchString(message) {
			p.Preferred, p.Allowed = p.Allowed, nil
		}
		putChoice(d, *s, p)
	}
	if !hasChoices(d.Alternatives, "level") && (len(d.Alternatives) > 0 || len(s.Alternatives) > 0 || d.browse) {
		level, required := d.MasterLevel, d.LevelRequired
		if level == "" {
			level, required = s.MasterLevel, s.LevelRequired
		}
		if d.AnyMaster && hasChoices(s.Alternatives, "level") {
			putChoice(d, *s, BookingPreference{Field: "level", Any: true})
		} else if level != "" && (!hasChoices(s.Alternatives, "level") || explicitLevel != "" && !d.browse && rules.levelMention.MatchString(message)) {
			p := BookingPreference{Field: "level", Allowed: []string{level}}
			if !required {
				p.Preferred, p.Allowed = p.Allowed, nil
			}
			putChoice(d, *s, p)
		}
	}
	retainCommonChoices(*s, d)
	if inherited && len(s.Alternatives) > 0 && !d.NewBooking {
		for i := range d.Alternatives {
			if d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Nearest {
				d.Alternatives[i].DateRanges, d.Alternatives[i].ExcludedDates = nil, nil
			}
			if d.ClearTime || d.After != "" {
				d.Alternatives[i].TimeWindows = nil
			}
		}
	}
	if hasChoices(d.Alternatives, "level") || hasChoices(s.Alternatives, "level") {
		d.MasterLevel, s.MasterLevel = "", ""
		d.LevelRequired, s.LevelRequired = false, false
	}
	if rules.afternoon.MatchString(message) && d.Time == "" && d.After == "" && !d.ClearTime && !slices.ContainsFunc(d.Alternatives, func(a BookingAlternative) bool { return len(a.TimeWindows) > 0 }) && !hasChoices(d.Alternatives, "time") {
		d.After = rules.Afternoon
		d.AfterExclusive = false
	}
	if d.After == rules.Afternoon && rules.afternoon.MatchString(message) && len(d.Alternatives) > 0 && !slices.ContainsFunc(d.Alternatives, func(a BookingAlternative) bool { return len(a.TimeWindows) > 0 }) {
		d.Alternatives = slices.Clone(d.Alternatives)
		for i := range d.Alternatives {
			d.Alternatives[i].TimeWindows = []BookingTimeWindow{{From: d.After, FromExclusive: d.AfterExclusive}}
		}
		d.After, d.AfterExclusive = "", false
	}
	if (hasChoices(d.Alternatives, "weekday") || hasChoices(d.Alternatives, "date") || d.browse) && !alternativeDates(d.Alternatives) && !alternativeDates(s.Alternatives) && s.Date == "" && s.DateFrom == "" && d.Date == "" && d.DateFrom == "" {
		d.Nearest = true
	}
}

func (r memoryRequest) rememberChoices(ctx context.Context, m memoryResult, alts []BookingAlternative, now time.Time) error {
	if m.After == nil {
		return nil
	}
	if !hasChoices(alts, "") && m.After["Preferences"].Value == "" {
		return nil
	}
	encoded, err := json.Marshal(alts)
	if err != nil {
		return err
	}
	fact := memoryFact{Value: string(encoded), Source: "booking", SentAt: now}
	keep := hasChoices(alts, "")
	level := hasChoices(alts, "level")
	if r.sandbox == nil {
		raw, err := json.Marshal(fact)
		if err != nil {
			return err
		}
		result, err := r.db.ExecContext(ctx, `UPDATE conversation_memory SET facts=
 (CASE WHEN $5 THEN jsonb_set(facts,'{Preferences}',$4::jsonb) ELSE facts-'Preferences' END)
 - (CASE WHEN $6 THEN 'Level' ELSE '' END)
 WHERE tenant_id=$1 AND scope=$2 AND digest=$3`, r.tenant, r.scope(), m.digest, raw, keep, level)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return err
		}
	}
	if level {
		delete(m.After, "Level")
	}
	if keep {
		m.After["Preferences"] = fact
	} else {
		delete(m.After, "Preferences")
	}
	return nil
}

func choiceDay(a BookingAlternative, c botFlexibleBranch, day time.Time) bool {
	for _, p := range a.Preferences {
		switch p.Field {
		case "service", "weekday", "date":
			if _, ok := choiceScore(BookingAlternative{Preferences: []BookingPreference{p}}, c, BookingSlot{StartAt: day}); !ok {
				return false
			}
		}
	}
	return true
}

func (f botFlexibleInput) choiceServices(b BookingBranch, s botState) ([]botFlexibleBranch, bool) {
	started := time.Now()
	menu, err := f.Booking.GetServices(f.Context, b.ID)
	if err != nil {
		f.Event("service-catalog-read", "error", "catalog_unavailable", started)
		f.Fail("catalog_unavailable")
		return nil, false
	}
	traceCatalog(f.Context, b.ID, menu)
	var selected []BookingService
	for _, item := range menu {
		for _, a := range s.Alternatives {
			if !allowsID(b.ID, a.BranchIDs, a.ExcludedBranchIDs) {
				continue
			}
			include := preferenceService(item, s.RequestedService)
			for _, p := range a.Preferences {
				if p.Field != "service" {
					continue
				}
				ok, preferred := p.check(func(v string, _ bool) bool { return preferenceService(item, v) })
				include = ok && (include || preferred || len(p.Allowed) > 0)
			}
			if include {
				selected = append(selected, item)
				break
			}
		}
	}
	return f.choiceStaff(b, s, menu, selected)
}

func (f botFlexibleInput) choiceTiers(c botFlexibleBranch, s botState) ([]botFlexibleBranch, bool) {
	rule, level, ok := serviceTier(c.Service, c.Catalog)
	if !ok {
		return nil, true
	}
	var selected []BookingService
	for _, code := range activeSpecBundle.bookingContext.TierOrder {
		if code == level {
			continue
		}
		target := serviceKey(rule.target(code))
		for _, item := range c.Catalog {
			if target != "" && item.ID != c.Service.ID && serviceKey(item.Name) == target {
				selected = append(selected, item)
				break
			}
		}
	}
	return f.choiceStaff(c.Branch, s, c.Catalog, selected)
}

func (f botFlexibleInput) choiceStaff(b BookingBranch, s botState, menu, selected []BookingService) ([]botFlexibleBranch, bool) {
	if len(selected) > activeSpecBundle.searchPolicy.MaxRequests {
		f.Event("alternative-plan", "error", "alternative_limit_exceeded", time.Now())
		f.Fail("service_output_invalid")
		return nil, false
	}
	var result []botFlexibleBranch
	for _, item := range selected {
		started := time.Now()
		staff, err := f.Booking.GetMasters(f.Context, b.ID, item.ID)
		if err != nil {
			f.Event("master-directory-read", "error", "masters_unavailable", started)
			f.Fail("masters_unavailable")
			return nil, false
		}
		eligible := serviceStaff(staff, item, s.MasterLevel, menu...)
		traceMasters(f.Context, b.ID, item.ID, s.MasterLevel, staff, eligible)
		if len(eligible) == 0 {
			continue
		}
		c := botFlexibleBranch{Branch: b, Service: item, Catalog: menu, Staff: staff, Masters: eligible, Today: bookingLocalTime(f.Now, b)}
		if s.RequestedMaster != "" {
			c.Master = uniqueMemoryMaster(memoryFact{Value: s.RequestedMaster}, b.ID, eligible)
			if c.Master.ID == 0 {
				continue
			}
		}
		result = append(result, c)
	}
	return result, true
}

func fullChoice(m alternativeMatch, s botState) bool {
	a := s.Alternatives[m.Variant-1]
	want := 0
	if len(a.PreferredBranchIDs) > 0 {
		want += activeSpecBundle.dialogPolicy.PreferredBranchWeight
	}
	if len(a.PreferredMasterNames)+len(a.PreferredMasterIDs) > 0 {
		want += activeSpecBundle.dialogPolicy.PreferredMasterWeight
	}
	for _, p := range a.Preferences {
		if len(p.Preferred) > 0 {
			want += activeSpecBundle.dialogPolicy.Choices.Weight
		}
	}
	return m.Score == want
}

func choiceMatches(matches []alternativeMatch, s botState, browse bool, candidates []botFlexibleBranch) []alternativeMatch {
	if !browse {
		if slices.ContainsFunc(matches, func(m alternativeMatch) bool { return fullChoice(m, s) }) {
			matches = slices.DeleteFunc(matches, func(m alternativeMatch) bool { return !fullChoice(m, s) })
		}
		if !hasChoices(s.Alternatives, "service") && !hasChoices(s.Alternatives, "level") {
			return matches
		}
	}
	slices.SortStableFunc(matches, func(a, b alternativeMatch) int { return a.Slot.StartAt.Compare(b.Slot.StartAt) })
	seen := map[string]bool{}
	for i, m := range matches {
		c, master := slotStaff(m.Slot, candidates)
		key := fmt.Sprintf("%d/%d/%s", m.Slot.BranchID, m.Slot.ServiceID, preferenceLevel(c, master))
		matches[i].Priority = !seen[key]
		if browse {
			matches[i].Score = 0
		}
		seen[key] = true
	}
	return matches
}

func slotStaff(slot BookingSlot, cs []botFlexibleBranch) (botFlexibleBranch, BookingMaster) {
	for _, c := range cs {
		if slot.BranchID != c.Branch.ID || slot.ServiceID != c.Service.ID {
			continue
		}
		for _, m := range c.Masters {
			if slot.MasterID == m.ID {
				return c, m
			}
		}
	}
	return botFlexibleBranch{}, BookingMaster{}
}

func (f botFlexibleInput) choiceText(slots []BookingSlot, cs []botFlexibleBranch, s botState) string {
	heading := "flexible_offer_heading"
	if f.Decision.browse {
		heading = "choice_browse"
	}
	var lines []string
	for _, slot := range slots {
		c, m := slotStaff(slot, cs)
		label, _ := masterChoiceLabel(c, m, m.Name)
		line := renderBotPrompt("slot_line", "{branch}", shortBranchName(c.Branch.Name), "{day}", offerDay(slot.StartAt), "{time}", slot.StartAt.Format("15:04"))
		lines = append(lines, renderBotPrompt("choice_slot", "{slot}", line, "{master}", label, "{service}", c.Service.Name, "{price}", catalogPriceText(staffQuote(c, m))))
	}
	if !f.Decision.browse && len(slots) > 0 {
		plan, err := alternativePlan(cs, s, &slots[0])
		if err == nil && len(plan) > 0 {
			match := plan[0].match(slots[0], s)
			if match.Variant != 0 && !fullChoice(match, s) {
				heading = "choice_partial"
			}
		}
	}
	question := "flexible_offer_question"
	if len(slots) == 1 {
		question = "flexible_single_question"
	}
	return strings.Join(append(append([]string{botPrompt(heading)}, lines...), botPrompt(question)), "\n")
}
