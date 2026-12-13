package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPromptBindingsReachOnlyTargetStage(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	sources := maps.Clone(previous.Sources)
	const path = "specs/modules/shared/response-rendering-rules.yaml"
	sources[path] = strings.Replace(sources[path], "Keep payload compact", "Custom formatting rule", 1)
	sources["specs/modules/shared/extra.yaml"] = "id: extra\npilot_prompt_bindings: {stages: [ux], order: 20, rules: [Custom closing rule]}"
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	if strings.Contains(bundle.prompts["router"], "Custom") || strings.Contains(strings.Join(bundle.normalizationRules["branch"], " "), "Custom") {
		t.Fatal("UX rules leaked into other stages")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			t.Error("missing prompt")
			w.WriteHeader(400)
			return
		}
		prompt := request.Messages[0].Content
		first := strings.Index(prompt, "Custom formatting rule")
		if first < 0 || strings.Index(prompt, "Custom closing rule") <= first || !strings.Contains(prompt, bundle.prompts["ask_cancel_choice"]) {
			t.Error("missing or misordered UX rules")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"Text":"Какое время?"}`}, "finish_reason": "stop"}}})
	}))
	defer server.Close()
	model := polzaModel{config: pilotModelConfig{UX: "text/ux"}, token: "test-key", endpoint: server.URL, client: server.Client()}
	if _, _, err := model.Draft(context.Background(), pilotDraftInput{Action: "ask_cancel_choice"}); err != nil {
		t.Fatal(err)
	}
}

func TestPromptBindingsRejectInvalidStageAndFields(t *testing.T) {
	for _, binding := range []string{"stages: [unknown]", "stages: [ux, ux]", "stages: [ux], typo: true"} {
		sources := maps.Clone(activeSpecBundle.Sources)
		sources["extra.yaml"] = "id: extra\npilot_prompt_bindings: {" + binding + ", order: 10, rules: [rule]}"
		if err := compilePromptBindings(&specBundle{Sources: sources}); err == nil {
			t.Fatalf("accepted %s", binding)
		}
	}
}
