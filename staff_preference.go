package main

import (
	"context"
	"maps"
	"slices"
	"time"
)

// Keep the suggestion local to this turn. Never reuse historical service IDs,
// prices, dates or availability, even in the same branch.
type staffPreference struct {
	branchID int64
	services []BookingService
}

func (p staffPreference) service(wording string) string {
	policy := activeSpecBundle.baseServices
	i, ok := policy.lookup[serviceKey(wording)]
	if !ok {
		return ""
	}
	var result string
	for key, phrase := range policy.Rules[i].ByGender {
		if key == "default" {
			continue
		}
		rule := policy.Rules[policy.lookup[serviceKey(phrase)]]
		for _, service := range p.services {
			name := serviceKey(service.Name)
			if name == "" || name != serviceKey(rule.CatalogName) && !slices.ContainsFunc(slices.Collect(maps.Values(rule.ByLevel)), func(s string) bool { return serviceKey(s) == name }) {
				continue
			}
			if result != "" && result != phrase {
				return ""
			}
			result = phrase
		}
	}
	return result
}

func staffHistoryPreference(ctx context.Context, catalog BookingCatalog, matches []staffBranchMatch, name string, now time.Time, event func(string, string, string, time.Time) *botEvent) staffPreference {
	if len(matches) == 0 || !*activeSpecBundle.dialogPolicy.StaffHistory {
		return staffPreference{}
	}
	records, readable := catalog.(Booking)
	if readable && *activeSpecBundle.dialogPolicy.VisitBranch {
		phone, source := resolveBotPhone(ctx, false)
		if source == "conflict" {
			return staffPreference{}
		}
		if phone != "" {
			start := time.Now()
			visit, err := lastStaffVisit(ctx, records, matches, phone, now)
			if err != nil {
				event("visit-history-read", "error", "appointment_lookup_failed", start)
			} else if visit.BranchID != 0 {
				event("visit-history-read", "ok", "last_staff_visit", start)
				return staffPreference{visit.BranchID, visit.Services}
			}
		}
	}
	var branches []BookingBranch
	for _, m := range matches {
		if !slices.ContainsFunc(branches, func(b BookingBranch) bool { return b.ID == m.branch.ID }) {
			branches = append(branches, m.branch)
		}
	}
	start := time.Now()
	previous, err := priorConfirmation(ctx, branches, name)
	if err != nil {
		event("confirmation-history", "error", "confirmation_history_unavailable", start)
	} else if previous.BranchID != 0 && previous.At.Before(now) {
		event("confirmation-history", "ok", "previous_staff_confirmation", start)
		return staffPreference{previous.BranchID, []BookingService{{Name: previous.Service}}}
	}
	return staffPreference{}
}
