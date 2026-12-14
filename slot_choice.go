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

var openAvailability = regexp.MustCompile(`(?i)(?:^|[^а-яё])(?:окн[аоуе]|окон|окош[а-яё]*|свободн[а-яё]*\s+(?:врем[яе]|мест[ао]|слот[а-яё]*)|когда\s+(?:можно|есть|свобод[а-яё]*)|какие\s+есть\s+слоты)(?:$|[^а-яё])`)
var calendarHint = regexp.MustCompile(`(?i)\d|сегодня|завтра|недел|выходн|будн|понедель|вторник|сред[ауые]|четверг|пятниц|суббот|воскресен|месяц|(?:^|[^а-яё])(?:пн|вт|ср|чт|пт|сб|вс|` + pilotRussianMonthNames + `)(?:$|[^а-яё])`)

func normalizeAvailability(in pilotModelInput, d *pilotDecision) {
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

// Start with the earliest slot, then prefer another branch and a different
// master and time. Only offer choices the customer can tell apart.
func diverseSlots(slots []BookingSlot, limit int) []BookingSlot {
	var result []BookingSlot
	for len(result) < limit {
		best, score := -1, -1
		for i, s := range slots {
			value := 7
			for _, old := range result {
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
			// A new branch gets its earliest window, even if the time
			// coincides with another branch's offer.
			if value >= 4 {
				value = 4
			}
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
	return result
}
