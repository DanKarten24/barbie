package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)


func shortBranchName(name string) string {
	name = strings.TrimSpace(name)
	short := strings.TrimSpace(botPattern("branch_brand").ReplaceAllString(name, ""))
	if short == "" || strings.EqualFold(short, "на") {
		return name
	}
	return short
}

func offerDay(day time.Time) string {
	return renderBotPrompt("day_label", "{day}", fmt.Sprint(day.Day()), "{month}", activeSpecBundle.language.Months[day.Month()-1].Name)
}


func normalizeAvailability(in botModelInput, d *botDecision) {
	if d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Month != "" || d.MonthPart != "" || alternativeDates(d.Alternatives) {
		// A concrete constraint takes precedence over a redundant nearest flag.
		d.Nearest = false
		return
	}
	if !*activeSpecBundle.dialogPolicy.Nearest || in.State.Date != "" || in.State.DateFrom != "" || in.State.DateTo != "" || alternativeDates(in.State.Alternatives) ||
		d.Confirm || d.Time != "" || !botPattern("open_availability").MatchString(in.Message) || botPattern("calendar_hint").MatchString(in.Message) {
		return
	}
	d.Nearest, d.DateNeedsClarification = true, false
}

type slotTimeSpread struct {
	SingleOfferSpanMinutes int `yaml:"single_offer_span_minutes"`
	PreferDistinctMasters bool `yaml:"prefer_distinct_masters"`
	AfternoonHour       int `yaml:"afternoon_hour"`
	EveningHour         int `yaml:"evening_hour"`
	PreferredGapMinutes int `yaml:"preferred_gap_minutes"`
}

// Keep the first ranked option only when the entire set describes one short window.
func (p slotTimeSpread) compactOffer(slots []BookingSlot) bool {
	if len(slots) < 2 || slots[0].MasterID <= 0 {
		return false
	}
	first := slots[0]
	low, high := first.StartAt, first.StartAt
	for _, s := range slots[1:] {
		if s.MasterID != first.MasterID || s.ServiceID != first.ServiceID || s.BranchID != first.BranchID ||
			s.StartAt.Format(time.DateOnly) != first.StartAt.Format(time.DateOnly) {
			return false
		}
		if s.StartAt.Before(low) { low = s.StartAt }
		if s.StartAt.After(high) { high = s.StartAt }
	}
	return high.Sub(low) <= time.Duration(p.SingleOfferSpanMinutes)*time.Minute
}

// Look beyond the display limit before reducing a pair to one option.
func (p slotTimeSpread) spreadOptions(selected, all []BookingSlot) []BookingSlot {
	if !p.compactOffer(selected) {
		return selected
	}
	for _, other := range all {
		if !p.compactOffer([]BookingSlot{selected[0], other}) {
			selected = slices.Clone(selected)
			selected[len(selected)-1] = other
			break
		}
	}
	return selected
}

func (p slotTimeSpread) compactConfirmation(s *botState, candidates []botFlexibleBranch, ranked bool) string {
	if s.OfferOtherStaff || s.OfferTier != "" || !p.compactOffer(s.Options) {
		return ""
	}
	slot := s.Options[0]
	for _, other := range s.Options[1:] {
		if !ranked && other.StartAt.Before(slot.StartAt) {
			slot = other
		}
	}
	c, m := slotStaff(slot, candidates)
	if m.ID == 0 || c.Service.ID == 0 {
		return ""
	}
	s.Branch, s.Service, s.Master = c.Branch, c.Service, m
	s.Date, s.DateFrom, s.DateTo = slot.StartAt.Format(time.DateOnly), "", ""
	s.BranchChoices, s.FlexibleBooking, s.Alternatives, s.Nearest = nil, nil, nil, false
	s.Options, s.Selected = []BookingSlot{slot}, &slot
	label, _ := masterChoiceLabel(c, m, m.Name)
	service := s.Service
	if short := activeSpecBundle.baseServices.ProposalLabels[service.Name]; short != "" {
		service.Name = short
	}
	details := visitDetails(s.Branch, slot.StartAt, label, []BookingService{service})
	if s.Service.PriceMin != nil && s.Service.PriceMax != nil {
		details += "\n" + proposalCost(s.Service)
	}
	return renderBotPrompt("booking_confirmation", "{details}", details)
}

func (p slotTimeSpread) period(t time.Time) int {
	switch {
	case t.Hour() < p.AfternoonHour:
		return 0
	case t.Hour() < p.EveningHour:
		return 1
	default:
		return 2
	}
}

// Compare local clock times, so two mornings on different dates are still
// mornings. Spacing is a preference, never a filter on eligible options.
func (p slotTimeSpread) preference(a, b time.Time) int {
	if p.PreferredGapMinutes == 0 {
		return 0
	}
	gap := (a.Hour()-b.Hour())*60 + a.Minute() - b.Minute()
	if gap < 0 {
		gap = -gap
	}
	switch {
	case gap >= p.PreferredGapMinutes && p.period(a) != p.period(b):
		return 3
	case gap >= p.PreferredGapMinutes:
		return 2
	case gap*2 >= p.PreferredGapMinutes:
		return 1
	default:
		return 0
	}
}

// Time bands outrank staff diversity. Compare only verified candidates.
func (p slotTimeSpread) pairPreference(first, other BookingSlot) int {
	score := 2 * p.preference(first.StartAt, other.StartAt)
	if p.PreferDistinctMasters && !first.StartAt.Equal(other.StartAt) && first.MasterID > 0 && other.MasterID > 0 && first.MasterID != other.MasterID {
		score++
	}
	return score
}

// When both offers use the same master, another master may be free at
// the very same first start. Keep the date, time, branch and service.
func (p slotTimeSpread) canSwapFirst(pair []BookingSlot, candidate BookingSlot) bool {
	return p.PreferDistinctMasters && len(pair) == 2 && pair[0].MasterID == pair[1].MasterID &&
		candidate.MasterID > 0 && candidate.MasterID != pair[1].MasterID &&
		candidate.BranchID == pair[0].BranchID && candidate.ServiceID == pair[0].ServiceID &&
		candidate.StartAt.Equal(pair[0].StartAt)
}

// Keep the earliest start. Rank subsequent choices by time spread, then
// branch and master diversity. Never repeat an indistinguishable choice.
func diverseSlots(slots []BookingSlot, limit int) []BookingSlot {
	var result []BookingSlot
	for len(result) < limit {
		best, score := -1, -1
		for i, s := range slots {
			spread := 7
			value := 7
			for _, old := range result {
				spread = min(spread, activeSpecBundle.timeSpread.pairPreference(old, s))
				if old.BranchID == s.BranchID {
					value &^= 4
				}
				if old.MasterID == s.MasterID {
					value &^= 1
				}
				if old.StartAt.Equal(s.StartAt) {
					value &^= 2
					if old.BranchID == s.BranchID && old.MasterID == s.MasterID {
						value = -1
						break
					}
				}
			}
			// For equal spread, take the earliest slot in a new branch.
			if value >= 4 {
				value = 4
			}
			if value < 0 {
				continue
			}
			value += spread * 8 // Higher priority than all three diversity bits.
			if value > score || value == score && best >= 0 && s.StartAt.Before(slots[best].StartAt) {
				best, score = i, value
			}
		}
		if best < 0 {
			break
		}
		result = append(result, slots[best])
	}
	slices.SortStableFunc(result, func(a, b BookingSlot) int { return a.StartAt.Compare(b.StartAt) })
	for _, candidate := range slots {
		if activeSpecBundle.timeSpread.canSwapFirst(result, candidate) {
			result[0] = candidate
			break
		}
	}
	return result
}
