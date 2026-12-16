package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMemoryRecoveryScheduleOnly(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 1 || !strings.Contains(req.Messages[0].Content, "The first character must be { and the last must be }") {
			t.Error("missing JSON-only instruction")
		}
		content := "Изменилось только время.\n\n" + `{"LevelRequired":false,"MasterPreferred":false,"Reset":false,"Set":[{"Field":"Schedule","Value":"суббота 2026-12-19, утро","Source":"42"}],"Clear":[]}`
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}))
	defer srv.Close()
	m := polzaModel{config: botModelConfig{Extraction: "test/extraction"}, client: srv.Client(), endpoint: srv.URL}
	input := memoryInput{
		Previous: conversationFacts{"Service": {Value: "сложное окрашивание"}, "Wishes": {Value: "без смывки"}, "Schedule": {Value: "после 17:00"}},
		New: []memoryLine{{"42", "client", "В сб есть время ? Можно на утро тогда", time.Now()}},
	}
	turn := botTurn{}
	ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: true})
	patch, _, err := m.remember(ctx, input)
	if err != nil || calls != 1 || len(turn.Events) != 1 || !strings.Contains(turn.Events[0].Detail, "JSON") {
		t.Fatalf("recovery: calls=%d error=%v events=%v", calls, err, turn.Events)
	}
	facts, err := applyMemoryPatch(input, patch)
	var d botDecision
	memoryDefaults(context.WithValue(ctx, memoryFactsKey{}, facts), &d)
	if err != nil || d.RequestedService != "сложное окрашивание" || d.Wishes != "без смывки" || facts["Schedule"].Value != "суббота 2026-12-19, утро" {
		t.Fatalf("unexpected memory %v, %v", facts, err)
	}
}

func TestMemoryRecoveryRejectsAmbiguousReply(t *testing.T) {
	obj := `{"LevelRequired":false,"MasterPreferred":false,"Reset":false,"Set":[],"Clear":[]}`
	for _, text := range []string{obj + "\n" + obj, "[\n" + obj + "]", "comment\n" + obj + " tail", "comment\n{", "comment\n" + `{"Reset":true,"Set":[],"Clear":[],"Extra":1}`} {
		var patch memoryPatch
		if makeBotContract(&patch).decode(modelReplyObject(text), &patch) == nil {
			t.Fatal("accepted ambiguous or invalid reply")
		}
	}
}

func TestMemoryRecoveryBackgroundOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, "PriorPreferences") || !strings.Contains(req.Messages[1].Content, "стрижка") {
			t.Error("missing prior context")
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"Text\":\"ok\"}"}}]}`))
	}))
	defer srv.Close()
	ctx := context.WithValue(context.Background(), priorMemoryKey{}, conversationFacts{"Service": {Value: "стрижка"}})
	m := polzaModel{config: botModelConfig{Extraction: "test/extraction"}, client: srv.Client(), endpoint: srv.URL}
	var reply struct{ Text string }
	var d botDecision
	memoryDefaults(ctx, &d)
	if _, err := m.complete(ctx, "Router", "test", "test", struct{}{}, &reply); err != nil || d.RequestedService != "" {
		t.Fatalf("unsafe fallback or failed request: %v", err)
	}
}
