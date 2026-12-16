package main

import (
	"strings"
	"testing"
)

func TestTraceUsageRetries(t *testing.T) {
	a, b := 0.06631466, 0.234
	turn := botTurn{TraceID: "test-id", JudgeCount: 2, Events: []botEvent{
		{StepID: 1, ParentStepID: 3, Attempt: 1, Model: "test", Result: "error", Tokens: &botUsage{2, 1, &a}},
		{StepID: 2, ParentStepID: 3, Attempt: 2, Model: "test", Tokens: &botUsage{3, 1, &b}},
		{StepID: 3, Component: "router", DurationMS: 100},
		{StepID: 4, Component: "YCLIENTS", Attempt: 1},
	}}
	for _, event := range turn.Events[:2] {
		turn.Usage.add(*event.Tokens)
	}
	if turn.MissingCost() || turn.DebugRows()[0].StepCost() != "0.30" {
		t.Fatal("expected both billed attempts and no charge for YCLIENTS")
	}
	var html strings.Builder
	if err := panelTemplates.ExecuteTemplate(&html, "preview-debug", turn); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html.String(), "data-copy-id") {
		t.Fatal("unexpected Trace ID copy button")
	}
	for _, want := range []string{"<code>test-id</code>", "100 мс<span>0.30 ₽", "0.07 ₽", "data-input=\"5\"", "data-count=\"2\""} {
		if !strings.Contains(html.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
	turn.Events[0].Tokens.Cost = nil
	if !turn.MissingCost() {
		t.Fatal("missing cost should be visible")
	}
}
