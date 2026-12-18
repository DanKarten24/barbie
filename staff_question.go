package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

func bookingQuestionBranch(branches []BookingBranch, id int64, d botDecision) BookingBranch {
	if d.AnyBranch || d.BranchUnclear || len(d.BranchIDs) > 1 || len(d.Alternatives) != 0 {
		return BookingBranch{}
	}
	for _, branch := range branches {
		if branch.ID == id {
			return branch
		}
	}
	return BookingBranch{}
}

func restoreCombinedServices(d *botDecision, previous botState) {
	if len(d.Participants) != 0 || len(d.Alternatives) != 0 || d.UseLastVisit || d.Confirm {
		return
	}
	text := d.RequestedService
	if text == "" && !d.ChangeService && previous.Service.ID == 0 {
		if !d.NewBooking && len(previous.Participants) == 1 && previous.Participants[0].Match == "all" &&
			len(previous.Participants[0].Services) > 1 && validateParticipants(previous.Participants) == nil {
			d.Participants = previous.Participants
			return
		}
		text = previous.RequestedService
	}
	parts := botPattern("combined_services").FindStringSubmatch(text)
	if len(parts) == 3 && !strings.EqualFold(parts[1], parts[2]) {
		group := []BookingParticipant{{Services: parts[1:], Match: "all"}}
		if validateParticipants(group) == nil {
			d.Participants = group
		}
	}
}

type staffQuery struct{ kind, name string }

func staffRequests(message string) ([]staffQuery, string) {
	var queries []staffQuery
	p := activeSpecBundle.replies
	var rest []string
	for _, line := range strings.SplitAfter(message, "?") {
		found := false
		for _, kind := range []string{"level", "specialization", "branch", "services"} {
			re := p.patterns[kind]
			if kind == "level" {
				re = botPattern("staff_level_question")
			}
			loc := re.FindStringSubmatchIndex(line)
			if len(loc) != 4 || loc[2] < 0 || loc[3] <= loc[2] {
				continue
			}
			query := staffQuery{kind, line[loc[2]:loc[3]]}
			if !slices.Contains(queries, query) {
				queries = append(queries, query)
			}
			rest = append(rest, line[:loc[0]], line[loc[1]:])
			found = true
			break
		}
		if !found {
			rest = append(rest, line)
		}
	}
	return queries, strings.TrimSpace(strings.Join(rest, " "))
}

func (t *botTurn) staffQuestions(ctx context.Context, catalog BookingCatalog, branches []BookingBranch, branch BookingBranch,
	message string, services []string, event func(string, string, string, time.Time) *botEvent) ([]replyPart, bool) {
	queries, _ := staffRequests(message)
	if len(queries) == 0 {
		return nil, false
	}
	if len(t.Questions) == 0 && t.Intent == "intent_booking_create" {
		t.Questions = append(t.Questions, questionBranch{Intent: t.Intent, Result: "pending"})
	}
	var parts []replyPart
	unresolved := false
	for _, query := range queries {
		topic := "staff_" + query.kind
		q := questionBranch{Intent: topic, Result: "blocked", Facts: []string{debugReasons[topic] + " · " + query.name}}
		start := time.Now()
		scope := branches
		if branch.ID != 0 && query.kind != "branch" {
			scope = []BookingBranch{branch}
		}
		text, err := staffFact(ctx, catalog, scope, query, services)
		switch {
		case err != nil:
			event("staff-directory-read", "error", "staff_level_lookup_failed", start).Detail = safeCause(err)
		case text == "":
			event("staff-directory-read", "empty", "staff_fact_unverified", start)
		default:
			event("staff-directory-read", "ok", "staff_fact_verified", start).Detail = topic
			q.Result = "ready"
			parts = append(parts, replyPart{topic, text})
		}
		unresolved = unresolved || q.Result == "blocked"
		t.Questions = append(t.Questions, q)
		if ctx.Err() != nil {
			break
		}
	}
	return parts, unresolved
}

func staffFact(ctx context.Context, catalog BookingCatalog, scope []BookingBranch, query staffQuery, services []string) (string, error) {
	matches, err := staffDirectoryMatches(ctx, catalog, scope, query.name)
	if err == nil && query.kind == "level" && len(matches) > 0 {
		return staffLevelAnswer(ctx, catalog, matches, query.name, services)
	}
	if err != nil || len(matches) != 1 {
		return "", err
	}
	m := matches[0]
	var fact string
	switch query.kind {
	case "specialization":
		fact = strings.TrimSpace(m.master.Specialization)
	case "branch":
		fact = bookingBranchAddress(m.branch)
	case "services":
		services, err := staffServices(ctx, catalog, m)
		if err != nil {
			return "", err
		}
		var names []string
		for _, service := range services {
			if name := strings.TrimSpace(service.Name); name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		fact = strings.Join(names, ", ")
	}
	if fact == "" {
		return "", nil
	}
	return strings.NewReplacer("{master}", query.name, "{fact}", fact).Replace(activeSpecBundle.replies.Answers[query.kind]), nil
}

func staffServiceContext(d botDecision, previous botState) []string {
	if len(d.Participants) == 1 && d.Participants[0].Match == "all" {
		return d.Participants[0].Services
	}
	if len(d.Participants) != 0 || len(d.Alternatives) != 0 {
		return nil
	}
	wording := d.RequestedService
	if wording == "" && !d.ChangeService && !d.NewBooking {
		wording = previous.RequestedService
		if wording == "" {
			wording = previous.Service.Name
		}
	}
	if parts := botPattern("combined_services").FindStringSubmatch(wording); len(parts) == 3 {
		return parts[1:]
	}
	var services []string
	for _, demand := range activeSpecBundle.profile.demands(wording) {
		services = append(services, demand.exact)
	}
	return services
}

// A matching procedure identifies the person, not the feasibility of the whole visit.
func staffLevelAnswer(ctx context.Context, catalog BookingCatalog, matches []staffBranchMatch, name string, services []string) (string, error) {
	policy := activeSpecBundle.bookingContext
	var selected staffBranchMatch
	var items []BookingService
	var labels []string
	if len(matches) == 1 {
		selected = matches[0]
	}
	if len(services) > 0 && *policy.UseServiceLevel {
		for _, candidate := range matches {
			menu, err := staffServices(ctx, catalog, candidate)
			if err != nil {
				return "", err
			}
			if len(matches) > 1 && len(menu) == 0 {
				return "", nil
			}
			for _, item := range menu {
				base, _ := catalogTitle(item.Name)
				for _, service := range services {
					key := serviceKey(service)
					tail, ok := strings.CutPrefix(base, key)
					if key == "" || !ok || tail != "" && !botPattern("staff_service_variant").MatchString(tail) {
						continue
					}
					if selected.master.ID != 0 && (selected.master.ID != candidate.master.ID || selected.branch.ID != candidate.branch.ID) {
						return "", nil
					}
					selected = candidate
					items = append(items, item)
					if !slices.Contains(labels, key) {
						labels = append(labels, key)
					}
					break
				}
			}
		}
	}
	if selected.master.ID == 0 {
		return "", nil
	}
	_, level := staffTitle(selected.master.Name)
	for _, code := range policy.TierOrder {
		if len(policy.eligible([]BookingMaster{selected.master}, code)) == 1 {
			if level != "" && level != code {
				return "", nil
			}
			level = code
		}
	}
	if len(items) > 0 {
		menu, err := catalog.GetServices(ctx, selected.branch.ID)
		if err != nil {
			return "", err
		}
		directoryLevel := level
		verified := true
		for _, item := range items {
			if item.ID <= 0 || !slices.ContainsFunc(menu, func(s BookingService) bool {
				return s.ID == item.ID && serviceKey(s.Name) == serviceKey(item.Name)
			}) {
				return "", nil
			}
			_, tier, valid := serviceTier(item, menu)
			if !valid || level != "" && tier != "" && tier != level {
				return "", nil
			}
			if tier == "" {
				verified = false
				continue
			}
			level = tier
		}
		if verified && level != "" {
			return renderBotPrompt("staff_service_level_answer", "{master}", name,
				"{service}", strings.Join(labels, ", "), "{level}", policy.TierNames[level]), nil
		}
		level = directoryLevel
	}
	if level == "" {
		return "", nil
	}
	return renderBotPrompt("staff_level_answer", "{master}", name, "{level}", policy.TierNames[level]), nil
}
