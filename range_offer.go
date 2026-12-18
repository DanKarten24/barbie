package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type openRangePolicy struct {
	CheckNamedDay *bool  `yaml:"check_named_day"`
	Days          int    `yaml:"days"`
	Times         int    `yaml:"times_per_day"`
	Percent       int    `yaml:"earlier_percent"`
	MaxDays       int    `yaml:"earlier_max_days"`
	After         string `yaml:"after_day"`
	Strict        string `yaml:"strict"`
	after, strict *regexp.Regexp
}

func (p *openRangePolicy) compile() error {
	invalid := func(key string) error {
		return fmt.Errorf("%s: invalid runtime_contract.open_range.%s", slotOfferSpecPath, key)
	}
	if p.CheckNamedDay == nil {
		return invalid("check_named_day")
	}
	for _, field := range []struct {
		key      string
		n, limit int
	}{
		{"days", p.Days, 4}, {"times_per_day", p.Times, 4}, {"earlier_percent", p.Percent, 100}, {"earlier_max_days", p.MaxDays, 7},
	} {
		if field.n < 1 || field.n > field.limit {
			return invalid(field.key)
		}
	}
	var err error
	p.after, err = regexp.Compile(p.After)
	if err != nil || p.after.NumSubexp() != 1 || p.after.MatchString("") {
		return invalid("after_day")
	}
	p.strict, err = regexp.Compile(p.Strict)
	if err != nil || p.strict.MatchString("") {
		return invalid("strict")
	}
	return nil
}

func openDates(s botState) bool {
	return s.Date == "" && s.DateFrom != "" && s.DateTo == "" && len(s.Alternatives) == 0
}

func selectsRangeSlot(s botState, d botDecision) bool {
	return openDates(s) && d.Date != "" && d.Time != "" && !d.ChangeService && !d.Alternative && !d.NewBooking &&
		slices.ContainsFunc(s.Options, func(slot BookingSlot) bool {
			return slot.StartAt.Format(time.DateOnly) == d.Date && slot.StartAt.Format("15:04") == d.Time
		})
}

// Only the literal day named in a soft "after" request is an anchor.
// The normalised lower bound is the following day. Never move that bound.
func (p openRangePolicy) earlier(message string, s botState, now time.Time) []string {
	if !openDates(s) || s.PreferredTime != "" || p.strict.MatchString(message) {
		return nil
	}
	hits := p.after.FindAllStringSubmatch(message, -1)
	if len(hits) != 1 {
		return nil
	}
	n, err := strconv.Atoi(hits[0][1])
	if err != nil {
		return nil
	}
	from, err := time.Parse(time.DateOnly, s.DateFrom)
	if err != nil {
		return nil
	}
	anchor := from.AddDate(0, 0, -1)
	if anchor.Day() != n {
		return nil
	}
	today, _ := time.Parse(time.DateOnly, now.Format(time.DateOnly))
	ahead := int(anchor.Sub(today) / (24 * time.Hour))
	if ahead < 0 {
		return nil
	}
	count := min(p.MaxDays, max(1, (ahead*p.Percent+50)/100))
	var dates []string
	if *p.CheckNamedDay {
		dates = append(dates, anchor.Format(time.DateOnly))
	}
	for i := 1; i <= count; i++ {
		date := anchor.AddDate(0, 0, -i)
		if !date.Before(today) {
			dates = append(dates, date.Format(time.DateOnly))
		}
	}
	return dates
}

func (p openRangePolicy) selectDates(slots []BookingSlot) []BookingSlot {
	var dates []string
	group := map[string][]BookingSlot{}
	for _, slot := range slots {
		date := slot.StartAt.Format(time.DateOnly)
		if len(group[date]) == 0 {
			dates = append(dates, date)
		}
		group[date] = append(group[date], slot)
	}
	slices.Sort(dates)
	var result []BookingSlot
	for _, date := range dates[:min(len(dates), p.Days)] {
		result = append(result, selectFlexibleOfferSlots(group[date], p.Times, activeSpecBundle.flexibleRanking)...)
	}
	return result
}

// Kept only for rendering this turn. Options remain the sole source for rechecks.
type verifiedOffer struct {
	emptyBoundary bool
	scope   botFlexibleBranch
	earlier int
}

func (v verifiedOffer) render(s *botState, menu proposalMenu) string {
	c := v.scope
	if len(s.Options) == 0 || c.Service.ID == 0 || s.OfferOtherStaff || s.OfferTier != "" {
		return ""
	}
	named := s.RequestedMaster != "" && c.Master.ID != 0
	if !named && !openDates(*s) {
		return ""
	}
	if !openDates(*s) && s.PreferredTime != "" && s.Options[0].StartAt.Format("15:04") != s.PreferredTime {
		return ""
	}
	for _, slot := range s.Options {
		if slot.BranchID != c.Branch.ID || slot.ServiceID != c.Service.ID || named && slot.MasterID != c.Master.ID {
			return ""
		}
	}
	service := c.Service
	if item, ok := menu[proposalKey{c.Branch.ID, c.Service.ID}]; ok {
		service = item
		s.ProposedServices = []serviceProposal{{c.Branch.ID, item.ID, item.Name}}
	}
	var lines []string
	main := len(s.Options) - v.earlier
	if named && openDates(*s) {
		start, err := time.ParseInLocation(time.DateOnly, s.DateFrom, c.Today.Location())
		if start.Before(c.Today) {
			start = c.Today
		}
		end := start.AddDate(0, 0, activeSpecBundle.readLimits.NearestDays-1)
		if v.emptyBoundary {
			start = start.AddDate(0, 0, -1)
		}
		if main > 0 {
			end = s.Options[0].StartAt.AddDate(0, 0, -1)
		}
		if err == nil && end.Format(time.DateOnly) >= start.Format(time.DateOnly) {
			days := offerDay(start)
			if end.Format(time.DateOnly) != start.Format(time.DateOnly) {
				days = renderBotPrompt("range_span", "{first}", days, "{last}", offerDay(end))
			}
			lines = append(lines, renderBotPrompt("range_gap", "{days}", days))
		}
	}
	scope := renderBotPrompt("range_scope", "{branch}", bookingBranchAddress(c.Branch), "{service}", service.Name)
	// Only staff with a displayed slot belong in the heading.
	byID := make(map[int64]string)
	for _, m := range c.Masters {
		byID[m.ID], _ = masterChoiceLabel(c, m, m.Name)
	}
	if c.Master.ID > 0 && c.Master.Name != "" {
		if byID[c.Master.ID] == "" {
			byID[c.Master.ID], _ = masterChoiceLabel(c, c.Master, c.Master.Name)
		}
	}
	var names []string
	oneMaster := true
	for _, slot := range s.Options {
		name := byID[slot.MasterID]
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
		oneMaster = oneMaster && slot.MasterID == s.Options[0].MasterID
	}
	if len(names) > 0 {
		scope = renderBotPrompt("range_master", "{scope}", scope, "{master}", strings.Join(names, ", "))
	}
	lines = append(lines, scope)
	if service.PriceMin != nil && service.PriceMax != nil {
		lines = append(lines, renderBotPrompt("range_cost", "{price}", catalogPriceText(service)))
	}
	rows := 0
	for i := 0; i < len(s.Options); {
		if i == main {
			lines = append(lines, botPrompt("range_earlier"))
		}
		slot := s.Options[i]
		var times []string
		for i < len(s.Options) && s.Options[i].MasterID == slot.MasterID && s.Options[i].StartAt.Format(time.DateOnly) == slot.StartAt.Format(time.DateOnly) {
			times = append(times, s.Options[i].StartAt.Format("15:04"))
			i++
		}
		row := renderBotPrompt("range_row", "{day}", offerDay(slot.StartAt), "{times}", strings.Join(times, ", "))
		if !oneMaster {
			for _, m := range c.Masters {
				if m.ID == slot.MasterID {
					row = renderBotPrompt("slot_master", "{slot}", row, "{master}", m.Name)
					break
				}
			}
		}
		lines = append(lines, row)
		rows++
	}
	question := "flexible_offer_question"
	if rows == 1 {
		question = "flexible_single_question"
	}
	return strings.Join(append(lines, botPrompt(question)), "\n")
}

func (v verifiedOffer) prepareConfirmation(s *botState) bool {
	if len(s.Options) != 1 || v.earlier != 0 {
		return false
	}
	slot := s.Options[0]
	c := v.scope
	m := c.Master
	if m.ID != slot.MasterID {
		_, m = slotStaff(slot, []botFlexibleBranch{c})
	}
	if m.ID == 0 || slot.BranchID != c.Branch.ID || slot.ServiceID != c.Service.ID {
		return false
	}
	s.Branch, s.Service, s.Master = c.Branch, c.Service, m
	s.Date, s.DateFrom, s.DateTo = slot.StartAt.Format(time.DateOnly), "", ""
	s.BranchChoices, s.FlexibleBooking, s.Nearest = nil, nil, false
	s.Selected = &slot
	return true
}

func (s botState) groupedTimeQuestion(message string, now time.Time) string {
	if s.ExpectedAnswerFor != activeSpecBundle.expectedAnswerByMissing["missing_time"] ||
		s.Intent != "intent_booking_create" || s.Step != "slot" || s.Selected != nil || len(s.Options) < 2 ||
		s.OfferID == "" || s.ConfirmedOfferID != "" || now.Before(s.OfferAt) || now.Sub(s.OfferAt) > botOfferTTL() ||
		!botPattern("booking_consent").MatchString(strings.TrimSpace(message)) {
		return ""
	}
	first := s.Options[0]
	var times []string
	for _, slot := range s.Options {
		if slot.BranchID != first.BranchID || slot.ServiceID != first.ServiceID || slot.MasterID != first.MasterID ||
			slot.StartAt.Format(time.DateOnly) != first.StartAt.Format(time.DateOnly) {
			return ""
		}
		times = append(times, slot.StartAt.Format("15:04"))
	}
	return renderBotPrompt("range_choose_time", "{times}", strings.Join(times, ", "))
}
