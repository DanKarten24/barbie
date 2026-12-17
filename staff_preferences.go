package main

import (
	"slices"
	"strings"
	"time"
)

func (s botState) hasStaffPreference() bool {
	return len(s.Alternatives) == 0 && (s.MasterPreferred && s.RequestedMaster != "" || s.MasterLevel != "" && !s.LevelRequired)
}

// A directory tag can veto a conflicting classification, but cannot
// establish eligibility on its own.
func staffTitle(name string) (string, string) {
	name = strings.Join(strings.Fields(name), " ")
	m := activeSpecBundle.bookingContext.staffSuffix.FindStringSubmatchIndex(name)
	if m == nil || m[2] < 0 {
		return name, ""
	}
	return strings.TrimRight(name[:m[0]], " ·,–—-"), activeSpecBundle.language.LevelAliases[serviceKey(name[m[2]:m[3]])]
}

// An exact service binding can establish a tier when a generic specialty
// provides no level. Never override a contradictory or ambiguous staff title.
func serviceStaff(all []BookingMaster, service BookingService, level string, menu ...BookingService) []BookingMaster {
	p := activeSpecBundle.bookingContext
	if wrongServiceTier(service, level, menu) {
		return nil
	}
	if level != "" {
		all = slices.DeleteFunc(slices.Clone(all), func(m BookingMaster) bool {
			_, tag := staffTitle(m.Name)
			return tag != "" && tag != level
		})
	}
	staff := p.eligible(all, level)
	if level == "" || !*p.UseServiceLevel {
		return staff
	}
	if _, actual, ok := serviceTier(service, menu); ok && actual == level {
		for _, m := range all {
			if !slices.Contains(m.ServiceIDs, service.ID) {
				continue
			}
			known := activeSpecBundle.language.LevelAliases[serviceKey(m.Specialization)] != ""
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

func catalogTitle(name string) (string, string) {
	p := activeSpecBundle.bookingContext
	name = serviceKey(name)
	m := p.levelSuffix.FindStringSubmatchIndex(name)
	if m == nil || m[0] == 0 || m[2] < 0 {
		return name, p.CatalogBaseLevel
	}
	level := activeSpecBundle.language.LevelAliases[name[m[2]:m[3]]]
	return name[:m[0]], level
}

// Keep the procedure and every qualifier intact. Combined consultation IDs
// and branch-local booking IDs are resolved only inside the supplied menu.
func servicesAtLevel(menu []BookingService, ids []int64, level string) []int64 {
	if level == "" {
		return ids
	}
	var result []int64
	for _, id := range ids {
		i := slices.IndexFunc(menu, func(item BookingService) bool { return item.ID == id })
		if i < 0 {
			return nil
		}
		rule, actual, ok := serviceTier(menu[i], menu)
		if !ok {
			return nil
		}
		if actual != "" && actual != level {
			target := serviceKey(rule.target(level))
			id = 0
			for _, item := range menu {
				if target != "" && serviceKey(item.Name) == target {
					if id != 0 {
						return nil
					}
					id = item.ID
				}
			}
		}
		if id > 0 && !slices.Contains(result, id) {
			result = append(result, id)
		}
	}
	return result
}

func serviceTier(service BookingService, menu []BookingService) (baseServiceRule, string, bool) {
	var match baseServiceRule
	var tier string
	for _, rule := range activeSpecBundle.baseServices.Rules {
		if len(rule.ByGender) > 0 || len(rule.ByLevel) == 0 {
			continue
		}
		if level := rule.levelFor(service.Name); level != "" {
			if tier != "" {
				return baseServiceRule{}, "", false
			}
			match, tier = rule, level
		}
	}
	if tier != "" {
		return match, tier, true
	}
	// Only strip the configured terminal qualification. Everything else,
	// including hair length, technique and add-ons, must match exactly.
	base, actual := catalogTitle(service.Name)
	if actual == "" || base == "" {
		return baseServiceRule{}, "", false
	}
	levels := map[string]string{}
	marked := false
	for _, item := range menu {
		family, level := catalogTitle(item.Name)
		if family != base || level == "" {
			continue
		}
		marked = marked || level != activeSpecBundle.bookingContext.CatalogBaseLevel
		if levels[level] != "" {
			return baseServiceRule{}, "", false
		}
		levels[level] = item.Name
	}
	if !marked {
		return baseServiceRule{}, "", true
	}
	return baseServiceRule{ByLevel: levels}, actual, true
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
		rule, old, ok := serviceTier(service, in.Services)
		if !ok || old == "" || old == s.MasterLevel {
			break
		}
		i, known := activeSpecBundle.baseServices.lookup[serviceKey(s.RequestedService)]
		if known && activeSpecBundle.baseServices.Rules[i].ID != rule.ID {
			break
		}
		target := rule.target(s.MasterLevel)
		var id int64
		for _, option := range in.Services {
			if target != "" && serviceKey(option.Name) == serviceKey(target) {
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

func wrongServiceTier(service BookingService, level string, menu []BookingService) bool {
	if level == "" {
		return false
	}
	_, actual, ok := serviceTier(service, menu)
	return !ok || actual != "" && actual != level
}

// Cross service IDs only through an unambiguous by_level mapping in this branch.
func tierService(c botFlexibleBranch, from, to string) BookingService {
	rule, actual, ok := serviceTier(c.Service, c.Catalog)
	if !ok || actual != "" && actual != from && actual == to {
		return BookingService{}
	}
	if actual == "" || actual == to {
		return c.Service
	}
	target := rule.target(to)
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
	c.Masters = serviceStaff(c.Staff, c.Service, tier, c.Catalog...)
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

func singleTierOffer(s botState, candidate botFlexibleBranch, otherBranches bool) string {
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
	if bare, tag := staffTitle(name); tag == s.OfferTier {
		name = bare
	}
	name = strings.TrimSuffix(name, ".")
	current := candidate.Service
	if name == "" || requested == "" || current.PriceMin == nil || current.PriceMax == nil {
		return ""
	}
	price := catalogPriceText(current)
	cost := renderBotPrompt("tier_cost", "{price}", price)
	question := botPrompt("flexible_single_question")
	if otherBranches {
		question = renderBotPrompt("tier_other_branch", "{requested}", requested)
	}
	return renderBotPrompt("tier_single", "{branch}", bookingBranchAddress(candidate.Branch),
		"{day}", offerDay(slot.StartAt), "{requested}", requested, "{time}", slot.StartAt.Format("15:04"),
		"{service}", p.levelSuffix.ReplaceAllString(current.Name, ""), "{level}", level, "{master}", name, "{cost}", cost, "{question}", question)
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
				if other && s.RequestedMaster!="" {
					heading=renderBotPrompt("range_other_staff","{master}",s.RequestedMaster)
				}
				if tier != s.MasterLevel {
					if reply := singleTierOffer(*s, c, len(f.Input.Branches) > len(f.BranchIDs)); reply != "" {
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
