package main

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Participants keep services for different people separate, without personal data.
type BookingParticipant struct {
	Services     []string
	Match        string
	Simultaneous bool
}

func validateParticipants(ps []BookingParticipant) error {
	if len(ps) > activeSpecBundle.language.MaxParticipants {
		return errors.New("invalid_service_group")
	}
	for _, p := range ps {
		if len(p.Services) == 0 || len(p.Services) > activeSpecBundle.language.MaxServices || (p.Match != "all" && p.Match != "any") {
			return errors.New("invalid_service_group")
		}
		seen := map[string]bool{}
		for _, v := range p.Services {
			k := serviceKey(v)
			if k == "" || seen[k] || len(k) > activeSpecBundle.language.MaxServiceBytes {
				return errors.New("invalid_service_group")
			}
			seen[k] = true
		}
	}
	return nil
}

type BookingDateRange struct{ From, To string }
type BookingTimeWindow struct {
	From, To                   string
	FromExclusive, ToExclusive bool
}
type BookingAlternative struct {
	Preferences []BookingPreference
	BranchIDs, PreferredBranchIDs, ExcludedBranchIDs       []int64
	DateRanges                                             []BookingDateRange
	ExcludedDates                                          []string
	TimeWindows                                            []BookingTimeWindow
	MasterNames, PreferredMasterNames, ExcludedMasterNames []string
	MasterIDs                                              []int64 `json:",omitempty"`
	PreferredMasterIDs                                     []int64 `json:",omitempty"`
	ExcludedMasterIDs                                      []int64 `json:",omitempty"`
}

func alternativeDates(alts []BookingAlternative) bool {
	return len(alts) > 0 && !slices.ContainsFunc(alts, func(a BookingAlternative) bool { return len(a.DateRanges) == 0 })
}

func alternativeMasters(a BookingAlternative) bool {
	return len(a.MasterNames)+len(a.PreferredMasterNames)+len(a.ExcludedMasterNames)+len(a.MasterIDs)+len(a.PreferredMasterIDs)+len(a.ExcludedMasterIDs) > 0
}

// The model can leave the end of "other days" open. Bound it once, so a
// follow-up or slot recheck cannot silently move the original search window.
func prepareBookingAlternatives(input []BookingAlternative, branches []BookingBranch) ([]BookingAlternative, error) {
	policy := activeSpecBundle.searchPolicy
	if len(input) == 0 || len(input) > policy.MaxAlternatives {
		return input, nil
	}
	days := min(activeSpecBundle.readLimits.NearestDays, policy.MaxSearchDays)
	var valid []BookingAlternative
	var rejected error
	for _, a := range input {
		a.DateRanges = slices.Clone(a.DateRanges)
		for i, r := range a.DateRanges {
			if r.To != "" {
				continue
			}
			start, err := time.Parse(time.DateOnly, r.From)
			if err != nil {
				continue // validation below rejects the entire option
			}
			end := start.AddDate(0, 0, days-1).Format(time.DateOnly)
			a.DateRanges[i].To = end
			if len(a.DateRanges) == 1 {
				// An explicit exception beyond the bounded window is already out of scope.
				a.ExcludedDates = slices.DeleteFunc(slices.Clone(a.ExcludedDates), func(date string) bool {
					return validBookingRange(date, date, 0) && (date < r.From || date > end)
				})
			}
		}
		if err := policy.validate([]BookingAlternative{a}, branches); err != nil {
			rejected = err
			continue
		}
		valid = append(valid, a)
	}
	if len(valid) == 0 {
		return input, nil // preserve the normal failure and clarification path
	}
	return valid, rejected
}

func updateAlternatives(state *botState, d *botDecision, branches []BookingBranch) error {
	if d.ClearAlternatives && len(d.Alternatives) > 0 {
		return errors.New("invalid_or_conflicting_date_fields")
	}
	old := state.Alternatives
	if len(old) == 0 && len(d.Alternatives) == 0 {
		return nil
	}
	if d.ClearAlternatives {
		state.Alternatives = nil
		state.clearOffer()
		return nil
	}
	alts := slices.Clone(old)
	dateChange := d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Nearest || d.DateNeedsClarification
	branchChange := len(d.BranchIDs) > 0 || d.AnyBranch || d.BranchUnclear
	if len(d.Alternatives) > 0 {
		alts = slices.Clone(d.Alternatives)
		if alternativeDates(alts) && dateChange {
			return errors.New("invalid_or_conflicting_date_fields")
		}
	} else {
		// A scalar correction replaces only that dimension. Never edit prior snapshots.
		for i := range alts {
			a := &alts[i]
			if len(a.Preferences)>0 {
				a.Preferences=slices.DeleteFunc(slices.Clone(a.Preferences),func(p BookingPreference)bool{
					return dateChange&&(p.Field=="date"||p.Field=="weekday") || d.ClearTime&&p.Field=="time" || d.ChangeService&&p.Field=="service"
				})
			}
			if dateChange {
				a.DateRanges = nil
				a.ExcludedDates = nil
			}
			if branchChange {
				a.BranchIDs = nil
				a.PreferredBranchIDs = nil
				a.ExcludedBranchIDs = nil
			}
			if d.ClearTime || d.After != "" || (d.Time != "" && state.Step != "slot") {
				a.TimeWindows = nil
			}
			if d.AnyMaster || d.RequestedMaster != "" {
				a.MasterNames = nil
				a.PreferredMasterNames = nil
				a.ExcludedMasterNames = nil
			}
		}
	}
	if len(d.Alternatives) == 0 && (dateChange || branchChange || d.ClearTime || d.After != "" || d.Time != "" || d.AnyMaster || d.RequestedMaster != "" || d.ChangeService) {
		var distinct []BookingAlternative
		for _, a := range alts {
			if len(a.Preferences)+len(a.BranchIDs)+len(a.PreferredBranchIDs)+len(a.ExcludedBranchIDs)+len(a.DateRanges)+len(a.ExcludedDates)+len(a.TimeWindows) == 0 && !alternativeMasters(a) {
				continue
			}
			if !slices.ContainsFunc(distinct, func(b BookingAlternative) bool { return reflect.DeepEqual(a, b) }) {
				distinct = append(distinct, a)
			}
		}
		alts = distinct
	}
	if len(d.Alternatives) > 0 {
		if slices.ContainsFunc(alts, alternativeMasters) && (d.AnyMaster || d.RequestedMaster != "") {
			return errors.New("conflicting_master_preferences")
		}
		if slices.ContainsFunc(alts, func(a BookingAlternative) bool { return len(a.TimeWindows) > 0 }) && (d.After != "" || d.Time != "" || d.ClearTime) {
			return errors.New("conflicting_time_preferences")
		}
		if !alternativeDates(alts) && slices.ContainsFunc(alts, func(a BookingAlternative) bool { return len(a.DateRanges) > 0 }) {
			return errors.New("invalid_or_conflicting_date_fields")
		}
		hasScope := func(a BookingAlternative) bool {
			return len(a.BranchIDs)+len(a.PreferredBranchIDs)+len(a.ExcludedBranchIDs) > 0
		}
		if slices.ContainsFunc(alts, hasScope) && slices.ContainsFunc(alts, func(a BookingAlternative) bool { return !hasScope(a) }) {
			return errors.New("conflicting_branch_preferences")
		}
	}
	if err := activeSpecBundle.searchPolicy.validate(alts, branches); err != nil {
		return err
	}
	var ids []int64
	for _, a := range alts {
		if len(a.BranchIDs)+len(a.PreferredBranchIDs)+len(a.ExcludedBranchIDs) == 0 {
			continue
		}
		for _, b := range branches {
			if (len(a.BranchIDs) == 0 || slices.Contains(a.BranchIDs, b.ID)) && !slices.Contains(a.ExcludedBranchIDs, b.ID) && !slices.Contains(ids, b.ID) {
				ids = append(ids, b.ID)
			}
		}
	}
	if len(ids) > 0 {
		if d.BranchUnclear || d.UseLastVisit || d.AnyBranch {
			return errors.New("conflicting_branch_preferences")
		}
		if len(d.BranchIDs) > 0 && (len(ids) != len(d.BranchIDs) || slices.ContainsFunc(ids, func(id int64) bool { return !slices.Contains(d.BranchIDs, id) })) {
			return errors.New("conflicting_branch_preferences")
		}
		d.BranchIDs = ids
	}
	if !reflect.DeepEqual(old, alts) {
		state.clearOffer()
		if alternativeDates(alts) {
			state.Date, state.DateFrom, state.DateTo, state.Nearest = "", "", "", false
		}
		if len(d.Alternatives) > 0 && slices.ContainsFunc(alts, func(a BookingAlternative) bool { return len(a.TimeWindows) > 0 }) {
			state.After, state.PreferredTime, state.AfterExclusive = "", "", false
		}
		if slices.ContainsFunc(alts, alternativeMasters) {
			state.Master = BookingMaster{}
			state.RequestedMaster = ""
		}
	}
	state.Alternatives = alts
	return nil
}

// Resolve names against each branch's eligible staff. IDs are local to the
// branch. Never let a missing required name become an unrestricted search.
func resolvedSearchState(s botState, candidates []botFlexibleBranch) (botState, error) {
	if !slices.ContainsFunc(s.Alternatives, alternativeMasters) {
		return s, nil
	}
	var expanded []BookingAlternative
	for _, a := range s.Alternatives {
		if !alternativeMasters(a) {
			expanded = append(expanded, a)
			continue
		}
		seen := map[string]bool{}
		for _, c := range candidates {
			id := c.Branch.ID
			if len(a.BranchIDs) > 0 && !slices.Contains(a.BranchIDs, id) || slices.Contains(a.ExcludedBranchIDs, id) {
				continue
			}
			b := a
			b.BranchIDs = []int64{id}
			for _, group := range []struct {
				names []string
				ids   *[]int64
			}{{a.MasterNames, &b.MasterIDs}, {a.PreferredMasterNames, &b.PreferredMasterIDs}, {a.ExcludedMasterNames, &b.ExcludedMasterIDs}} {
				for _, name := range group.names {
					var match int64
					for _, m := range c.Masters {
						if serviceKey(name) == serviceKey(m.Name) || strings.HasPrefix(serviceKey(m.Name), serviceKey(name)+" ") {
							if match != 0 {
								return s, errSearchMaster
							}
							match = m.ID
						}
					}
					if match != 0 {
						seen[serviceKey(name)] = true
						*group.ids = append(*group.ids, match)
					}
				}
			}
			if len(a.MasterNames) > 0 && len(b.MasterIDs) == 0 {
				continue
			}
			for _, mid := range b.ExcludedMasterIDs {
				if slices.Contains(b.MasterIDs, mid) || slices.Contains(b.PreferredMasterIDs, mid) {
					return s, errSearchMaster
				}
			}
			expanded = append(expanded, b)
		}
		for _, names := range [][]string{a.MasterNames, a.PreferredMasterNames, a.ExcludedMasterNames} {
			for _, name := range names {
				if !seen[serviceKey(name)] {
					return s, errSearchMaster
				}
			}
		}
	}
	if len(expanded) == 0 {
		return s, errSearchMaster
	}
	s.Alternatives = expanded
	return s, nil
}
