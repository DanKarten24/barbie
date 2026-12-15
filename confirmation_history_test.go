package main

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
)

func TestPriorConfirmation(t *testing.T) {
	ctx := context.Background()
	p := activeSpecBundle.bookingContext.Confirmations
	branches := []BookingBranch{{ID: 1, Name: "Barbie Studio на Гоголя, 33", TimeZone: "Asia/Tomsk"}, {ID: 2, Name: "Сакко 16", TimeZone: "Asia/Tomsk"}}
	note := dialogMessage{Outgoing: true, Timestamp: "2025-08-01T04:30:00Z", Text: "Иван, вы записались в Barbie Studio на Гоголя 33\r\n\r\nДЕТАЛИ ЗАПИСИ\r\nУслуга - Мужская стрижка — Топ-мастер\r\nМастер - Ольга Ф. ТОП-мастер\r\nДата - 01-08-2025 в 17:00\r\n\r\nСпасибо!"}
	last := dialogMessage{Timestamp: "2026-12-15T12:00:00Z"}
	lookup := func(m dialogMessage, read confirmationReader) (bookingConfirmation, error) {
		return p.lookup(ctx, []dialogMessage{m, last}, read, branches, "Ольга Ф")
	}
	fail := func(context.Context, string, string) (historyPage, error) {
		return historyPage{}, errors.New("unavailable")
	}
	got, err := lookup(note, fail)
	if err != nil || got.BranchID != 1 || got.Master != "Ольга Ф. ТОП-мастер" || got.Service != "Мужская стрижка — Топ-мастер" || got.At.UTC().Hour() != 10 {
		t.Fatalf("local lookup %v %v", got, err)
	}
	for _, change := range []func(*dialogMessage){
		func(m *dialogMessage) { m.Outgoing = false },
		func(m *dialogMessage) { m.Timestamp = last.Timestamp },
		func(m *dialogMessage) { m.Text = strings.ReplaceAll(m.Text, "Ольга Ф.", "Ольга А.") },
		func(m *dialogMessage) { m.Text = strings.ReplaceAll(m.Text, "Гоголя 33", "Гоголя 3") },
		func(m *dialogMessage) { m.Text = strings.ReplaceAll(m.Text, "2025", "2027") },
		func(m *dialogMessage) { m.Text = strings.ReplaceAll(m.Text, "ДЕТАЛИ ЗАПИСИ", "") },
	} {
		m := note
		change(&m)
		if prior, err := lookup(m, nil); err != nil || prior.BranchID != 0 {
			t.Fatal("invalid confirmation accepted")
		}
	}
	if _, err := lookup(last, fail); err == nil {
		t.Fatal("lost provider error")
	}
	read := func(ctx context.Context, source, cursor string) (historyPage, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		switch {
		case source == "":
			return historyPage{Sources: []string{"signed"}}, nil
		case source != "signed":
			t.Fatal("invalid source")
		case cursor == "":
			future := note
			future.Timestamp = last.Timestamp
			return historyPage{Messages: []dialogMessage{future}, Next: "next"}, nil
		case cursor == "next":
			return historyPage{Messages: []dialogMessage{note}}, nil
		}
		t.Fatal("invalid cursor")
		return historyPage{}, nil
	}
	if got, err := lookup(last, read); err != nil || got.BranchID != 1 {
		t.Fatalf("provider lookup %v %v", got, err)
	}
	other := note
	other.Text = strings.ReplaceAll(note.Text, "Гоголя 33", "Сакко 16")
	if got, err := p.lookup(ctx, []dialogMessage{note, other, last}, nil, branches, "Ольга Ф"); err != nil || got.BranchID != 0 {
		t.Fatal("conflicting notes should not resolve a branch")
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, sources, routerSpecPath, 1, "bot_booking_context", "confirmation_history", "provider_pages")
	var policy bookingContextPolicy
	if err := policy.compile(sources[routerSpecPath]); err != nil {
		t.Fatal(err)
	}
	p = policy.Confirmations
	if got, err := lookup(last, read); err != nil || got.BranchID != 0 {
		t.Fatal("provider page limit ignored")
	}
	for field, value := range map[string]any{"provider_pages": 0, "timeout_seconds": 0, "pattern": "(.*)"} {
		sources := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, sources, routerSpecPath, value, "bot_booking_context", "confirmation_history", field)
		var invalid bookingContextPolicy
		if err := invalid.compile(sources[routerSpecPath]); err == nil || !strings.Contains(err.Error(), field) {
			t.Fatalf("invalid confirmation policy accepted: %s (%v)", field, err)
		}
	}
}
