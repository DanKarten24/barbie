package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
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
	candidate botFlexibleBranch
	start     time.Time
	priority  bool
}

func allowsID(id int64, required, excluded []int64) bool {
	return !slices.Contains(excluded, id) && (len(required) == 0 || slices.Contains(required, id))
}

func allowedAlternativeMasters(a BookingAlternative, c botFlexibleBranch) []int64 {
	var ids []int64
	for _, m := range c.Masters {
		if m.ID > 0 && (c.Master.ID == 0 || c.Master.ID == m.ID) && allowsID(m.ID, a.MasterIDs, a.ExcludedMasterIDs) {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func alternativeRanges(a BookingAlternative, state botState, today time.Time) []BookingDateRange {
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

func alternativePlan(candidates []botFlexibleBranch, state botState, recheck *BookingSlot) ([]alternativeDay, error) {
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
					if !choiceDay(a,c,day){continue}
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

func alternativeTime(a BookingAlternative, state botState, clock string) bool {
	if len(a.TimeWindows) == 0 {
		return (state.PreferredTime == "" || clock == state.PreferredTime) && (state.After == "" || clock > state.After || clock == state.After && !state.AfterExclusive)
	}
	return slices.ContainsFunc(a.TimeWindows, func(w BookingTimeWindow) bool {
		return (w.From == "" || clock > w.From || clock == w.From && !w.FromExclusive) && (w.To == "" || clock < w.To || clock == w.To && !w.ToExclusive)
	})
}

// Keep exact requests separate from checked alternatives. Only explicit
// point times may move; ranges and "after" constraints stay hard limits.
type nearbySearch struct {
	times []string
	slots []nearbySlot
}

type nearbySlot struct {
	slot BookingSlot
	gap  int
}

func exactClocks(a BookingAlternative, s botState) []string {
	if len(a.TimeWindows) == 0 {
		if s.PreferredTime != "" {
			return []string{s.PreferredTime}
		}
		return nil
	}
	var times []string
	for _, w := range a.TimeWindows {
		if w.From == "" || w.From != w.To || w.FromExclusive || w.ToExclusive {
			return nil
		}
		times = append(times, w.From)
	}
	return times
}

func requestedClocks(s botState) []string {
	if len(s.Alternatives) == 0 {
		return exactClocks(BookingAlternative{}, s)
	}
	var times []string
	for _, a := range s.Alternatives {
		clocks := exactClocks(a, s)
		if len(clocks) == 0 {
			return nil
		}
		for _, clock := range clocks {
			if !slices.Contains(times, clock) {
				times = append(times, clock)
			}
		}
	}
	slices.Sort(times)
	return times
}

func unavailableText(times []string, scope botState) string {
	if len(times) == 0 || len(times) > activeSpecBundle.language.UnavailableTimes {
		return ""
	}
	for _, clock := range times {
		if _, err := time.Parse("15:04", clock); err != nil || len(clock) != 5 {
			return ""
		}
	}
	label := times[0]
	if len(times) > 1 {
		label = renderBotPrompt("last_time_pair", "{first}", strings.Join(times[:len(times)-1], ", "), "{last}", times[len(times)-1])
	}
	date := scope.Date
	if len(scope.Alternatives) == 1 && len(scope.Alternatives[0].DateRanges) == 1 {
		r := scope.Alternatives[0].DateRanges[0]
		date = ""
		if r.From == r.To {
			date = r.From
		}
	} else if alternativeDates(scope.Alternatives) {
		date = ""
	}
	if day, err := time.Parse(time.DateOnly, date); err == nil {
		return renderBotPrompt("unavailable_day", "{day}", offerDay(day), "{times}", label)
	}
	return strings.ReplaceAll(botPrompt("unavailable_times"), "{times}", label)
}

func (n *nearbySearch) consider(slot BookingSlot, clocks []string, s botState) {
	if n == nil || !activeSpecBundle.searchPolicy.SuggestNearby || len(n.times) == 0 {
		return
	}
	clock := slot.StartAt.Format("15:04")
	if clock < s.After || (s.AfterExclusive && clock == s.After) {
		return
	}
	gap := 1440
	for _, target := range clocks {
		t, err := time.Parse("15:04", target)
		if err != nil {
			continue
		}
		diff := (slot.StartAt.Hour()-t.Hour())*60 + slot.StartAt.Minute() - t.Minute()
		gap = min(gap, max(diff, -diff))
	}
	if gap > 0 && gap < 1440 {
		n.slots = append(n.slots, nearbySlot{slot, gap})
	}
}

func (n nearbySearch) closest(policy bookingSearchPolicy) ([]BookingSlot, bool) {
	slices.SortStableFunc(n.slots, func(a, b nearbySlot) int {
		if a.gap != b.gap {
			return a.gap - b.gap
		}
		return a.slot.StartAt.Compare(b.slot.StartAt)
	})
	if len(n.slots) > 0 && n.slots[0].gap <= policy.NearbyConfirmationMinutes {
		return []BookingSlot{n.slots[0].slot}, true
	}
	var result []BookingSlot
	for _, entry := range n.slots {
		if slices.ContainsFunc(result, func(s BookingSlot) bool {
			return s.StartAt.Format("2006-01-02 15:04") == entry.slot.StartAt.Format("2006-01-02 15:04")
		}) {
			continue
		}
		result = append(result, entry.slot)
		if len(result) == botSlotOfferLimit() {
			break
		}
	}
	if activeSpecBundle.timeSpread.compactOffer(result) {
		for _, other := range n.slots {
			if other.slot.StartAt.Equal(result[0].StartAt) { continue }
			result = activeSpecBundle.timeSpread.spreadOptions(result, []BookingSlot{other.slot})
			if !activeSpecBundle.timeSpread.compactOffer(result) { break }
		}
	}
	return result, false
}

type alternativeMatch struct {
	Slot     BookingSlot
	Variant  int
	Score    int
	Priority bool
}

func (d alternativeDay) match(s BookingSlot, state botState) alternativeMatch {
	best := alternativeMatch{Slot: s, Priority: d.priority}
	for _, v := range d.Variants {
		a := state.Alternatives[v-1]
		if !allowsID(s.MasterID, a.MasterIDs, a.ExcludedMasterIDs) || !alternativeTime(a, state, s.StartAt.Format("15:04")) {
			continue
		}
		score,ok:=choiceScore(a,d.candidate,s)
		if !ok{continue}
		if slices.Contains(a.PreferredBranchIDs, s.BranchID) {
			score += activeSpecBundle.dialogPolicy.PreferredBranchWeight
		}
		if slices.Contains(a.PreferredMasterIDs, s.MasterID) {
			score += activeSpecBundle.dialogPolicy.PreferredMasterWeight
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
			if slices.ContainsFunc(result, func(s BookingSlot) bool { return sameBotSlot(m.Slot, s) }) {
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

func (f botFlexibleInput) searchAlternatives(candidates []botFlexibleBranch, state botState, recheck *BookingSlot) ([]BookingSlot, error) {
	started := time.Now()
	policy := activeSpecBundle.searchPolicy
	trace, _ := f.Context.Value(botTraceContextKey{}).(*botTrace)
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
		filtered, rejected := botFilterSlots(raw, q.BranchID, q.ServiceID, q.MasterID, task.candidate.Masters, q.Date, "", false, task.candidate.Today)
		before := len(matches)
		for _, slot := range filtered {
			if recheck != nil && !sameBotSlot(*recheck, slot) {
				rejected["Другое окно"]++
				continue
			}
			match := task.match(slot, state)
			if match.Variant == 0 && f.nearby != nil && !hasChoices(state.Alternatives,"") {
				for _, v := range task.Variants {
					a := state.Alternatives[v-1]
					clocks := exactClocks(a, state)
					if len(clocks) == 0 || !allowsID(slot.MasterID, a.MasterIDs, a.ExcludedMasterIDs) {
						continue
					}
					if recheck == nil {
						f.nearby.consider(slot, clocks, state)
					} else if f.Decision.Time == slot.StartAt.Format("15:04") && slices.ContainsFunc(f.Previous.Options, func(old BookingSlot) bool {
						return sameBotSlot(old, slot)
					}) {
						// Only the specific previously offered and freshly rechecked slot.
						match.Variant = v
						break
					}
				}
			}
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
	if hasChoices(state.Alternatives,"")&&recheck==nil{
		matches=choiceMatches(matches,state,f.Decision.browse,candidates)
	}
	selected := rankAlternativeMatches(matches, policy.Strategy, botSlotOfferLimit())
	if activeSpecBundle.timeSpread.compactOffer(selected) {
		for _, other := range matches {
			if other.Priority != matches[0].Priority || other.Score != matches[0].Score { continue }
			selected = activeSpecBundle.timeSpread.spreadOptions(selected, []BookingSlot{other.Slot})
			if !activeSpecBundle.timeSpread.compactOffer(selected) { break }
		}
	}
	event = f.Event("alternative-plan", "ok", "alternative_offer_ranked", started)
	event.Why = "Отобрать подходящие окна без повторов"
	event.Detail = fmt.Sprintf("Стратегия %s · проверок %d · отобрано %d", policy.Strategy, reads, len(selected))
	if debug {
		trace.data(matches, selected)
	}
	return selected, nil
}
