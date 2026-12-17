package main

import (
	"slices"
	"strings"
	"time"
)

// Only the identity of a suggestion survives the turn. Re-read prices and
// availability before every offer, including after a schedule correction.
type serviceProposal struct {
	BranchID, ServiceID int64
	Name                string
}

type proposalKey struct{ branch, service int64 }
type proposalMenu map[proposalKey]BookingService

func (r baseServiceRule) broad(wording string) bool {
	return slices.Contains(r.BroadPhrases, serviceKey(wording))
}

func (s *botState) rememberProposal(in botModelInput, id int64, menu proposalMenu) {
	for _, service := range in.Services {
		if id <= 0 || service.ID != id {
			continue
		}
		branch := in.State.Branch.ID
		menu[proposalKey{branch, id}] = service
		kept := slices.DeleteFunc(slices.Clone(s.ProposedServices), func(p serviceProposal) bool {
			return p.BranchID == branch
		})
		s.ProposedServices = append(kept, serviceProposal{branch, id, service.Name})
		return
	}
}

func (s *botState) proposalChoice(d *botDecision) {
	if len(s.ProposedServices) == 0 {
		return
	}
	key := serviceKey(d.RequestedService)
	if !d.ChangeService && key != "" && key != serviceKey(s.RequestedService) {
		if slices.ContainsFunc(s.ProposedServices, func(p serviceProposal) bool { return serviceKey(p.Name) == key }) {
			s.ProposedServices = nil
			return
		}
		d.ChangeService = true
	}
	if d.ChangeService {
		s.ProposedServices = nil
		d.Confirm = false
	}
}

func proposalCost(service BookingService) string {
	price := catalogPriceText(service)
	if service.PriceMin == nil || service.PriceMax == nil {
		return price
	}
	return renderBotPrompt("proposal_cost", "{price}", price)
}

func offerMasterName(service BookingService, staff []BookingMaster, id int64) string {
	for _, m := range staff {
		if id > 0 && m.ID == id {
			name, _ := masterChoiceLabel(botFlexibleBranch{Service: service}, m, m.Name)
			return name
		}
	}
	return ""
}

// Never group times belonging to different specialists.
func (menu proposalMenu) reply(s *botState, branches []BookingBranch, staff map[proposalKey][]BookingMaster) string {
	if len(menu) == 0 || len(s.Options) == 0 || s.OfferTier != "" || s.OfferOtherStaff {
		return ""
	}
	type group struct {
		key proposalKey
		master int64
		day time.Time
		times []string
	}
	var groups []group
	for _, slot := range s.Options {
		key := proposalKey{slot.BranchID, slot.ServiceID}
		if _, ok := menu[key]; !ok {
			return ""
		}
		i := slices.IndexFunc(groups, func(g group) bool {
			return g.key == key && g.master == slot.MasterID && g.day.Format(time.DateOnly) == slot.StartAt.Format(time.DateOnly)
		})
		if i < 0 {
			i = len(groups)
			groups = append(groups, group{key: key, day: slot.StartAt, master:slot.MasterID})
		}
		clock := slot.StartAt.Format("15:04")
		if !slices.Contains(groups[i].times, clock) {
			groups[i].times = append(groups[i].times, clock)
		}
	}
	policy := activeSpecBundle.baseServices
	question := botPrompt("proposal_question")
	if i, ok := policy.lookup[serviceKey(s.RequestedService)]; ok && policy.Rules[i].ProposalQuestion != "" && s.RequestedMaster == "" && s.ProfileSuggestion == nil {
		question = policy.Rules[i].ProposalQuestion
	}
	var lines []string
	var shown []serviceProposal
	for _, g := range groups {
		i := slices.IndexFunc(branches, func(b BookingBranch) bool { return b.ID == g.key.branch })
		if i < 0 {
			return ""
		}
		service := menu[g.key]
		offer := serviceProposal{g.key.branch, service.ID, service.Name}
		if !slices.Contains(shown, offer) {
			shown = append(shown, offer)
		}
		if service.Name != shown[0].Name {
			question = botPrompt("proposal_multiple")
		}
		times := g.times[0]
		if n := len(g.times); n > 1 {
			times = renderBotPrompt("proposal_times", "{first}", strings.Join(g.times[:n-1], ", "), "{last}", g.times[n-1])
		}
		template, label := "proposal_named", service.Name
		if short := policy.ProposalLabels[service.Name]; short != "" {
			template, label = "proposal_line", short
		}
		if name := offerMasterName(service, staff[g.key], g.master); name != "" {
			label=renderBotPrompt("range_master","{scope}",label,"{master}",name)
		}
		lines = append(lines, renderBotPrompt(template, "{day}", offerDay(g.day), "{branch}", bookingBranchAddress(branches[i]),
			"{times}", times, "{service}", label, "{cost}", proposalCost(service)))
	}
	s.ProposedServices = shown
	return strings.Join(lines, "\n") + " " + question
}
