package main

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

type bookingSearchPolicy struct {
	SuggestNearby bool `yaml:"suggest_nearby_times"`
	NearbyConfirmationMinutes int `yaml:"nearby_confirmation_minutes"`
	MaxAlternatives int    `yaml:"max_alternatives"`
	MaxDateRanges   int    `yaml:"max_date_ranges"`
	MaxSearchDays   int    `yaml:"max_search_days"`
	MaxRequests     int    `yaml:"max_requests"`
	MaxTimeWindows  int    `yaml:"max_time_windows"`
	MaxMasterIDs    int    `yaml:"max_master_ids"`
	Strategy        string `yaml:"strategy"`
}

func (p bookingSearchPolicy) checkLimits() error {
	for _, limit := range []struct {
		key            string
		value, ceiling int
	}{
		{"nearby_confirmation_minutes", p.NearbyConfirmationMinutes, 24*60 - 1},
		{"max_alternatives", p.MaxAlternatives, 16},
		{"max_date_ranges", p.MaxDateRanges, 31},
		{"max_search_days", p.MaxSearchDays, 31},
		{"max_requests", p.MaxRequests, 100},
		{"max_time_windows", p.MaxTimeWindows, 32},
		{"max_master_ids", p.MaxMasterIDs, 32},
	} {
		if limit.value < 1 || limit.value > limit.ceiling {
			return fmt.Errorf("%s: spec.draft_only_search_policy.%s must be between 1 and %d", transitionSpecPath, limit.key, limit.ceiling)
		}
	}
	switch p.Strategy {
	case "balanced", "first_available", "best_match":
		return nil
	default:
		return fmt.Errorf("%s: invalid spec.draft_only_search_policy.strategy", transitionSpecPath)
	}
}

// Canonical sets make duplicate detection independent of list order without
// changing the order used by the search planner or the original user input.
type alternativeKey struct {
	preferences map[string]map[string]string
	branches, masters map[int64]string
	names             map[string]string
	dates, excluded   map[string]bool
	minutes           [24 * 60]bool
}

func searchPreferences[T comparable](required, preferred, excluded []T, valid func(T) bool) (map[T]string, bool) {
	result := make(map[T]string)
	for _, v := range required {
		if !valid(v) || result[v] != "" {
			return nil, false
		}
		result[v] = "required"
	}
	for _, v := range preferred {
		if !valid(v) || (len(required) > 0 && result[v] != "required") || (len(required) == 0 && result[v] != "") {
			return nil, false
		}
		result[v] += "preferred"
	}
	for _, v := range excluded {
		if !valid(v) || result[v] != "" {
			return nil, false
		}
		result[v] = "excluded"
	}
	return result, true
}

func canonicalNames(names []string) []string {
	values := make([]string, len(names))
	for i, name := range names {
		values[i] = strings.ToLower(strings.Join(strings.Fields(name), " "))
	}
	return values
}

func searchWindowMinutes(w BookingTimeWindow) (int, int, bool) {
	lo, hi := 0, 24*60-1
	if w.From == "" && w.To == "" || w.From == "" && w.FromExclusive || w.To == "" && w.ToExclusive {
		return 0, 0, false
	}
	for _, bound := range []struct {
		value  string
		target *int
	}{{w.From, &lo}, {w.To, &hi}} {
		if bound.value == "" {
			continue
		}
		t, err := time.Parse("15:04", bound.value)
		if err != nil || len(bound.value) != 5 {
			return 0, 0, false
		}
		*bound.target = t.Hour()*60 + t.Minute()
	}
	if w.FromExclusive {
		lo++
	}
	if w.ToExclusive {
		hi--
	}
	return lo, hi, lo <= hi
}

func (p bookingSearchPolicy) validate(alts []BookingAlternative, branches []BookingBranch) error {
	if len(alts) == 0 {
		return nil
	}
	invalidDates := errors.New("invalid_or_conflicting_date_fields")
	invalidBranch := errors.New("conflicting_branch_preferences")
	invalidMaster := errors.New("conflicting_master_preferences")
	invalidTime := errors.New("conflicting_time_preferences")
	if len(alts) > p.MaxAlternatives {
		return invalidDates
	}
	catalog := make(map[int64]bool)
	for _, b := range branches {
		if b.ID > 0 {
			catalog[b.ID] = true
		}
	}
	allDays := map[string]bool{}
	var seen []alternativeKey
	ranges, windows := 0, 0
	for _, a := range alts {
		key := alternativeKey{dates: map[string]bool{}, excluded: map[string]bool{}}
		var ok bool
		key.branches, ok = searchPreferences(a.BranchIDs, a.PreferredBranchIDs, a.ExcludedBranchIDs, func(id int64) bool { return catalog[id] })
		if !ok || len(a.ExcludedBranchIDs) > 0 && len(a.ExcludedBranchIDs) == len(catalog) {
			return invalidBranch
		}
		key.masters, ok = searchPreferences(a.MasterIDs, a.PreferredMasterIDs, a.ExcludedMasterIDs, func(id int64) bool { return id > 0 })
		if !ok {
			return invalidMaster
		}
		key.names, ok = searchPreferences(canonicalNames(a.MasterNames), canonicalNames(a.PreferredMasterNames), canonicalNames(a.ExcludedMasterNames), func(name string) bool { return name != "" && utf8.RuneCountInString(name) <= 100 })
		if !ok || len(key.names)+len(key.masters) > p.MaxMasterIDs {
			return invalidMaster
		}
		ranges += len(a.DateRanges)
		windows += len(a.TimeWindows)
		if ranges > p.MaxDateRanges || len(a.ExcludedDates) > p.MaxSearchDays {
			return invalidDates
		}
		if windows > p.MaxTimeWindows {
			return invalidTime
		}
		key.preferences, ok = validatePreferences(a.Preferences,p)
		if !ok { return invalidTime }
		if len(key.preferences)+len(key.branches)+len(key.masters)+len(key.names)+len(a.DateRanges)+len(a.ExcludedDates)+len(a.TimeWindows) == 0 {
			return invalidDates
		}
		for _, r := range a.DateRanges {
			if !validBookingRange(r.From, r.To, p.MaxSearchDays-1) {
				return invalidDates
			}
			start, _ := time.Parse(time.DateOnly, r.From)
			for day := start; ; day = day.AddDate(0, 0, 1) {
				date := day.Format(time.DateOnly)
				if key.dates[date] {
					return invalidDates
				}
				key.dates[date] = true
				allDays[date] = true
				if len(allDays) > p.MaxSearchDays {
					return invalidDates
				}
				if date == r.To {
					break
				}
			}
		}
		for _, date := range a.ExcludedDates {
			if !validBookingRange(date, date, 0) || key.excluded[date] || len(a.DateRanges) > 0 && !key.dates[date] {
				return invalidDates
			}
			key.excluded[date] = true
			delete(key.dates, date)
		}
		if len(a.DateRanges) > 0 {
			if len(key.dates) == 0 {
				return invalidDates
			}
			// For explicit ranges only the remaining permitted days matter.
			key.excluded = nil
		}
		for _, w := range a.TimeWindows {
			from, to, ok := searchWindowMinutes(w)
			if !ok {
				return invalidTime
			}
			// Match alternativeTime: any window in this option can admit a minute.
			for m := from; m <= to; m++ {
				key.minutes[m] = true
			}
		}
		for _, previous := range seen {
			if reflect.DeepEqual(key, previous) {
				return invalidDates
			}
		}
		seen = append(seen, key)
	}
	return nil
}
