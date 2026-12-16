package main

import (
	"slices"
	"strings"
	"time"
)

func (s botState) hasStaffPreference() bool {
	return len(s.Alternatives) == 0 && (s.MasterPreferred && s.RequestedMaster != "" || s.MasterLevel != "" && !s.LevelRequired)
}

// An exact service binding can establish a tier when a generic specialty
// provides no level. Never override a contradictory or ambiguous staff title.
func serviceStaff(all []BookingMaster, service BookingService, level string) []BookingMaster {
	p := activeSpecBundle.bookingContext
	staff := p.eligible(all, level)
	if level == "" || !*p.UseServiceLevel {
		return staff
	}
	mapped := false
	for _, rule := range activeSpecBundle.baseServices.Rules {
		if len(rule.ByGender) > 0 {
			continue
		}
		for code, name := range rule.ByLevel {
			if serviceKey(name) == serviceKey(service.Name) {
				if code != level || mapped {
					return staff
				}
				mapped = true
			}
		}
	}
	if mapped {
		for _, m := range all {
			if !slices.Contains(m.ServiceIDs, service.ID) {
				continue
			}
			known := false
			for _, pattern := range p.patterns {
				known = known || pattern.MatchString(strings.TrimSpace(m.Specialization))
			}
			if !known {
				staff = append(staff, m)
			}
		}
	}
	return staff
}

func serviceTier(service BookingService) (baseServiceRule, string, bool) {
	var match baseServiceRule
	var tier string
	for _, rule := range activeSpecBundle.baseServices.Rules {
		if len(rule.ByGender) > 0 || len(rule.ByLevel) == 0 {
			continue
		}
		for level, name := range rule.ByLevel {
			if serviceKey(name) != serviceKey(service.Name) {
				continue
			}
			if tier != "" {
				return baseServiceRule{}, "", false
			}
			match, tier = rule, level
		}
	}
	return match, tier, true
}

// A saved variant identifies the service family, not the new qualification.
func savedTierChange(in botModelInput) (botDecision, bool) {
	s := in.State
	if s.MasterLevel == "" || s.Service.ID == 0 || s.Intent != "intent_booking_create" {
		return botDecision{}, false
	}
	for _, service := range in.Services {
		if service.ID != s.Service.ID {
			continue
		}
		rule, old, ok := serviceTier(service)
		if !ok || old == "" || old == s.MasterLevel {
			break
		}
		i, known := activeSpecBundle.baseServices.lookup[serviceKey(s.RequestedService)]
		if known && activeSpecBundle.baseServices.Rules[i].ID != rule.ID {
			break
		}
		var id int64
		for _, option := range in.Services {
			if target := rule.ByLevel[s.MasterLevel]; target != "" && serviceKey(option.Name) == serviceKey(target) {
				if id != 0 || option.ID <= 0 {
					return botDecision{ServiceAmbiguous: true}, true
				}
				id = option.ID
			}
		}
		// With no match keep the family reference for explicitly labelled alternatives.
		return botDecision{ServiceID: id}, true
	}
	return botDecision{}, false
}

func wrongServiceTier(service BookingService, level string) bool {
	if level == "" {
		return false
	}
	_, actual, ok := serviceTier(service)
	return ok && actual != "" && actual != level
}

// Cross service IDs only through an unambiguous by_level mapping in this branch.
func tierService(c botFlexibleBranch, from, to string) BookingService {
	rule, actual, ok := serviceTier(c.Service)
	if !ok || actual != "" && actual != from && actual == to {
		return BookingService{}
	}
	if actual == "" || actual == to {
		return c.Service
	}
	target := rule.ByLevel[to]
	if target == "" {
		return BookingService{}
	}
	var match BookingService
	for _, service := range c.Catalog {
		if serviceKey(service.Name) == serviceKey(target) {
			if match.ID != 0 {
				return BookingService{}
			}
			match = service
		}
	}
	return match
}

func (f botFlexibleInput) staffVariant(c botFlexibleBranch, s botState, tier string, other bool) (botFlexibleBranch, bool) {
	service := tierService(c, s.MasterLevel, tier)
	if service.ID == 0 || s.LevelRequired && tier != s.MasterLevel || other && !s.MasterPreferred {
		c.Masters = nil
		return c, true
	}
	if service.ID != c.Service.ID {
		started := time.Now()
		staff, err := f.Booking.GetMasters(f.Context, c.Branch.ID, service.ID)
		if err != nil {
			f.Event("master-directory-read", "error", "masters_unavailable", started)
			f.Fail("masters_unavailable")
			return c, false
		}
		f.Event("master-directory-read", "ok", "service_binding", started)
		c.Service, c.Staff = service, staff
	}
	c.Master = BookingMaster{}
	c.Masters = serviceStaff(c.Staff, c.Service, tier)
	if name := s.RequestedMaster; name != "" {
		if other {
			c.Masters = slices.DeleteFunc(slices.Clone(c.Masters), func(m BookingMaster) bool {
				return staffNameMatches(name, m.Name)
			})
		} else {
			c.Master = uniqueMemoryMaster(memoryFact{Value: name}, c.Branch.ID, c.Masters)
			if c.Master.ID == 0 {
				c.Masters = nil
			}
		}
	}
	traceMasters(f.Context, c.Branch.ID, service.ID, tier, c.Staff, c.Masters)
	return c, true
}

func singleTierOffer(s botState, base, candidate botFlexibleBranch, otherBranches bool) string {
	if len(s.Options) != 1 || s.Date == "" || s.RequestedMaster != "" || s.OfferTier == "" || s.OfferTier == s.MasterLevel {
		return ""
	}
	slot := s.Options[0]
	p := activeSpecBundle.bookingContext
	level, requested := p.TierNames[s.OfferTier], p.TierGenitive[s.MasterLevel]
	var name string
	for _, m := range candidate.Masters {
		if m.ID == slot.MasterID {
			name = strings.TrimSpace(m.Name)
			break
		}
	}
	if i := strings.LastIndex(name, " "); i > 0 && strings.EqualFold(name[i+1:], level) {
		name = strings.TrimSpace(name[:i])
	}
	current, original := candidate.Service, base.Service
	if name == "" || requested == "" || current.PriceMin == nil || current.PriceMax == nil {
		return ""
	}
	price := catalogPriceText(current)
	cost := renderBotPrompt("tier_cost", "{price}", price)
	if original.ID != current.ID && !wrongServiceTier(original, s.MasterLevel) &&
		original.PriceMin != nil && original.PriceMax != nil && *original.PriceMin == *original.PriceMax &&
		*current.PriceMin == *current.PriceMax && *current.PriceMin != *original.PriceMin {
		cost = renderBotPrompt("tier_compare", "{price}", price, "{original}", catalogPriceText(original))
	}
	question := botPrompt("flexible_single_question")
	if otherBranches {
		question = renderBotPrompt("tier_other_branch", "{requested}", requested)
	}
	return renderBotPrompt("tier_single", "{branch}", bookingBranchAddress(candidate.Branch),
		"{day}", offerDay(slot.StartAt), "{requested}", requested, "{time}", slot.StartAt.Format("15:04"),
		"{level}", level, "{master}", name, "{cost}", cost, "{question}", question)
}

func (f botFlexibleInput) offerStaffAlternative(turn *botTurn, draft *botDraftInput, scope []botFlexibleBranch) bool {
	s := &turn.State
	p := activeSpecBundle.bookingContext
	checked := false
	tiers := []string{s.MasterLevel}
	if s.MasterLevel != "" && !s.LevelRequired {
		for _, tier := range p.TierOrder {
			if tier != s.MasterLevel {
				tiers = append(tiers, tier)
			}
		}
	}
	// Keep nearby suggestions for the original request separate.
	f.nearby = &nearbySearch{times: requestedClocks(*s)}
	for _, tier := range tiers {
		for _, other := range []bool{false, true} {
			if other && !s.MasterPreferred || !other && tier == s.MasterLevel {
				continue
			}
			for _, base := range scope {
				c, ok := f.staffVariant(base, *s, tier, other)
				if !ok {
					return true
				}
				if len(c.Masters) == 0 {
					continue
				}
				checked = true
				slots, err := f.search(c, *s)
				if err != nil {
					s.clearOffer()
					f.Fail("slot_query_failed")
					return true
				}
				if len(slots) == 0 {
					continue
				}
				s.clearOffer()
				s.Options = selectFlexibleOfferSlots(slots, botSlotOfferLimit(), activeSpecBundle.flexibleRanking)
				s.OfferID, s.OfferAt = f.Trace, f.Now
				s.OfferTier, s.OfferOtherStaff = tier, other
				s.Step, s.Pending, draft.Action = "slot", []string{"slot"}, "offer_slots"
				heading := botPrompt("staff_alternative")
				if tier != s.MasterLevel {
					if reply := singleTierOffer(*s, base, c, len(f.Input.Branches) > len(f.BranchIDs)); reply != "" {
						turn.Reply = reply
						return true
					}
					requested := p.TierGenitive[s.MasterLevel]
					heading = renderBotPrompt("tier_alternative", "{requested}", requested)
					if s.Date != "" && s.AfterExclusive && s.After != "" {
						heading = renderBotPrompt("tier_after", "{day}", offerDay(s.Options[0].StartAt), "{after}", s.After, "{requested}", requested)
					}
				}
				if tier != "" {
					heading += "\n" + renderBotPrompt("tier_price", "{level}", p.TierNames[tier], "{price}", catalogPriceText(c.Service))
				}
				turn.Reply = heading + "\n" + f.optionsText(botPrompt("flexible_offer_heading"), s.Options, []botFlexibleBranch{c})
				return true
			}
		}
	}
	if !checked && !slices.ContainsFunc(scope, func(c botFlexibleBranch) bool {
		return len(c.Masters) > 0 && (s.RequestedMaster == "" || c.Master.ID != 0)
	}) {
		s.clearOffer()
		s.Step, s.Pending, draft.Action = "branch", []string{"branch"}, "ask_branch"
		turn.Reply = botPrompt("tier_unresolved")
		return true
	}
	return false
}
