package main

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

var (
	errSearchLimit  = errors.New("alternative search limit exceeded")
	errSearchMaster = errors.New("alternative master unresolved")
)

// A read can be shared across overlapping alternatives, but all constraints
// on a returned slot must be satisfied by the same alternative.
type alternativeDay struct {
	Query     BookingSlotQuery
	Variants  []int // one-based indices in the customer's request and in Debug
	candidate pilotFlexibleBranch
	start     time.Time
	priority  bool
}

func allowsID(id int64, required, excluded []int64) bool {
	return !slices.Contains(excluded, id) && (len(required) == 0 || slices.Contains(required, id))
}

func allowedAlternativeMasters(a BookingAlternative, c pilotFlexibleBranch) []int64 {
	var ids []int64
	for _, m := range c.Masters {
		if m.ID > 0 && (c.Master.ID == 0 || c.Master.ID == m.ID) && allowsID(m.ID, a.MasterIDs, a.ExcludedMasterIDs) {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func alternativeRanges(a BookingAlternative, state pilotState, today time.Time) []BookingDateRange {
	if len(a.DateRanges) > 0 {
		return a.DateRanges
	}
	if state.Date != "" {
		return []BookingDateRange{{From: state.Date, To: state.Date}}
	}
	from, to := state.DateFrom, state.DateTo
	if from == "" {
		from = today.Format(time.DateOnly)
	}
	if to == "" && (state.Nearest || state.DateFrom != "") {
		start, err := time.ParseInLocation(time.DateOnly, max(from, today.Format(time.DateOnly)), today.Location())
		if err == nil {
			to = start.AddDate(0, 0, activeSpecBundle.readLimits.NearestDays-1).Format(time.DateOnly)
		}
	}
	return []BookingDateRange{{From: from, To: to}}
}

func alternativePlan(candidates []pilotFlexibleBranch, state pilotState, recheck *BookingSlot) ([]alternativeDay, error) {
	policy := activeSpecBundle.searchPolicy
	type key struct {
		branch, service int64
		date            string
	}
	byKey := map[key]int{}
	dates := map[string]bool{}
	var plan []alternativeDay
	// A day explicitly separated from "other days" takes precedence in balanced offers.
	exceptions := map[string]bool{}
	for _, a := range state.Alternatives {
		for _, date := range a.ExcludedDates {
			exceptions[date] = true
		}
	}
	for i, a := range state.Alternatives {
		known := map[int64]bool{}
		hasBranch, hasMaster := false, false
		for _, c := range candidates {
			if !allowsID(c.Branch.ID, a.BranchIDs, a.ExcludedBranchIDs) {
				continue
			}
			hasBranch = true
			for _, m := range c.Masters {
				known[m.ID] = true
			}
			allowed := allowedAlternativeMasters(a, c)
			if len(allowed) == 0 {
				continue
			}
			hasMaster = true
			if recheck != nil && (recheck.BranchID != c.Branch.ID || recheck.ServiceID != c.Service.ID || !slices.Contains(allowed, recheck.MasterID)) {
				continue
			}
			for _, r := range alternativeRanges(a, state, c.Today) {
				start, err := time.ParseInLocation(time.DateOnly, r.From, c.Today.Location())
				if err != nil {
					return nil, errSearchLimit
				}
				end, err := time.ParseInLocation(time.DateOnly, r.To, c.Today.Location())
				if err != nil || end.Before(start) || !end.Before(start.AddDate(0, 0, policy.MaxSearchDays)) {
					return nil, errSearchLimit
				}
				for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
					date := day.Format(time.DateOnly)
					if date < c.Today.Format(time.DateOnly) || slices.Contains(a.ExcludedDates, date) {
						continue
					}
					if recheck != nil && date != recheck.StartAt.Format(time.DateOnly) {
						continue
					}
					dates[date] = true
					if len(dates) > policy.MaxSearchDays {
						return nil, errSearchLimit
					}
					k := key{c.Branch.ID, c.Service.ID, date}
					idx, exists := byKey[k]
					if !exists {
						if len(plan) >= policy.MaxRequests && policy.Strategy != "first_available" {
							return nil, errSearchLimit
						}
						idx = len(plan)
						byKey[k] = idx
						plan = append(plan, alternativeDay{candidate: c, start: day, Query: BookingSlotQuery{BranchID: k.branch, ServiceID: k.service, Date: k.date}})
					}
					if exceptions[date] && r.From == r.To && policy.Strategy == "balanced" {
						plan[idx].priority = true
					}
					if !slices.Contains(plan[idx].Variants, i+1) {
						plan[idx].Variants = append(plan[idx].Variants, i+1)
					}
				}
			}
		}
		if hasBranch && !hasMaster {
			return nil, errSearchMaster
		}
		if hasBranch {
			for _, group := range [][]int64{a.MasterIDs, a.PreferredMasterIDs, a.ExcludedMasterIDs} {
				for _, id := range group {
					if !known[id] {
						return nil, errSearchMaster
					}
				}
			}
		}
	}
	for i := range plan {
		task := &plan[i]
		var allowed []int64
		for _, m := range task.candidate.Masters {
			if slices.ContainsFunc(task.Variants, func(v int) bool {
				a := state.Alternatives[v-1]
				return (task.candidate.Master.ID == 0 || m.ID == task.candidate.Master.ID) && allowsID(m.ID, a.MasterIDs, a.ExcludedMasterIDs)
			}) {
				allowed = append(allowed, m.ID)
			} else {
				task.Query.ExcludedMasterIDs = append(task.Query.ExcludedMasterIDs, m.ID)
			}
		}
		if len(allowed) == 1 {
			task.Query.MasterID = allowed[0]
		}
		if recheck != nil {
			task.Query.MasterID = recheck.MasterID
		}
	}
	slices.SortStableFunc(plan, func(a, b alternativeDay) int {
		if a.priority != b.priority {
			if a.priority {
				return -1
			}
			return 1
		}
		return a.start.Compare(b.start)
	})
	return plan, nil
}

func alternativeTime(a BookingAlternative, state pilotState, clock string) bool {
	if len(a.TimeWindows) == 0 {
		return (state.PreferredTime == "" || clock == state.PreferredTime) && (state.After == "" || clock > state.After || clock == state.After && !state.AfterExclusive)
	}
	return slices.ContainsFunc(a.TimeWindows, func(w BookingTimeWindow) bool {
		return (w.From == "" || clock > w.From || clock == w.From && !w.FromExclusive) && (w.To == "" || clock < w.To || clock == w.To && !w.ToExclusive)
	})
}

type alternativeMatch struct {
	Slot     BookingSlot
	Variant  int
	Score    int
	Priority bool
}

func (d alternativeDay) match(s BookingSlot, state pilotState) alternativeMatch {
	best := alternativeMatch{Slot: s, Priority: d.priority}
	for _, v := range d.Variants {
		a := state.Alternatives[v-1]
		if !allowsID(s.MasterID, a.MasterIDs, a.ExcludedMasterIDs) || !alternativeTime(a, state, s.StartAt.Format("15:04")) {
			continue
		}
		score := 0
		if slices.Contains(a.PreferredBranchIDs, s.BranchID) {
			score++
		}
		if slices.Contains(a.PreferredMasterIDs, s.MasterID) {
			score++
		}
		if best.Variant == 0 || score > best.Score {
			best.Variant = v
			best.Score = score
		}
	}
	return best
}

// Balanced offers distribute the first pass across dates, then distinct
// variants. Best-match offers maximize satisfied preferences before time.
func rankAlternativeMatches(matches []alternativeMatch, strategy string, limit int) []BookingSlot {
	slices.SortStableFunc(matches, func(a, b alternativeMatch) int {
		if a.Priority != b.Priority {
			if a.Priority {
				return -1
			}
			return 1
		}
		if strategy != "first_available" && a.Score != b.Score {
			return b.Score - a.Score
		}
		return a.Slot.StartAt.Compare(b.Slot.StartAt)
	})
	if strategy == "balanced" && limit > 1 && len(matches) > 2 {
		// Preserve the first choice, explicit preferences and the passes
		// for distinct dates and variants. Break ties by time of day.
		first := matches[0].Slot
		spread := activeSpecBundle.timeSpread
		for i := 1; i < len(matches); {
			base := matches[i]
			date := base.Slot.StartAt.Format(time.DateOnly)
			end := i + 1
			for end < len(matches) && matches[end].Priority == base.Priority && matches[end].Score == base.Score &&
				matches[end].Slot.StartAt.Format(time.DateOnly) == date {
				end++
			}
			slices.SortStableFunc(matches[i:end], func(a, b alternativeMatch) int {
				return spread.pairPreference(first, b.Slot) - spread.pairPreference(first, a.Slot)
			})
			i = end
		}
	}
	var result []BookingSlot
	seenDates := map[string]bool{}
	seenVariants := map[int]bool{}
	start := 2
	if strategy == "balanced" {
		start = 0
	}
passes:
	for pass := start; pass <= 2; pass++ {
		for _, m := range matches {
			if len(result) >= limit {
				break passes
			}
			date := m.Slot.StartAt.Format(time.DateOnly)
			if pass == 0 && seenDates[date] || pass == 1 && seenVariants[m.Variant] {
				continue
			}
			if slices.ContainsFunc(result, func(s BookingSlot) bool { return samePilotSlot(m.Slot, s) }) {
				continue
			}
			result = append(result, m.Slot)
			seenDates[date], seenVariants[m.Variant] = true, true
		}
	}
	if strategy == "balanced" && len(result) == 2 {
		first := matches[0]
		for _, m := range matches {
			if m.Priority == first.Priority && m.Score == first.Score && m.Variant == first.Variant &&
				activeSpecBundle.timeSpread.canSwapFirst(result, m.Slot) {
				result[0] = m.Slot
				break
			}
		}
	}
	return result
}

func (f pilotFlexibleInput) searchAlternatives(candidates []pilotFlexibleBranch, state pilotState, recheck *BookingSlot) ([]BookingSlot, error) {
	started := time.Now()
	policy := activeSpecBundle.searchPolicy
	trace, _ := f.Context.Value(pilotTraceContextKey{}).(*pilotTrace)
	debug := trace != nil && trace.debug
	plan, err := alternativePlan(candidates, state, recheck)
	if err != nil {
		reason := "alternative_limit_exceeded"
		if errors.Is(err, errSearchMaster) {
			reason = "alternative_master_unresolved"
		}
		f.Event("alternative-plan", "error", reason, started)
		if debug {
			trace.data(state.Alternatives, reason)
		}
		return nil, err
	}
	event := f.Event("alternative-plan", "ok", "alternative_plan_ready", started)
	event.Why = "Проверить связанные условия без смешивания разных вариантов"
	event.Detail = fmt.Sprintf("Вариантов %d · проверок по филиалам и дням %d · лимит %d", len(state.Alternatives), len(plan), policy.MaxRequests)
	if debug {
		trace.data(state.Alternatives, plan)
	}
	var matches []alternativeMatch
	reads := 0
	for _, task := range plan {
		if len(matches) > 0 && policy.Strategy == "first_available" {
			// A branch in another zone can still have an earlier slot on this day.
			earliest := slices.MinFunc(matches, func(a, b alternativeMatch) int { return a.Slot.StartAt.Compare(b.Slot.StartAt) })
			if task.start.After(earliest.Slot.StartAt) {
				break
			}
		}
		if reads >= policy.MaxRequests {
			f.Event("alternative-plan", "error", "alternative_limit_exceeded", started)
			return nil, errSearchLimit
		}
		start := time.Now()
		q := task.Query
		reads++
		raw, err := f.Booking.SearchAvailableSlots(f.Context, q)
		if err != nil {
			reason := "slot_query_failed"
			if recheck != nil {
				reason = "slot_recheck_failed"
			}
			f.Event("alternative-search", "error", reason, start)
			if debug {
				trace.data(task, reason)
			}
			return nil, err
		}
		filtered, rejected := pilotFilterSlots(raw, q.BranchID, q.ServiceID, q.MasterID, task.candidate.Masters, q.Date, "", false, f.Now)
		before := len(matches)
		for _, slot := range filtered {
			if recheck != nil && !samePilotSlot(*recheck, slot) {
				rejected["Другое окно"]++
				continue
			}
			match := task.match(slot, state)
			if match.Variant == 0 {
				rejected["Мастер или время не соответствуют варианту"]++
				continue
			}
			matches = append(matches, match)
		}
		event = f.Event("alternative-search", "ok", "alternative_day_checked", start)
		event.Why = "Проверить доступность по дате, филиалу, мастеру и интервалам времени"
		event.Detail = fmt.Sprintf("Варианты %v · получено %d · подходят %d", task.Variants, len(raw), len(matches)-before)
		if debug {
			trace.data(task, map[string]any{"Отклонены": rejected, "Подходят": matches[before:]})
		}
	}
	selected := rankAlternativeMatches(matches, policy.Strategy, pilotSlotOfferLimit())
	event = f.Event("alternative-plan", "ok", "alternative_offer_ranked", started)
	event.Why = "Отобрать подходящие окна без повторов"
	event.Detail = fmt.Sprintf("Стратегия %s · проверок %d · отобрано %d", policy.Strategy, reads, len(selected))
	if debug {
		trace.data(matches, selected)
	}
	return selected, nil
}
