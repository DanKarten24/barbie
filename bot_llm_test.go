package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func init() {
	root := os.DirFS("chatbot-specs-main 12.11.2026/chatbot-specs-main")
	sources := make(map[string]string)
	err := fs.WalkDir(root, "specs", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "core_archive" {
			return fs.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".yaml") && path != "specs/index.yaml" {
			content, err := fs.ReadFile(root, path)
			if err != nil {
				return err
			}
			sources[path] = string(content)
		}
		return nil
	})
	if err != nil {
		panic(err)
	}
	activeSpecBundle, err = compileSpecBundle(specBundle{Sources: sources, SHA256: "test-spec-bundle"})
	if err != nil {
		panic(err)
	}
}

func setSpecTestValue(t *testing.T, sources map[string]string, path string, value any, keys ...string) {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(sources[path]), &doc); err != nil {
		t.Fatal(err)
	}
	node := doc.Content[0]
	for _, k := range keys {
		var child *yaml.Node
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == k {
				child = node.Content[i+1]
				break
			}
		}
		if child == nil {
			t.Fatal("missing test key", k)
		}
		node = child
	}
	if err := node.Encode(value); err != nil {
		t.Fatal(err)
	}
	raw, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatal(err)
	}
	sources[path] = string(raw)
}

func TestEditableDialogPolicy(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	sources := maps.Clone(previous.Sources)
	setSpecTestValue(t, sources, routerSpecPath, false, "bot_dialog_policy", "automatic_visit_branch")
	setSpecTestValue(t, sources, routerSpecPath, true, "bot_dialog_policy", "nearest_for_open_availability")
	setSpecTestValue(t, sources, routerSpecPath, []string{"ведущий"}, "bot_language", "master_titles")
	setSpecTestValue(t, sources, routerSpecPath, "вакансии", "bot_language", "patterns", "open_availability")
	setSpecTestValue(t, sources, routerSpecPath, "^без выбора$", "bot_language", "patterns", "any_master")
	setSpecTestValue(t, sources, routerSpecPath, []map[string]any{{"rule": "price_only", "from": []string{"unknown"}}}, "bot_language", "route_corrections")
	setSpecTestValue(t, sources, uxSpecPath, "{amount} руб.", "bot_prompts", "price_exact")
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	amount := 1200.0
	pref := botDecision{RequestedMaster: "без выбора"}
	memoryDefaults(context.Background(), &pref)
	if !pref.AnyMaster || pref.RequestedMaster != "" {
		t.Fatal("custom master preference ignored")
	}
	if *bundle.dialogPolicy.VisitBranch || !staffNameMatches("Анна", "Анна Белова ведущий") ||
		catalogPriceText(BookingService{PriceMin: &amount, PriceMax: &amount}) != "1200 руб." {
		t.Fatal("dialog policy or wording ignored")
	}
	var d botDecision
	normalizeAvailability(botModelInput{Message: "вакансии"}, &d)
	if !d.Nearest {
		t.Fatal("custom availability rule ignored")
	}
	d = botDecision{Intent: "intent_booking_create", PriceOnly: true}
	if bundle.language.correctRoute(&d, botState{}, "цена") != "" {
		t.Fatal("rule applied outside its scope")
	}
	d.Intent = "unknown"
	if bundle.language.correctRoute(&d, botState{}, "цена") != "price_only" || d.Intent != "intent_consultation" {
		t.Fatal("price rule ignored")
	}
}

func TestDialogPolicyRejectsInvalidRules(t *testing.T) {
	for _, tc := range []struct {
		path, key string
		value     any
	}{
		{"bot_language.patterns", "assigned_master", "("},
		{"bot_language.patterns", "any_master", "("},
		{"bot_language", "route_corrections", []map[string]any{{"rule": "invalid_action", "from": []string{"unknown"}}}},
		{"bot_language", "max_participants", 0},
		{"bot_dialog_policy", "automatic_visit_branch", nil},
	} {
		sources := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, sources, routerSpecPath, tc.value, append(strings.Split(tc.path, "."), tc.key)...)
		if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("%s: %v", tc.key, err)
		}
	}
}

func TestMissingComponentModelDoesNotUseRouter(t *testing.T) {
	m := polzaModel{config: botModelConfig{Router: "test/router"}}
	if _, _, err := m.Draft(context.Background(), botDraftInput{}); err != errBotModelNotConfigured {
		t.Fatalf("missing UX model: %v", err)
	}
	if _, _, err := m.Extract(context.Background(), botBranchInstruction, botModelInput{}); err != errBotModelNotConfigured {
		t.Fatalf("missing extraction model: %v", err)
	}
}

func TestQualitySpecControlsRequest(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	const path = "specs/core/orchestrator.yaml"
	sources := maps.Clone(previous.Sources)
	setSpecTestValue(t, sources, path, "TEST_RULE", "bot_prompts", "quality_check")
	setSpecTestValue(t, sources, path, 777, "bot_model_limits", "quality_output_tokens")
	setSpecTestValue(t, sources, path, 2, "bot_model_limits", "quality_history_messages")
	setSpecTestValue(t, sources, path, 3, "bot_model_limits", "quality_concurrency")
	sources["extra.yaml"] = "id: extra\nbot_prompt_bindings: {stages: [quality_check], order: 1, rules: [BOUND_RULE]}"
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	j := &judgeSession{}
	j.history([]memoryLine{{Text: "old"}, {Text: "recent"}, {Text: "now"}})
	if !j.HistoryTruncated || len(j.History) != 2 || j.History[0].Text != "recent" || cap(bundle.qualityCapacity) != 3 {
		t.Fatal("quality limits not applied")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string }
			Tokens   int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || req.Tokens != 777 ||
			!strings.HasPrefix(req.Messages[0].Content, "TEST_RULE") || !strings.Contains(req.Messages[0].Content, "BOUND_RULE") {
			t.Error("spec did not reach provider")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"Verdict":"pass","Reason":"ok","Suggestion":""}`}}}})
	}))
	defer server.Close()
	model := polzaModel{endpoint: server.URL, client: server.Client()}
	var result judgeVerdict
	if _, err := model.complete(context.Background(), "Проверка качества", "test", botPrompt("quality_check"), nil, &result); err != nil || !result.valid() {
		t.Fatal("quality request failed", err)
	}
}

func TestLLMSpecRequiresPromptsAndBounds(t *testing.T) {
	const path = "specs/core/orchestrator.yaml"
	for _, tc := range []struct {
		section, field string
		value          any
	}{
		{"bot_prompts", "quality_check", " "},
		{"bot_model_limits", "normalization_identical_repeats", 2},
		{"bot_model_limits", "quality_concurrency", 0},
		{"bot_model_limits", "quality_concurrency", 2.5},
		{"bot_model_limits", "memory_batch_messages", 0},
		{"bot_model_limits", "quality_output_tokens", 9000},
		{"bot_prompts", "fix_missing", "invalid"},
	} {
		sources := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, sources, path, tc.value, tc.section, tc.field)
		if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
}

func TestBookingDecisionUsesSpecOrder(t *testing.T) {
	source, err := os.ReadFile("chatbot-specs-main 12.11.2026/chatbot-specs-main/" + transitionSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	original := strings.ReplaceAll(string(source), "\r\n", "\n")
	priceRule := "    - id: price_only\n      all: [price_requested, offer_unchanged, step_unchanged, no_new_date, no_new_time, no_new_time_bound, no_confirmation]\n      action: answer_price"
	dateRule := "    - {id: date_missing, all: [date_missing], action: ask_date}"
	priority, reordered := priceRule+"\n"+dateRule, dateRule+"\n"+priceRule
	if !strings.Contains(original, priority) {
		t.Fatal("expected adjacent price and date rules")
	}
	facts := map[string]bool{"price_requested": true, "offer_unchanged": true, "step_unchanged": true,
		"no_new_date": true, "no_new_time": true, "no_new_time_bound": true, "no_confirmation": true, "date_missing": true}
	for _, test := range []struct{ yaml, want string }{
		{original, "answer_price"},
		{strings.Replace(original, priority, reordered, 1), "ask_date"},
	} {
		decisions, err := loadBookingDecisions(test.yaml)
		if err != nil {
			t.Fatal(err)
		}
		if got := selectBookingDecision(decisions["before_search"], facts).Action; got != test.want {
			t.Fatalf("got %s, want %s", got, test.want)
		}
	}
}

func TestBookingDecisionUsesYamlCondition(t *testing.T) {
	source := activeSpecBundle.Sources[transitionSpecPath]
	facts := map[string]bool{"price_requested": true, "offer_unchanged": true, "step_unchanged": true,
		"no_new_date": true, "no_new_time": false, "no_new_time_bound": true, "no_confirmation": true, "date_missing": true}
	for _, test := range []struct{ source, action string }{
		{source, "ask_date"},
		{strings.Replace(source, ", no_new_time, no_new_time_bound", ", no_new_time_bound", 1), "answer_price"},
	} {
		rules, err := loadBookingDecisions(test.source)
		if err != nil {
			t.Fatal(err)
		}
		if result := selectBookingDecision(rules["before_search"], facts); result.Action != test.action {
			t.Fatalf("got %q, want %q", result.Action, test.action)
		}
	}
	invalid := strings.Replace(source, "no_new_time, no_new_time_bound", "unknown_fact, no_new_time_bound", 1)
	if _, err := loadBookingDecisions(invalid); err == nil {
		t.Fatal("unknown fact accepted")
	}
}

func TestDraftAttemptDeadline(t *testing.T) {
	client := botProviderClient()
	client.Transport = attemptTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if left := time.Until(deadline); !ok || left < 55*time.Second || left > time.Minute {
			t.Fatalf("unexpected draft deadline: %v", left)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"{\"Text\":\"ok\"}"},"finish_reason":"stop"}],"usage":{"completion_tokens":900}}`))}, nil
	})
	m := polzaModel{client: client, endpoint: "https://example.test", config: botModelConfig{UX: "test"}}
	reply, usage, err := m.Draft(context.Background(), botDraftInput{Action: "ask_service"})
	if err != nil || reply != "ok" || usage.OutputTokens != 900 {
		t.Fatalf("draft=%q usage=%v err=%v", reply, usage, err)
	}
}

func TestPolzaUsesComponentModelsAndTypedReplies(t *testing.T) {
	models := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "bad request", 400)
			return
		}
		var request struct {
			Model     string
			MaxTokens *int `json:"max_tokens"`
			Messages  []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			http.Error(w, "bad body", 400)
			return
		}
		if request.Model == "text/router" && (!strings.Contains(request.Messages[1].Content, "+79991234567") || !strings.Contains(request.Messages[1].Content, "person@example.test")) {
			t.Error("router missing full contacts")
		}
		isRouter := strings.HasPrefix(request.Messages[0].Content, botPrompt(botRouterInstruction))
		if isRouter && request.MaxTokens != nil {
			t.Error("Router request included max_tokens")
		}
		isExtraction := request.Model == "text/extraction"
		if isExtraction && request.MaxTokens != nil {
			t.Error("uncapped normalization request included max_tokens")
		}
		if !isRouter && !isExtraction {
			want := activeSpecBundle.modelLimits.NonRouterOutputTokens
			if strings.HasPrefix(request.Messages[0].Content, botPrompt("ux")) {
				want = activeSpecBundle.modelLimits.DraftOutputTokens
			}
			if request.MaxTokens == nil || *request.MaxTokens != want {
				t.Errorf("expected max_tokens=%d for %s", want, request.Model)
			}
		}
		models <- request.Model
		replies := map[string]string{
			"text/router":     `{"Intent":"intent_booking_create","NewBooking":false,"Secondary":[],"PriceOnly":false}`,
			"text/extraction": `{"MatchStatus":"exact","ServiceID":3,"CandidateIDs":[],"RelatedServiceIDs":[],"MissingParameters":[],"MismatchReason":""}`,
			"text/advisor":    `{"Clarify":true}`,
			"text/ux":         `{"Text":"Есть окно в 19:00."}`,
			"text/invalid":    `{"Unexpected":true}`,
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": replies[request.Model]}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 15, "completion_tokens": 12, "cost_rub": 0.2},
		})
	}))
	defer server.Close()
	model := polzaModel{config: botModelConfig{Router: "text/router", Extraction: "text/extraction", Orchestrator: "text/advisor", UX: "text/ux"},
		token: "test-key", endpoint: server.URL, client: server.Client()}
	ctx := context.Background()
	input := botModelInput{Message: "номер +79991234567, person@example.test", Branches: []BookingBranch{{ID: 7}}, Services: []BookingService{{ID: 3}}}
	d, usage, err := model.Route(ctx, botPrompt(botRouterInstruction), input)
	if err != nil || d.Intent != "intent_booking_create" || usage.InputTokens != 15 || usage.Cost == nil || *usage.Cost != 0.2 {
		t.Fatalf("route=%+v usage=%+v error=%v", d, usage, err)
	}
	d, _, err = model.Extract(ctx, botServiceInstruction, input)
	if err != nil || d.ServiceID != 3 {
		t.Fatalf("extraction=%+v error=%v", d, err)
	}
	if clarify, _, err := model.Clarify(ctx, d, "slot"); err != nil || !clarify {
		t.Fatalf("advice=%v error=%v", clarify, err)
	}
	draft := botDraftInput{Action: "offer_slots", Times: []string{"19:00"}}
	if reply, _, err := model.Draft(ctx, draft); err != nil || reply != "Есть окно в 19:00." {
		t.Fatalf("UX=%q error=%v", reply, err)
	}
	model.config.UX = ""
	if _, _, err := model.Draft(ctx, draft); err == nil {
		t.Fatal("draft without UX model was accepted")
	}
	model.config.Router = "text/invalid"
	if _, _, err = model.Route(ctx, botPrompt(botRouterInstruction), input); err == nil {
		t.Fatal("unknown structured field accepted")
	}
	for _, want := range []string{"text/router", "text/extraction", "text/advisor", "text/ux", "text/invalid", "text/invalid"} {
		if got := <-models; got != want {
			t.Fatalf("model=%q want=%q", got, want)
		}
	}
}
func TestBotTracePayloadsRequireDebugAndKeepContacts(t *testing.T) {
	for _, debug := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]string{"content": `{"Text":"dev@example.test secret-test-key"}`}}},
			})
		}))
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: debug})
		model := polzaModel{config: botModelConfig{UX: "test/model"}, token: "secret-test-key", endpoint: server.URL, client: server.Client()}
		_, _, err := model.Draft(ctx, botDraftInput{Action: "clarify_intent"})
		server.Close()
		if err != nil || len(turn.Events) != 1 || turn.Events[0].Model != "test/model" || turn.Events[0].HTTPStatus != 200 {
			t.Fatalf("unexpected basic trace: %+v, %v", turn.Events, err)
		}
		if (len(turn.Payloads) > 0) != debug || turn.Events[0].HasPayload != debug {
			t.Fatalf("payload capture mismatch, Debug=%v", debug)
		}
		if debug {
			p := turn.Payloads[0]
			if !strings.Contains(p.Request, "clarify_intent") || !strings.Contains(p.Response, "dev@example.test") || strings.Contains(p.Response, "secret-test-key") {
				t.Fatal("request or response trace is missing or unredacted")
			}
		}
	}
}

func TestDecodeStructuredModelReply(t *testing.T) {
	valid := `{"Intent":"intent_booking_create"}`
	tests := []struct {
		name string
		text string
		ok   bool
	}{
		{"raw JSON", valid, true},
		{"JSON Markdown", "```json\n" + valid + "\n```", false},
		{"plain Markdown with CRLF", "  ```\r\n" + valid + "\r\n```  ", false},
		{"extra field", "```json\n" + `{"Intent":"intent_booking_create","Extra":true}` + "\n```", false},
		{"wrong field type", `{"Intent":7}`, false},
		{"truncated JSON", "```json\n" + `{"Intent":` + "\n```", false},
		{"unclosed fence", "```json\n" + valid, false},
		{"trailing prose", "```json\n" + valid + "\n```\nГотово", false},
		{"leading prose", "Готово\n```json\n" + valid + "\n```", false},
		{"two objects", "```json\n" + valid + "\n" + valid + "\n```", false},
		{"null", "null", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var decision struct{ Intent string }
			if got := makeBotContract(&decision).decode(tc.text, &decision) == nil; got != tc.ok ||
				(got && decision.Intent != "intent_booking_create") {
				t.Fatalf("decoded = %v, decision = %+v, want success %v", got, decision, tc.ok)
			}
		})
	}
}

func TestPolzaNormalizationCannotReturnIntent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.Contains(request.Messages[0].Content, "Classify the Russian customer message") ||
			strings.Contains(request.Messages[1].Content, "\"Intents\"") ||
			!strings.Contains(request.Messages[1].Content, "\"Intent\":\"intent_booking_create\"") {
			t.Error("normalizer was given a routing task or lacks the chosen scenario")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": `{"BranchIDs":[1,2],"Intent":"intent_appointment_check"}`}}},
		})
	}))
	defer server.Close()
	model := polzaModel{config: botModelConfig{Extraction: "text/extraction"}, endpoint: server.URL, client: server.Client()}
	input := botModelInput{State: botState{Intent: "intent_booking_create"}}
	if _, _, err := model.Extract(context.Background(), botBranchInstruction, input); err == nil {
		t.Fatal("normalizer accepted a field that could reclassify the scenario")
	}
}

func TestNormalizationCorrectsAnInvalidFormatOnce(t *testing.T) {
	for _, correct := range []bool{false, true} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var request struct {
				ResponseFormat struct {
					Type       string
					JSONSchema struct {
						Strict bool
						Schema struct {
							Properties map[string]struct{ Type string }
						}
					} `json:"json_schema"`
				} `json:"response_format"`
				Messages []struct{ Content string }
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
				t.Error("invalid outgoing request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			schema := request.ResponseFormat.JSONSchema
			if request.ResponseFormat.Type != "json_schema" || !schema.Strict || schema.Schema.Properties["DateFrom"].Type != "string" ||
				schema.Schema.Properties["After"].Type != "string" {
				t.Error("normalizer request did not include strict date and time field types")
			}
			reply := `{"Date":"2026-12-23","After":true}`
			if calls == 2 {
				if !strings.Contains(request.Messages[0].Content, "Use string for After.") {
					t.Error("correction instruction missing")
				}
				if correct {
					reply = fullContractReply(t, request.Messages[0].Content, `{"DateFrom":"2026-12-24","After":""}`)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]string{"content": reply}}},
				"usage":   map[string]any{"completion_tokens": 10},
			})
		}))
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn})
		model := polzaModel{config: botModelConfig{Extraction: "text/extraction"}, endpoint: server.URL, client: server.Client(), profiles: map[string]func() polzaSchemaMode{"text/extraction": func() polzaSchemaMode { return polzaSchemaMode{strict: true} }}}
		got, usage, err := model.Extract(ctx, botBranchInstruction, botModelInput{})
		server.Close()
		if calls != 2 || len(turn.Events) != 2 || turn.Events[1].Attempt != 2 || usage.OutputTokens != 20 {
			t.Fatalf("calls=%d events=%+v usage=%+v", calls, turn.Events, usage)
		}
		if correct && (err != nil || got.DateFrom != "2026-12-24" || got.Date != "") {
			t.Fatalf("invalid corrected result: got=%+v err=%v", got, err)
		}
		if !correct && err == nil {
			t.Fatal("invalid result accepted after the correction attempt")
		}
	}
}

func TestSpecRequiresOfferRecheckSafetyFacts(t *testing.T) {
	source := activeSpecBundle.Sources[transitionSpecPath]
	for _, required := range []string{"explicit_confirmation, ", "offer_fresh, "} {
		if !strings.Contains(source, required) {
			t.Fatalf("expected fact %q in source", required)
		}
		if _, err := loadBookingDecisions(strings.Replace(source, required, "", 1)); err == nil {
			t.Fatalf("accepted removal of required fact %q", required)
		}
	}
	facts := map[string]bool{"explicit_confirmation": true, "no_new_time": true,
		"selected_slot_present": true, "offer_present": true, "awaiting_confirmation": true, "same_offer": true}
	rules := activeSpecBundle.bookingDecisions["before_confirmation"]
	if got := selectBookingDecision(rules, facts).Action; got != "recheck_slot" {
		t.Fatalf("valid confirmation selected %q", got)
	}
	facts["same_offer"] = false
	if got := selectBookingDecision(rules, facts).Action; got != "search_slots" {
		t.Fatalf("superseded confirmation selected %q", got)
	}
}

func TestConsultationSpecRequiresOnlyRequestedFacts(t *testing.T) {
	rules := activeSpecBundle.bookingDecisions["consultation_facts"]
	facts := map[string]bool{"price_missing": true, "duration_requested": true}
	if got := selectBookingDecision(rules, facts).Action; got != "answer_service_information" {
		t.Fatalf("duration-only request selected %q", got)
	}
	facts["price_requested"] = true
	if got := selectBookingDecision(rules, facts).Action; got != "handoff" {
		t.Fatalf("missing requested price selected %q", got)
	}
}

func TestAppointmentPolicyChecksScopeBeforeLookup(t *testing.T) {
	rules := activeSpecBundle.bookingDecisions["appointment_lookup_scope"]
	facts := map[string]bool{"lookup_mode_unsupported": true, "identity_missing": true}
	if got := selectBookingDecision(rules, facts).Action; got != "handoff" {
		t.Fatalf("unsupported request selected %q", got)
	}
	facts["lookup_mode_unsupported"] = false
	if got := selectBookingDecision(rules, facts).Action; got != "ask_appointment_phone" {
		t.Fatalf("missing identity selected %q", got)
	}
	rules = activeSpecBundle.bookingDecisions["replacement_search"]
	if got := selectBookingDecision(rules, map[string]bool{"service_scope_missing": true}).Action; got != "keep_handoff" {
		t.Fatalf("missing service selected %q", got)
	}
}

// Fill omitted fields in positive provider fixtures from the actual output example.
// Negative tests intentionally bypass this helper.
func fullContractReply(t *testing.T, instruction, reply string) string {
	t.Helper()
	_, example, ok := strings.Cut(instruction, (botPrompt("example_prefix") + " "))
	fields := map[string]json.RawMessage{}
	if !ok || json.Unmarshal([]byte(example), &fields) != nil || json.Unmarshal([]byte(reply), &fields) != nil {
		t.Error("missing or malformed stage example or fixture")
		return reply
	}
	body, err := json.Marshal(fields)
	if err != nil {
		t.Error(err)
	}
	return string(body)
}

func TestBotContractStrictValidation(t *testing.T) {
	for _, bad := range []string{
		"{}", "null", "[]", "{\"ServiceID\":null}", "{\"serviceid\":1}", "{\"ServiceID\":1,\"ServiceID\":2}",
		"{\"ServiceID\":1,\"\\u0053erviceID\":1}", "{\"ServiceID\":1.0}", "{\"ServiceID\":1,\"Extra\":1}",
		"{\"ServiceID\":9223372036854775808}", "{\"ServiceID\":\"1\"}", "{\"ServiceID\":0} trailing",
	} {
		dest := struct{ ServiceID int64 }{77}
		if makeBotContract(&dest).decode(bad, &dest) == nil || dest.ServiceID != 77 {
			t.Fatalf("invalid result was accepted or applied: %s", bad)
		}
	}
	var result struct {
		BranchIDs []int64
		After     string
	}
	for _, bad := range []string{"{\"BranchIDs\":[null],\"After\":\"14:00\"}", "{\"BranchIDs\":null,\"After\":\"\"}", "{\"BranchIDs\":[1],\"After\":\"2:00\"}", "{\"BranchIDs\":[\"1\"],\"After\":\"\"}"} {
		if makeBotContract(&result).decode(bad, &result) == nil {
			t.Fatal("invalid array or clock accepted")
		}
	}
}

func TestServicePreambleSingleAttempt(t *testing.T) {
	const object = `{"MatchStatus":"exact","ServiceID":42,"CandidateIDs":[],"RelatedServiceIDs":[],"MissingParameters":[],"MismatchReason":""}`
	for _, reply := range []string{
		"Подходит услуга. " + object,
		"Выбор по каталогу.\n\n" + object,
		"```json\n" + object + "\n```",
		"Результат:\r\n```\r\n" + object + "\r\n```",
	} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]string{"content": reply}, "finish_reason": "stop"}},
				"usage":   map[string]any{"completion_tokens": 113},
			})
		}))
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: true})
		m := polzaModel{config: botModelConfig{Extraction: "test"}, client: server.Client(), endpoint: server.URL}
		input := botModelInput{Services: []BookingService{{ID: 42, Name: "Стрижка"}}}
		d, usage, err := m.Extract(ctx, botServiceInstruction, input)
		server.Close()
		if err != nil || d.ServiceID != 42 || calls != 1 || usage.OutputTokens != 113 || len(turn.Events) != 1 ||
			turn.Events[0].Result != "ok" || !strings.Contains(turn.Events[0].Detail, "JSON") {
			t.Fatalf("unexpected response: id=%d calls=%d err=%v events=%v", d.ServiceID, calls, err, turn.Events)
		}
		d.Intent = "intent_booking_create"
		if botValidate(input, d) != nil || botValidate(botModelInput{}, d) == nil {
			t.Fatal("catalog check lost")
		}
	}
}

func TestRejectAmbiguousModelEnvelope(t *testing.T) {
	const object = `{"ServiceID":42}`
	for _, text := range []string{
		"Ответ: " + object + object, "Ответ: [" + object + "]", "Ответ: " + object + " хвост",
		"```json\n" + object, "Ответ: " + object + "\n```", "Ответ: {" + object,
		"Ответ: " + `{"ServiceID":42,"ServiceID":1}`, "Ответ: " + `{"ServiceID":"42"}`,
		"Ответ: " + `{"ServiceID":42,"Other":true}`,
	} {
		dest := struct{ ServiceID int64 }{77}
		if makeBotContract(&dest).decode(modelReplyObject(text), &dest) == nil || dest.ServiceID != 77 {
			t.Fatal("invalid reply applied")
		}
	}
}

func TestBotServiceTraceContractAndCorrection(t *testing.T) {
	for _, debug := range []bool{false, true} {
		var calls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			var req struct{ Messages []struct{ Content string } }
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
				t.Error("invalid request")
				w.WriteHeader(400)
				return
			}
			instruction := req.Messages[0].Content
			if !strings.Contains(instruction, (botPrompt("example_prefix")+" ")+`{"CandidateIDs":[],"MatchStatus":"","MismatchReason":"","MissingParameters":[],"RelatedServiceIDs":[],"ServiceID":0}`) || strings.Contains(instruction, "DateFrom") || strings.Contains(req.Messages[1].Content, "DateFrom") {
				t.Error("wrong service contract or context")
			}
			response := "Два варианта. {\"ServiceID\":0} {\"ServiceID\":1}"
			if calls > 1 {
				if !strings.Contains(instruction, "without a preamble") {
					t.Error("missing targeted correction")
				}
				response = "{\"ServiceID\":8009810,\"BranchID\":1,\"DateFrom\":\"2026-12-14\",\"user@example.org\":true}"
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": response}}}})
		}))
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: debug})
		m := polzaModel{config: botModelConfig{Extraction: "test"}, client: server.Client(), endpoint: server.URL}
		d, _, err := m.Extract(ctx, botServiceInstruction, botModelInput{Message: "в сакко", State: botState{DateFrom: "2026-12-14", RequestedService: "стрижка"}})
		server.Close()
		if !errors.Is(err, errStructuredModelReply) || d.ServiceID != 0 || calls != 2 || len(turn.Events) != 2 || turn.Events[0].Result == "ok" || turn.Events[1].Result == "ok" {
			t.Fatal("invalid response applied, retry or error event missing")
		}
		if !debug {
			if len(turn.Payloads) != 0 {
				t.Fatal("debug disabled")
			}
			continue
		}
		if len(turn.Payloads) != 2 {
			t.Fatal("expected details of both attempts")
		}
		p := turn.Payloads[1]
		if !strings.Contains(turn.Payloads[0].FormatIssue, "перед JSON") || p.ExpectedFields != "CandidateIDs, MatchStatus, MismatchReason, MissingParameters, RelatedServiceIDs, ServiceID" || !strings.Contains(p.FormatIssue, "Лишние") || !strings.Contains(p.UnexpectedFields, "BranchID, DateFrom") || strings.Contains(p.UnexpectedFields, "user") || p.SchemaMode == "" {
			t.Fatal("unsafe or incomplete format diagnostics")
		}
	}
}

func TestPolzaSchemaProfile(t *testing.T) {
	for _, tc := range []struct {
		json         string
		strict, omit bool
	}{
		{"{\"data\":{\"top_provider\":{\"capabilities\":{\"json_schema_strict\":{\"status\":\"supported\"}}}}}", true, false},
		{"{\"top_provider\":{\"supported_parameters\":[\"structured_outputs\",\"response_format\"]}}", true, false},
		{"{\"top_provider\":{\"supported_parameters\":[\"structured_outputs\",\"response_format\"],\"capabilities\":{\"json_schema_strict\":{\"status\":\"rejected\"}}}}", false, false},
		{"{\"top_provider\":{\"capabilities\":{\"json_object\":{\"status\":\"ignored\"}}}}", false, true},
		{"{\"top_provider\":{\"supported_parameters\":[\"response_format\"]}}", false, false},
	} {
		client := &http.Client{Transport: attemptTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.json))}, nil
		})}
		mode, err := polzaSchemaProfile(context.Background(), client, "model/name", "token")
		if err != nil || mode.strict != tc.strict || mode.omit != tc.omit || mode.label() == "" {
			t.Fatalf("profile %q: %+v %v", tc.json, mode, err)
		}
	}
}

func TestPolzaSchemaEachStage(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Messages []struct{ Content string }
			Format   struct {
				Type    string
				Wrapper struct {
					Strict bool
					Schema struct {
						Required   []string
						Additional *bool `json:"additionalProperties"`
						Properties map[string]struct {
							Type  string
							Items struct{ Type string }
						}
					}
				} `json:"json_schema"`
			} `json:"response_format"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
			w.WriteHeader(400)
			t.Error("malformed request")
			return
		}
		schema := req.Format.Wrapper.Schema
		if req.Format.Type != "json_schema" || !req.Format.Wrapper.Strict || schema.Additional == nil || *schema.Additional || len(schema.Required) == 0 || len(schema.Required) != len(schema.Properties) {
			t.Error("incomplete strict schema")
		}
		if p, ok := schema.Properties["Secondary"]; ok && p.Items.Type != "string" {
			t.Error("router secondary must contain strings")
		}
		if p, ok := schema.Properties["Clarify"]; ok && p.Type != "boolean" {
			t.Error("advice must be boolean")
		}
		reply := fullContractReply(t, req.Messages[0].Content, "{}")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
	}))
	defer server.Close()
	m := polzaModel{client: server.Client(), endpoint: server.URL, config: botModelConfig{Router: "m", Extraction: "m", Orchestrator: "m", UX: "m"}, profiles: map[string]func() polzaSchemaMode{"m": func() polzaSchemaMode { return polzaSchemaMode{strict: true} }}}
	ctx := context.Background()
	if _, _, err := m.Route(ctx, botPrompt("router"), botModelInput{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Clarify(ctx, botDecision{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Draft(ctx, botDraftInput{}); err != nil {
		t.Fatal(err)
	}
	stages := []string{botPromoInstruction, "prepare_cancel", "prepare_reschedule", botAppointmentInstruction, botComplaintInstruction, botServiceInformationInstruction, botBranchInformationInstruction, botBranchInstruction, botServiceInstruction, botTimingInstruction}
	for _, stage := range stages {
		if _, _, err := m.Extract(ctx, stage, botModelInput{}); err != nil {
			t.Fatal(stage, err)
		}
	}
	if calls != len(stages)+3 {
		t.Fatalf("expected exactly one call per valid stage, got %d", calls)
	}
}

func TestNestedBotContract(t *testing.T) {
	type record struct {
		Variant      struct{ Dates []BookingDateRange }
		Alternatives []BookingAlternative
	}
	var output record
	c := makeBotContract(&output)
	valid := `{"Variant":{"Dates":[{"From":"2026-12-17","To":"2026-12-17"}]},"Alternatives":[]}`
	if issue := c.decode(valid, &output); issue != nil || len(output.Variant.Dates) != 1 {
		t.Fatal(issue)
	}
	for _, test := range []struct{ fragment, replacement, path string }{
		{`"From":"2026-12-17"`, `"From":"2026-12-17","From":""`, "Variant.Dates[0].From"},
		{`"To":"2026-12-17"`, `"To":"2026-02-29"`, "Variant.Dates[0].To"},
		{`,"To":"2026-12-17"`, "", "Variant.Dates[0].To"},
		{`"To":"2026-12-17"`, `"To":null`, "Variant.Dates[0].To"},
		{`"To":"2026-12-17"`, `"To":"", "private@example.org":true`, "Variant.Dates[0]"},
		{`"Alternatives":[]`, `"Alternatives":[null]`, "Alternatives[0]"},
		{`"Alternatives":[]`, `"Alternatives":[{"TimeWindows":[{"From":"9:00"}]}]`, "Alternatives[0].TimeWindows[0].From"},
		{`"Alternatives":[]`, `"Alternatives":[{"ExcludedDates":["2026-13-01"]}]`, "Alternatives[0].ExcludedDates[0]"},
	} {
		body := strings.Replace(valid, test.fragment, test.replacement, 1)
		output.Variant.Dates[0].From = "untouched"
		issue := c.decode(body, &output)
		if issue == nil || !strings.Contains(issue.reason, test.path) || strings.Contains(issue.reason+issue.correction+strings.Join(issue.extra, ""), "private") || output.Variant.Dates[0].From != "untouched" {
			t.Fatalf("bad nested validation for %s: %+v", test.path, issue)
		}
	}
	schema := c.property()
	var inspect func(map[string]any)
	inspect = func(obj map[string]any) {
		switch obj["type"] {
		case "array":
			inspect(obj["items"].(map[string]any))
		case "object":
			fields := obj["properties"].(map[string]any)
			if obj["additionalProperties"] != false || len(fields) != len(obj["required"].([]string)) {
				t.Fatal("schema permits unknown/missing nested fields")
			}
			for k, v := range fields {
				if strings.HasSuffix(k, "MasterIDs") {
					t.Fatal("branch contract must not accept private IDs")
				}
				inspect(v.(map[string]any))
			}
		}
	}
	inspect(schema)
}

func TestBotAlternativeScopeAndTransfer(t *testing.T) {
	in := botModelInput{State: botState{Alternatives: []BookingAlternative{{
		BranchIDs: []int64{7}, MasterIDs: []int64{999}, MasterNames: []string{"Анна"},
		DateRanges:  []BookingDateRange{{From: "2026-12-15", To: "2026-12-15"}, {From: "2026-12-17", To: "2026-12-17"}},
		TimeWindows: []BookingTimeWindow{{From: "14:00", FromExclusive: true}},
	}}}}
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
			w.WriteHeader(400)
			return
		}
		instruction, payload := req.Messages[0].Content, req.Messages[1].Content
		var input map[string]json.RawMessage
		if json.Unmarshal([]byte(payload), &input) != nil {
			t.Error("bad input")
		}
		reply := "{}"
		if strings.HasPrefix(instruction, botPrompt(botBranchInstruction)) {
			saved := string(input["Alternatives"])
			if !strings.Contains(saved, "Анна") || strings.Contains(saved, "MasterIDs") || strings.Contains(saved, "null") || !strings.Contains(saved, `"PreferredBranchIDs":[]`) {
				t.Error("invalid serialized alternatives")
			}
			reply = `{"Alternatives":` + saved + `}`
		} else if input["Alternatives"] != nil || strings.Contains(instruction, "ClearAlternatives") {
			t.Error("branch constraints leaked into another scope")
		}
		reply = fullContractReply(t, instruction, reply)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
	}))
	defer server.Close()
	m := polzaModel{config: botModelConfig{Extraction: "test"}, client: server.Client(), endpoint: server.URL}
	d, _, err := m.Extract(ctx, botBranchInstruction, in)
	if err != nil || len(d.Alternatives) != 1 || len(d.Alternatives[0].DateRanges) != 2 || len(d.Alternatives[0].MasterIDs) != 0 || !d.Alternatives[0].TimeWindows[0].FromExclusive {
		t.Fatalf("lost alternatives: %+v %v", d, err)
	}
	if _, _, err = m.Extract(ctx, botTimingInstruction, in); err != nil {
		t.Fatal(err)
	}
}

func TestBranchRepeatedField(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	for _, tc := range []struct {
		name, duplicate string
		limit, calls    int
	}{
		{"same flag", `"BranchUnclear":false`, 1, 1},
		{"same text", `"Wishes":""`, 1, 1},
		{"different", `"BranchUnclear":true`, 1, 2},
		{"array", `"BranchIDs":[]`, 1, 2},
		{"extra", `"BranchUnclear":false,"BadKey":false`, 1, 2},
		{"multiple", `"BranchUnclear":false,"ClearWishes":false`, 1, 2},
		{"disabled", `"BranchUnclear":false`, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activeSpecBundle = previous
			if tc.limit == 0 {
				sources := maps.Clone(previous.Sources)
				setSpecTestValue(t, sources, "specs/core/orchestrator.yaml", 0, "bot_model_limits", "normalization_identical_repeats")
				bundle, err := compileSpecBundle(specBundle{Sources: sources})
				if err != nil {
					t.Fatal(err)
				}
				activeSpecBundle = bundle
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var req struct{ Messages []struct{ Content string } }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
					t.Error("bad request")
					return
				}
				prompt := req.Messages[0].Content
				_, shape, _ := strings.Cut(prompt, botPrompt("example_prefix")+" ")
				if !strings.HasPrefix(shape, `{"After":`) || !strings.Contains(prompt, botPrompt("output_contract")+" {After (") {
					t.Error("branch template and required fields disagree")
				}
				reply := fullContractReply(t, prompt, "{}")
				if calls == 1 {
					reply = strings.TrimSuffix(reply, "}") + "," + tc.duplicate + "}"
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
			}))
			defer server.Close()
			turn := botTurn{}
			ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: true})
			m := polzaModel{config: botModelConfig{Extraction: "test"}, client: server.Client(), endpoint: server.URL}
			d, _, err := m.Extract(ctx, botBranchInstruction, botModelInput{})
			if err != nil || d.BranchUnclear || calls != tc.calls || len(turn.Events) != tc.calls {
				t.Fatalf("calls=%d err=%v events=%v", calls, err, turn.Events)
			}
			if tc.calls == 1 && (turn.Events[0].Result != "ok" || turn.Payloads[0].FormatIssue == "") {
				t.Fatal("local repair missing from debug")
			}
		})
	}
}
