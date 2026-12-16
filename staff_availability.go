package main

import (
	"context"
	"slices"
	"time"
)

// Resolve only competing directory entries. A single match proceeds to the
// regular service and slot search, including its no-availability alternatives.
func filterStaffAvailability(ctx context.Context, catalog BookingCatalog, matches []staffBranchMatch, state botState) ([]staffBranchMatch, error) {
	if len(matches) < 2 || state.RequestedService == "" || state.Service.ID != 0 {
		return matches, nil
	}
	policy := activeSpecBundle.baseServices
	if i, ok := policy.lookup[serviceKey(state.RequestedService)]; ok {
		state.RequestedService = policy.recipientService(ctx, i, state)
	}
	if state.RequestedService == "" || len(matches) > activeSpecBundle.searchPolicy.MaxRequests {
		return matches, nil
	}

	var eligible, available []staffBranchMatch
	checkDate := validBookingRange(state.Date, state.Date, 0) && len(state.Alternatives) == 0
	for _, match := range matches {
		services, err := staffServices(ctx, catalog, match)
		if err != nil {
			return nil, err
		}
		in := botModelInput{State: state, Services: services}
		rule, id, configured := policy.resolve(in)
		if !configured {
			for _, service := range services {
				if serviceKey(service.Name) == serviceKey(state.RequestedService) {
					if id != 0 {
						return matches, nil // Duplicate catalog name.
					}
					id = service.ID
				}
			}
		} else if id == 0 {
			ids := rule.fallbackIDs(in)
			if len(ids) > 1 || slices.ContainsFunc(services, func(s BookingService) bool {
				return serviceKey(s.Name) == serviceKey(rule.target(state.MasterLevel, services))
			}) {
				return matches, nil // This service needs disambiguation.
			}
			if len(ids) == 1 {
				id = ids[0]
			}
		}
		if id == 0 {
			continue
		}
		eligible = append(eligible, match)
		if !checkDate {
			continue
		}
		q := BookingSlotQuery{BranchID: match.branch.ID, MasterID: match.master.ID, ServiceID: id, Date: state.Date}
		slots, err := catalog.SearchAvailableSlots(ctx, q)
		if err != nil {
			return nil, err
		}
		// The provider already excludes elapsed slots.
		slots, _ = botFilterSlots(slots, q.BranchID, id, q.MasterID, []BookingMaster{match.master}, q.Date, state.After, state.AfterExclusive, time.Time{})
		if slices.ContainsFunc(slots, func(s BookingSlot) bool {
			return state.PreferredTime == "" || s.StartAt.Format("15:04") == state.PreferredTime
		}) {
			available = append(available, match)
		}
	}
	if len(available) > 0 {
		return available, nil
	}
	if len(eligible) > 0 {
		return eligible, nil
	}
	// Unmapped wording may still match the specialty or the full service matcher.
	return filterStaffSpecialty(slices.Clone(matches), state.RequestedService), nil
}

func staffServices(ctx context.Context, catalog BookingCatalog, match staffBranchMatch) ([]BookingService, error) {
	if directory, ok := catalog.(interface {
		services(context.Context, int64, int64) ([]BookingService, error)
	}); ok {
		return directory.services(ctx, match.branch.CompanyID, match.master.ID)
	}
	services, err := catalog.GetServices(ctx, match.branch.ID)
	if err != nil {
		return nil, err
	}
	var result []BookingService
	for _, service := range services {
		if slices.Contains(match.master.ServiceIDs, service.ID) {
			result = append(result, service)
		}
	}
	return result, nil
}
