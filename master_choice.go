package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Rejected timing output must never supply a date, clock or staff ID. Only
// search the scope already validated before that extraction.
func recoverMasterChoice(ctx context.Context, catalog BookingCatalog, turn *botTurn, draft *botDraftInput, c botFlexibleBranch, event func(string, string, string, time.Time) *botEvent, fail func(string)) {
	s := &turn.State
	if draft.Action != "ask_master" || ctx.Err() != nil || len(s.Alternatives) != 0 || s.DateFrom != "" || s.DateTo != "" || s.Nearest || s.RequestedMaster != "" {
		return
	}
	var slots []BookingSlot
	if s.Date != "" {
		start := time.Now()
		raw, err := catalog.SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: c.Branch.ID, ServiceID: c.Service.ID, Date: s.Date})
		if err != nil {
			event("slot-search", "error", "slot_query_failed", start)
			fail("slot_query_failed")
			return
		}
		filtered, rejected := botFilterSlots(raw, c.Branch.ID, c.Service.ID, 0, c.Masters, s.Date, s.After, s.AfterExclusive, c.Today)
		event("slot-search", "ok", "branch_service_master_date_verified", start)
		traceSlots(ctx, c.Branch.ID, c.Service.ID, 0, s.Date, *s, raw, filtered, rejected)
		slots = filtered
	}
	if !offerMasterChoice(turn, draft, c, slots, turn.TraceID, turn.CreatedAt) && s.Date != "" {
		draft.Action = "no_slots"
		turn.Reply = botPrompt("master_choice_unavailable")
	}
}

// Use the same qualification checks as slot search. A title in a display
// name is only used to avoid repeating an already verified qualification.
func masterChoiceLabel(c botFlexibleBranch, m BookingMaster, name string) (string, bool) {
	p := activeSpecBundle.bookingContext
	for _, code := range p.TierOrder {
		if len(serviceStaff([]BookingMaster{m}, c.Service, code, c.Catalog...)) == 0 {
			continue
		}
		words := strings.Fields(name)
		for i := 1; i < len(words); i++ {
			suffix := strings.Trim(strings.Join(words[i:], " "), " ()·,–—-")
			if activeSpecBundle.language.LevelAliases[serviceKey(suffix)] == code {
				name = strings.TrimRight(strings.Join(words[:i], " "), " ·,–—-")
				break
			}
		}
		return renderBotPrompt("master_choice_level", "{master}", name, "{level}", p.TierNames[code]), true
	}
	return name, false
}

// GetMasters is scoped to the current branch and service. A dated list must
// also be backed by fresh slots, even when the caller supplied an empty list.
func masterChoice(c botFlexibleBranch, date, clock string, slots []BookingSlot) (string, []BookingSlot) {
	if c.Branch.ID <= 0 || c.Service.ID <= 0 || date == "" && clock != "" {
		return "", nil
	}
	var lines []string
	var verified []BookingSlot
	seen := map[int64]bool{}
	allLabelled := true
	for _, m := range c.Masters {
		name := strings.Join(strings.Fields(m.Name), " ")
		if m.ID <= 0 || seen[m.ID] || name == "" || c.Master.ID != 0 && c.Master.ID != m.ID ||
			len(m.ServiceIDs) > 0 && !slices.Contains(m.ServiceIDs, c.Service.ID) {
			continue
		}
		if date != "" {
			i := slices.IndexFunc(slots, func(slot BookingSlot) bool {
				return slot.BranchID == c.Branch.ID && slot.ServiceID == c.Service.ID && slot.MasterID == m.ID &&
					slot.StartAt.After(c.Today) && slot.StartAt.Format(time.DateOnly) == date &&
					(clock == "" || slot.StartAt.Format("15:04") == clock) && slot.EndAt.After(slot.StartAt)
			})
			if i < 0 {
				continue
			}
			verified = append(verified, slots[i])
		}
		seen[m.ID] = true
		name, labelled := masterChoiceLabel(c, m, name)
		allLabelled = allLabelled && labelled
		service := c.Service
		if quote := m.serviceQuote; quote != nil && quote.ID == service.ID && quote.PriceMin != nil && quote.PriceMax != nil {
			service = *quote
		}
		line := renderBotPrompt("master_choice_name", "{master}", name)
		if service.PriceMin != nil && service.PriceMax != nil {
			line = renderBotPrompt("master_choice_price", "{master}", name, "{price}", catalogPriceText(service))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", nil
	}
	key, day := "master_choice_catalog", ""
	if date != "" {
		key, day = "master_choice_day", offerDay(verified[0].StartAt)
		if clock != "" {
			key = "master_choice_at"
		}
	}
	title := c.Service.Name
	if allLabelled {
		title = activeSpecBundle.bookingContext.levelSuffix.ReplaceAllString(title, "")
	}
	header := renderBotPrompt(key, "{branch}", bookingBranchAddress(c.Branch), "{day}", day, "{time}", clock, "{service}", title)
	question := botPrompt("master_choice_question")
	if len(lines) == 1 {
		question = botPrompt("master_choice_single")
	}
	return header + "\n" + strings.Join(lines, "\n") + "\n" + question, verified
}

func offerMasterChoice(turn *botTurn, draft *botDraftInput, c botFlexibleBranch, slots []BookingSlot, trace string, now time.Time) bool {
	s := &turn.State
	reply, verified := masterChoice(c, s.Date, s.PreferredTime, slots)
	if reply == "" {
		return false
	}
	s.clearOffer()
	s.Branch, s.Service, s.Master = c.Branch, c.Service, BookingMaster{}
	s.BranchChoices, s.FlexibleBooking = nil, nil
	if s.PreferredTime != "" && len(verified) > 0 {
		s.Options, s.OfferID, s.OfferAt = verified, trace, now
	}
	s.Step, s.Pending, draft.Action = "master", []string{"master"}, "ask_master"
	turn.Reply = reply
	return true
}
