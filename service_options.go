package main

import (
	"strings"
	"unicode/utf8"
)

// ids belong to the same filtered catalog as in.Services. An empty set
// must never expand to unrelated services from the rest of the branch.
func serviceOptions(in botModelInput, ids []int64, question string) string {
	menu := make(map[int64]BookingService, len(in.Services))
	for _, s := range in.Services {
		if _, duplicate := menu[s.ID]; duplicate {
			menu[s.ID] = BookingService{}
			continue
		}
		menu[s.ID] = s
	}
	var rows []string
	seen := make(map[string]bool)
	for _, id := range ids {
		s := menu[id]
		name := strings.Join(strings.Fields(s.Name), " ")
		if id <= 0 || name == "" || wrongServiceTier(s, in.State.MasterLevel, in.Services) {
			continue
		}
		base, level := staffTitle(name)
		if level == "" {
			_, level, _ = serviceTier(s, in.Services)
		}
		if label := activeSpecBundle.bookingContext.TierNames[level]; label != "" && base != "" {
			name = renderBotPrompt("service_options_level", "{service}", base, "{level}", label)
		}
		row := renderBotPrompt("service_options_line", "{service}", name, "{price}", catalogPriceText(s))
		if !seen[row] {
			seen[row] = true
			rows = append(rows, row)
		}
	}
	switch {
	case len(rows) == 0:
		return question
	case len(rows) == 1:
		question = botPrompt("service_options_single")
	case strings.TrimSpace(question) == "":
		question = botPrompt("service_options_question")
	}
	for len(rows) > 0 {
		text := renderBotPrompt("service_options_list", "{rows}", strings.Join(rows, "\n"), "{question}", question)
		if utf8.RuneCountInString(text) <= activeSpecBundle.modelLimits.DraftMaxCharacters {
			return text
		}
		rows = rows[:len(rows)-1]
		question = botPrompt("service_options_more")
	}
	return botPrompt("service_options_question")
}
