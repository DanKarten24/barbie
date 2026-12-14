package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var branchBrand = regexp.MustCompile(`(?i)^barbie\s+studio(?:\s+на)?[\s·,:–—-]+`)

func shortBranchName(name string) string {
	name = strings.TrimSpace(name)
	short := strings.TrimSpace(branchBrand.ReplaceAllString(name, ""))
	if short == "" || strings.EqualFold(short, "на") {
		return name
	}
	return short
}

func offerDay(day time.Time) string {
	months := [...]string{"", "января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}
	return fmt.Sprintf("%d %s", day.Day(), months[day.Month()])
}

var openAvailability = regexp.MustCompile(`(?i)(?:^|[^а-яё])(?:(?:могу|можно)\s+(?:ли\s+)?(?:я\s+)?записаться|окн[аоуе]|окон|окош[а-яё]*|свободн[а-яё]*\s+(?:врем[яе]|мест[ао]|слот[а-яё]*)|когда\s+(?:можно|есть|свобод[а-яё]*)|какие\s+есть\s+слоты)(?:$|[^а-яё])`)
var calendarHint = regexp.MustCompile(`(?i)\d|сегодня|завтра|недел|выходн|будн|понедель|вторник|сред[ауые]|четверг|пятниц|суббот|воскресен|месяц|(?:^|[^а-яё])(?:пн|вт|ср|чт|пт|сб|вс|` + botRussianMonthNames + `)(?:$|[^а-яё])`)

func normalizeAvailability(in botModelInput, d *botDecision) {
	if d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Month != "" || d.MonthPart != "" || alternativeDates(d.Alternatives) {
		// A concrete constraint takes precedence over a redundant nearest flag.
		d.Nearest = false
		return
	}
	if in.State.Date != "" || in.State.DateFrom != "" || in.State.DateTo != "" || alternativeDates(in.State.Alternatives) ||
		d.Confirm || d.Time != "" || !openAvailability.MatchString(in.Message) || calendarHint.MatchString(in.Message) {
		return
	}
	d.Nearest, d.DateNeedsClarification = true, false
}

type slotTimeSpread struct {
	PreferDistinctMasters bool `yaml:"prefer_distinct_masters"`
	AfternoonHour       int `yaml:"afternoon_hour"`
	EveningHour         int `yaml:"evening_hour"`
	PreferredGapMinutes int `yaml:"preferred_gap_minutes"`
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
