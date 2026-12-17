package main

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Archive excerpts retain the original sender, timestamp and source ID. They
// cannot be used as automatic booking defaults or proof of a CRM record.
type memoryArchive struct {
	Agreements  []memoryLine `json:",omitempty"`
	Preferences []memoryLine `json:",omitempty"`
	Relevant    []memoryLine `json:",omitempty"`
}

func (a *memoryArchive) available() *memoryArchive {
	if len(a.Agreements)+len(a.Preferences)+len(a.Relevant) == 0 {
		return nil
	}
	return a
}

type memoryHistoryKey struct{}
type memoryHistory struct {
	Times   []time.Time
	Archive *memoryArchive
}

func (m *memoryResult) withHistory(ctx context.Context) context.Context {
	return context.WithValue(ctx, memoryHistoryKey{}, memoryHistory{m.HistoryTimes, m.memoryArchive.available()})
}

// The caller supplies the cursor-bounded prefix, including the current line.
// The most recent messages survive long pauses. Extend that window for an
// active conversation, then use the remaining text budget for older excerpts.
func (m *memoryResult) selectHistory(lines []memoryLine) {
	m.HistoryCount = len(lines)
	if len(lines) < 2 {
		return
	}
	last := len(lines)-1
	limits := activeSpecBundle.modelLimits
	budget := limits.HistoryContextBytes
	cutoff := lines[last].SentAt.Add(-time.Duration(activeSpecBundle.bookingContext.HistoryHours)*time.Hour)
	start := last
	for start > 0 && budget > 0 {
		line := lines[start-1]
		if len(m.Recent) >= limits.RecentMessages && line.SentAt.Before(cutoff) {
			break
		}
		start--
		if line.Text == "" {
			continue
		}
		if len(line.Text) > budget {
			for budget > 0 && !utf8.RuneStart(line.Text[budget]) {
				budget--
			}
			line.Text = line.Text[:budget]
			if line.Text == "" {
				break
			}
		}
		budget -= len(line.Text)
		m.Recent = append(m.Recent, dialogPreviewLine{line.Role, line.Text})
		m.HistoryTimes = append(m.HistoryTimes, line.SentAt)
	}
	slices.Reverse(m.Recent)
	slices.Reverse(m.HistoryTimes)
	if start == 0 || budget == 0 {
		return
	}

	term := botPattern("history_term")
	query := map[string]bool{}
	for _, line := range lines[max(start, last-limits.HistoryReferenceRadius):] {
		if line.Role == "client" {
			for _, word := range term.FindAllString(strings.ToLower(line.Text), -1) {
				query[word] = true
			}
		}
	}
	// Rank equal matches newest first. Include adjacent replies so that a
	// terse confirmation can be interpreted alongside its original request.
	type candidate struct{ index, score int }
	var ranked []candidate
	included := make(map[int]bool)
	add := func(dst *[]memoryLine, i int) bool {
		line := lines[i]
		if included[i] || line.Text == "" || len(*dst) >= limits.HistoryReferenceLines || len(line.Text) > budget {
			return false
		}
		included[i] = true
		budget -= len(line.Text)
		*dst = append(*dst, line)
		return true
	}
	for i := start-1; i >= 0; i-- {
		line := lines[i]
		score := 0
		if line.Role == "operator" && botPattern("history_agreement").MatchString(line.Text) {
			if add(&m.Agreements, i) {
				score++
			}
		} else if line.Role == "client" && botPattern("history_preference").MatchString(line.Text) {
			add(&m.Preferences, i)
		}
		seen := map[string]bool{}
		for _, word := range term.FindAllString(strings.ToLower(line.Text), -1) {
			if query[word] && !seen[word] {
				score++
				seen[word] = true
			}
		}
		if score > 0 {
			ranked = append(ranked, candidate{i, score})
		}
	}
	slices.Reverse(m.Agreements)
	slices.Reverse(m.Preferences)
	slices.SortStableFunc(ranked, func(a, b candidate) int { return b.score-a.score })
	for _, hit := range ranked {
		add(&m.Relevant, hit.index)
		for delta := 1; delta <= limits.HistoryReferenceRadius; delta++ {
			if hit.index >= delta {
				add(&m.Relevant, hit.index-delta)
			}
			if hit.index+delta < start {
				add(&m.Relevant, hit.index+delta)
			}
		}
		if len(m.Relevant) >= limits.HistoryReferenceLines || budget == 0 {
			break
		}
	}
	slices.SortStableFunc(m.Relevant, func(a, b memoryLine) int { return a.SentAt.Compare(b.SentAt) })
}
