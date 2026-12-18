package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Only a proposal, never a permanent service binding or a confirmed appointment.
type profileSuggestion struct {
	BranchID int64
	Address, Request string
	Services []serviceProposal
	Awaiting, GuessedBranch bool
	DatedServiceVisits int `json:",omitempty"`
}

func (s *profileSuggestion) canSearchDate(d botDecision) bool {
	return s != nil && s.Awaiting && d.Date != "" && !d.DateNeedsClarification &&
		s.DatedServiceVisits >= int(activeSpecBundle.profile.DatedServiceMinVisits)
}

type profileReport struct {
	Source, Address, Services, Decision string
	Prediction profilePrediction
	Profile clientProfile
}

type profileServicesKey struct{}
type profileScope struct {
	branch, primary int64
	ids []int64
}

func withProfileServices(ctx context.Context, branchID, primaryID int64, ids []int64) context.Context {
	return context.WithValue(ctx, profileServicesKey{}, profileScope{branchID, primaryID, slices.Clone(ids)})
}

func profileServiceIDs(ctx context.Context, branchID, primaryID int64) []int64 {
	scope, ok := ctx.Value(profileServicesKey{}).(profileScope)
	if !ok || scope.branch != branchID || scope.primary != primaryID || len(scope.ids) < 2 {
		return nil
	}
	return slices.Clone(scope.ids)
}

func (s profileSuggestion) ids() []int64 {
	var ids []int64
	for _, item := range s.Services {
		ids = append(ids, item.ServiceID)
	}
	return ids
}

func (s profileSuggestion) title() string {
	var parts []string
	for _, item := range s.Services {
		parts = append(parts, item.Name)
	}
	return strings.Join(parts, " + ")
}

// The first ID is a local key for the existing slot pipeline. All API checks
// use the complete list. Never publish the fee for just the first part.
func (s profileSuggestion) current(menu []BookingService) (BookingService, bool) {
	var service BookingService
	var lo, hi float64
	priced := true
	seen := map[int64]bool{}
	for _, part := range s.Services {
		i := slices.IndexFunc(menu, func(item BookingService) bool {
			return item.ID == part.ServiceID && item.Name == part.Name
		})
		if i < 0 || part.BranchID != s.BranchID || part.ServiceID <= 0 || seen[part.ServiceID] {
			return BookingService{}, false
		}
		seen[part.ServiceID] = true
		item := menu[i]
		if len(s.Services) == 1 {
			return item, true
		}
		if service.ID == 0 {
			service.ID = item.ID
		}
		service.DurationSeconds += item.DurationSeconds
		if item.PriceMin == nil || item.PriceMax == nil {
			priced = false
		} else {
			lo += *item.PriceMin
			hi += *item.PriceMax
		}
	}
	service.Name = s.title()
	if priced {
		service.PriceMin, service.PriceMax = &lo, &hi
	}
	return service, service.ID != 0
}

func (s *profileSuggestion) menu(branch int64, menu []BookingService) []BookingService {
	if s == nil || s.Awaiting || s.BranchID != branch || len(s.Services) < 2 {
		return menu
	}
	combined, ok := s.current(menu)
	if !ok {
		return nil
	}
	out := slices.Clone(menu)
	for i := range out {
		if out[i].ID == combined.ID {
			out[i] = combined
		}
	}
	return out
}

func profileTimeOnly(alts []BookingAlternative) bool {
	return !slices.ContainsFunc(alts, func(a BookingAlternative) bool {
		return len(a.BranchIDs)+len(a.PreferredBranchIDs)+len(a.ExcludedBranchIDs) != 0 || alternativeMasters(a) || hasChoices(alts,"service") || hasChoices(alts,"level") || hasChoices(alts,"price")
	})
}

func (s profileSuggestion) compatible(d botDecision, request string) bool {
	if d.ChangeService || d.Alternative || d.BranchUnclear || d.AnyBranch || d.NewBooking || d.UseLastVisit ||
		d.BranchID != 0 && d.BranchID != s.BranchID || len(d.BranchIDs) > 1 ||
		len(d.BranchIDs) == 1 && d.BranchIDs[0] != s.BranchID || !profileTimeOnly(d.Alternatives) {
		return false
	}
	normalize := func(text string) string {
		return strings.Join(activeSpecBundle.profile.split.Split(serviceKey(text),-1), " + ")
	}
	return request == "" || normalize(request) == normalize(s.Request) || normalize(request) == normalize(s.title())
}

func profileRequest(d botDecision, state botState) (string, bool) {
	if len(d.Participants) == 1 && d.Participants[0].Match == "all" && !d.Participants[0].Simultaneous {
		return strings.Join(d.Participants[0].Services, " + "), true
	}
	if len(d.Participants) != 0 || len(state.Participants) != 0 {
		return "", false
	}
	if d.RequestedService != "" {
		return d.RequestedService, true
	}
	return state.RequestedService, true
}

func makeProfileSuggestion(p clientProfile, branches []BookingBranch, menus map[int64][]BookingService, request, level string, fixed int64) (*profileSuggestion, *profileReport) {
	pred := p.predict(request, menus, level)
	report := &profileReport{Profile:p, Prediction:pred, Decision:"Обычный подбор"}
	i := slices.IndexFunc(branches, func(b BookingBranch) bool { return b.ID == pred.BranchID })
	if i < 0 || pred.BranchConfidence == "low" || fixed != 0 && pred.BranchID != fixed {
		return nil, report
	}
	s := &profileSuggestion{BranchID:pred.BranchID, Address:bookingBranchAddress(branches[i]), Request:request, GuessedBranch:fixed==0}
	report.Address = s.Address
	s.Awaiting = s.GuessedBranch && pred.BranchConfidence == "medium"
	menu := menus[s.BranchID]
	if pred.ServiceConfidence != "low" {
		for _, id := range pred.ServiceIDs {
			j := slices.IndexFunc(menu, func(item BookingService) bool { return item.ID == id })
			if j < 0 {
				return nil, report
			}
			s.Services = append(s.Services, serviceProposal{s.BranchID,id,menu[j].Name})
		}
		if len(s.Services) > 0 {
			report.Services = s.title()
			s.Awaiting = s.Awaiting || pred.ServiceConfidence == "medium" && serviceKey(s.title()) != serviceKey(request)
			if pred.BranchConfidence == "high" && pred.ServiceConfidence == "medium" && pred.Basis == "service" {
				s.DatedServiceVisits = pred.ServiceVisits
			}
		}
	}
	if s.Address == "" || !s.GuessedBranch && len(s.Services) == 0 {
		return nil, report
	}
	if s.Awaiting {
		report.Decision = "Уточнить предложенный вариант"
	} else {
		report.Decision = "Проверить доступность"
	}
	return s, report
}

// Scope ranking to the client's requested branch, but keep the cached profile
// complete across branches. A named specialist restricts eligible service IDs.
func findProfileSuggestion(ctx context.Context, booking BookingCatalog, reader clientProfileReader, branches []BookingBranch, phone, request, level, master string, fixed int64, now time.Time) (*profileSuggestion, *profileReport, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.profile.TimeoutSeconds)*time.Second)
	defer cancel()
	visits, source, err := reader.loadClientVisits(ctx,branches,phone,now)
	if err != nil || source == "" {
		return nil,nil,err
	}
	p := buildClientProfile(visits,now)
	menus := map[int64][]BookingService{}
	for _, branch := range branches {
		if fixed != 0 && branch.ID != fixed || !slices.ContainsFunc(p.Branches, func(b profileStat) bool { return b.BranchID == branch.ID }) {
			continue
		}
		menu, err := booking.GetServices(ctx,branch.ID)
		if err != nil {
			return nil,nil,err
		}
		input := botModelInput{Services:menu}
		input.State.Branch, input.State.RequestedMaster, input.State.RequestedService = branch, master, request
		filtered, err := filterMasterMenu(ctx,booking,input)
		if err != nil { return nil,nil,err }
		menus[branch.ID] = filtered.Services
	}
	s, report := makeProfileSuggestion(p,branches,menus,request,level,fixed)
	report.Source = source
	return s, report, nil
}
