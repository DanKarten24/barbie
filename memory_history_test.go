package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHistoryArchiveBoundedReplay(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, -1, 0)
	lines := []memoryLine{
		{"1", "client", "Обычно хожу на Гоголя", old},
		{"2", "operator", "Какие реснички?", old},
		{"3", "client", "Классика", old},
		{"4", "operator", "Записала вас на 23 декабря", old},
	}
	for i := 0; i < 80; i++ {
		lines = append(lines, memoryLine{strconv.Itoa(i+5), "client", "Да", old})
	}
	lines = append(lines, memoryLine{"85", "client", "На 22 декабря", now}, memoryLine{"86", "client", "Вместо 23", now})
	req := memoryRequest{botID: "test", sandbox: lines}
	model := new(sandboxMemoryRecorder)
	result, err := req.resolve(context.Background(), model, &botTurn{CreatedAt: now})
	if err != nil || len(result.Recent) != 40 || result.HistoryCount != len(lines) || len(model.seen) != 40 {
		t.Fatal(err, len(result.Recent), result.HistoryCount, len(model.seen))
	}
	if !slices.Equal(result.Agreements, lines[3:4]) || !slices.Equal(result.Preferences, lines[:1]) || !slices.Contains(result.Relevant, lines[2]) {
		t.Fatal(result.memoryArchive)
	}
	ctx := result.withHistory(context.WithValue(context.Background(), dialogPreviewContextKey{}, result.Recent))
	body, err := json.Marshal(botModelPayload(ctx, botModelInput{Now: now}, nil, botRouterInstruction))
	if err != nil || !strings.Contains(string(body), "Классика") || !strings.Contains(string(body), "HistoryTimes") {
		t.Fatal(err, "archive missing from router")
	}
	req.sandbox = lines[:3]
	before, err := req.resolve(context.Background(), new(sandboxMemoryRecorder), &botTurn{CreatedAt: old})
	if err != nil || len(before.Agreements) != 0 || !slices.Equal(before.Recent, []dialogPreviewLine{{"client", lines[0].Text}, {"operator", lines[1].Text}}) {
		t.Fatal("future information leaked into replay", err)
	}
	for i := range lines {
		lines[i].SentAt = now
	}
	var active memoryResult
	active.selectHistory(lines)
	if len(active.Recent) != len(lines)-1 || len(active.HistoryTimes) != len(active.Recent) {
		t.Fatal("active conversation lost")
	}
}

func TestHistorySettings(t *testing.T) {
	const orchestratorPath = "specs/core/orchestrator.yaml"
	src := maps.Clone(activeSpecBundle.Sources)
	settings := map[string]int{"history_refresh_attempts": 3, "history_context_bytes": 2048, "history_reference_lines": 6, "history_reference_radius": 2,
		"draft_workers":3,"draft_delay_minutes":5,"draft_fresh_hours":4,"draft_warn_minutes":30,"draft_job_seconds":1800,"draft_claim_attempts":3}

	for key, value := range settings {
		setSpecTestValue(t, src, orchestratorPath, value, "bot_model_limits", key)
	}
	for _, key := range []string{"history_term", "history_agreement", "history_preference"} {
		setSpecTestValue(t, src, routerSpecPath, "test", "bot_language", "patterns", key)
		bad := maps.Clone(src)
		setSpecTestValue(t, bad, routerSpecPath, "(", "bot_language", "patterns", key)
		if _, err := compileSpecBundle(specBundle{Sources: bad}); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
	bundle, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	limits := bundle.modelLimits
	if limits.DraftWorkers != 3 || limits.DraftDelay != 5 || limits.DraftFreshHours != 4 ||
		limits.DraftWarnMinutes != 30 || limits.DraftJobSeconds != 1800 || limits.DraftClaims != 3 {
		t.Fatal(limits)
	}
	if limits.HistoryRefreshAttempts != 3 || limits.HistoryContextBytes != 2048 || limits.HistoryReferenceLines != 6 || limits.HistoryReferenceRadius != 2 {
		t.Fatal(limits)
	}
	for _, key := range []string{"history_term", "history_agreement", "history_preference"} {
		if bundle.language.compiled[key].String() != "test" {
			t.Fatal(key)
		}
	}
	for key := range settings {
		bad := maps.Clone(src)
		setSpecTestValue(t, bad, orchestratorPath, 0, "bot_model_limits", key)
		if _, err := compileSpecBundle(specBundle{Sources: bad}); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}

func TestSeparateTransferScheduleMemory(t *testing.T) {
	lines := []memoryLine{{"a", "client", "Можно 22-го?", time.Now()}, {"b", "client", "Вместо 23", time.Now()}}
	facts, err := applyMemoryPatch(memoryInput{New: lines}, memoryPatch{Set: []memoryChange{{"Schedule", "2026-12-22", "a"}, {"OriginalSchedule", "2026-12-23", "b"}}})
	if err != nil || facts["Schedule"].Value != "2026-12-22" || facts["OriginalSchedule"].Value != "2026-12-23" {
		t.Fatal(err, facts)
	}
}
