package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestBotDebugGroupsCallsWithOutcomesAndPayloads(t *testing.T) {
	turn := botTurn{
		TraceID: "preview",
		Intent: "intent_booking_create",
		State: botState{RequestedService: "наращивание ресниц", Nearest: true},
		Events: []botEvent{
			{Component: "Router", Attempt: 1, HTTPStatus: 503, Reason: "Polza.ai · chat/completions", HasPayload: true},
			{Component: "Router", Attempt: 2, HTTPStatus: 200, Reason: "Polza.ai · chat/completions", HasPayload: true},
			{Component: "router", Result: "ok", Reason: "intent_booking_create"},
			{Component: "YCLIENTS", HTTPStatus: 200, Reason: "eligible_branches"},
			{Component: "branch-directory-read", Result: "ok", Reason: "tenant_catalog"},
			{Component: "Нормализация", Attempt: 1, HTTPStatus: 200},
			{Component: "booking-extraction", Result: "ok", Reason: "intent_booking_create"},
			{Component: "Нормализация", Attempt: 1, HTTPStatus: 200},
			{Component: "booking-extraction", Result: "ok", Reason: "intent_booking_create"},
			{Component: "Orchestrator · проверка неоднозначности", Attempt: 1, HTTPStatus: 200},
			{Component: "orchestrator", Result: "draft_only"},
			{Component: "Conversation UX", Attempt: 1, HTTPStatus: 200, HasPayload: true},
			{Component: "conversation-ux", Result: "ok", Reason: "ask_branch"},
		},
		Payloads: []botPayload{
			{Event: 0, Request: "first-attempt"},
			{Event: 1, Response: "router-response"},
			{Event: 11, Response: "ux-response"},
		},
	}

	rows := turn.DebugRows()
	if len(rows) != 7 {
		t.Fatalf("got %d rows, want 7", len(rows))
	}
	if rows[0].Heading() != "Router · Новая запись" || len(rows[0].Calls) != 2 ||
		rows[0].Calls[0].Payload.Request != "first-attempt" || rows[0].Calls[1].Payload.Response != "router-response" {
		t.Fatalf("unexpected router row: %+v", rows[0])
	}
	if rows[1].Heading() != "YCLIENTS · Получили список филиалов этой сети" ||
		rows[6].Heading() != "Conversation UX · Уточнить филиал" || rows[6].Calls[0].Index != 11 {
		t.Fatalf("unexpected YCLIENTS or UX rows: %+v / %+v", rows[1], rows[6])
	}

	if !rows[0].StartedByOrchestrator() || !rows[1].StartedByOrchestrator() || !rows[4].StartedByOrchestrator() ||
		rows[5].StartedByOrchestrator() || !strings.HasPrefix(rows[4].Heading(), "Модель проверки неоднозначности · ") {
		t.Fatalf("unexpected stage ownership: %+v", rows)
	}

	for _, template := range []struct {
		name string
		data any
		want string
	}{
		{"dialog-preview", struct {
			Error string
			Turn  botTurn
			Debug   bool
			Through int64
		}{"", turn, true, 1}, "router-response"},
		{"bot.html", botPage{ID: "preview", Turns: []botTurn{turn}}, `data-trace-payload="11"`},
	} {
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, template.name, template.data); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if strings.Count(body, "<strong>Определить цель обращения</strong>") != 1 || strings.Contains(body, "История параметров") ||
			!strings.Contains(body, "Что понял бот") || !strings.Contains(body, "<dd>наращивание ресниц</dd>") ||
			!strings.Contains(body, "<dd>Ближайшая</dd>") ||
			!strings.Contains(body, template.want) || strings.Contains(body, "Данные модели · шаг") {
			t.Fatalf("unexpected debug markup for %s", template.name)
		}
	}
}

func TestDebugOverviewUsesFinalValues(t *testing.T) {
	turn := botTurn{Intent: "intent_booking_create", DebugBranches: []string{"Barbie Studio на Гоголя 33", "Сакко 16"}}
	turn.State.RequestedService = "стрижка"
	turn.State.Service = BookingService{ID: 42, Name: "Женская стрижка"}
	turn.State.RequestedMaster = "Ольга Ф."
	turn.State.DateFrom, turn.State.DateTo = "2026-12-15", "2026-12-19"
	turn.State.After, turn.State.AfterExclusive = "14:00", true
	want := []overviewField{{"Цель", "Новая запись"}, {"Услуга", "Женская стрижка"}, {"Филиал", "Гоголя 33, Сакко 16"},
		{"Мастер", "Ольга Ф."}, {"Дата", "15 декабря — 19 декабря"}, {"Время", "После 14:00"}}
	if got := turn.DebugOverview(); !slices.Equal(got, want) {
		t.Fatalf("overview: %+v", got)
	}
	turn.Intent = "intent_appointment_check"
	if got := turn.DebugOverview(); len(got) != 1 || got[0].Value != "Проверка записи" {
		t.Fatalf("leaked previous booking: %+v", got)
	}
}

func TestTraceProviderFailureAndIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"bad format user@domain.org +7 999 123 45 67","api_key":"other-secret","authorization":"Bearer my-secret","created":1700000000}`))
	}))
	defer server.Close()
	for _, debug := range []bool{false, true} {
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: debug})
		m := polzaModel{config: botModelConfig{UX: "test/model"}, token: "my-secret", endpoint: server.URL, client: server.Client()}
		_, _, err := m.Draft(ctx, botDraftInput{Action: "clarify_intent"})
		if err == nil || len(turn.Events) != 1 || turn.Events[0].HTTPStatus != 400 || turn.Events[0].Result == "ok" {
			t.Fatal("missing error event")
		}
		journal, _ := json.Marshal(turn)
		if strings.Contains(string(journal), "bad format") || strings.Contains(string(journal), "secret") {
			t.Fatal("provider details leaked into turn")
		}
		if !debug {
			if len(turn.Payloads) != 0 {
				t.Fatal("debug disabled")
			}
			continue
		}
		body := turn.Payloads[0].ProviderResponse
		if !json.Valid([]byte(body)) || !strings.Contains(body, "bad format") || !strings.Contains(body, "1700000000") || strings.Contains(body, "secret") || !strings.Contains(body, "+7 999 123 45 67") || !strings.Contains(body, "user@domain.org") {
			t.Fatal("unsafe or malformed provider payload")
		}
	}
}

func TestTraceCallAssociationAcrossDecision(t *testing.T) {
	turn := botTurn{}
	tr := botTrace{turn: &turn, debug: true}
	tr.append(botEvent{Component: "Нормализация", Attempt: 1, Model: "model"}, "req", "resp")
	turn.Events = append(turn.Events, botEvent{Component: "orchestrator-route", Checkpoint: "day_reference"})
	tr.outcome()
	turn.Events = append(turn.Events, botEvent{Component: "booking-extraction"})
	tr.outcome()
	rows := turn.DebugRows()
	if len(rows) != 2 || len(rows[0].Calls) != 0 || len(rows[1].Calls) != 1 || rows[1].Calls[0].Payload.Response != "resp" {
		t.Fatal("wrong parent")
	}
}

func TestDebugFindingsRecoveryAndHandoff(t *testing.T) {
	turn := botTurn{
		TraceID: "demo",
		Events: []botEvent{
			{StepID: 1, ParentStepID: 3, Component: "Нормализация", Attempt: 1, Model: "test", Result: errStructuredModelReply.Error(), HTTPStatus: 200, HasPayload: true},
			{StepID: 2, ParentStepID: 3, Component: "Нормализация", Attempt: 2, Model: "test", Result: errStructuredModelReply.Error(), HTTPStatus: 200, HasPayload: true},
			{StepID: 3, Component: "booking-extraction", Reason: "service_output_invalid", Result: "error", Detail: "service_parameters_checked · model_output_structure_invalid"},
			{StepID: 4, Component: "orchestrator-route", Reason: "ask_service", Result: "ok", Detail: draftFailureActionsRuleID + ".service_output_invalid = ask_service"},
		},
		Payloads: []botPayload{
			{Event: 0, FormatIssue: "Текст перед JSON", ExpectedFields: "ServiceID", SchemaMode: "json_object · проверка в Go"},
			{Event: 1, FormatIssue: "Лишние поля", ExpectedFields: "ServiceID", UnexpectedFields: "BranchID, Date, <untrusted>", SchemaMode: "json_schema · строгая схема провайдера"},
		},
	}
	findings := turn.DebugFindings(turn.DebugRows())
	if len(findings) != 1 || findings[0].Heading != "Как обработана ошибка" || len(findings[0].Attempts) != 2 || findings[0].Action != "Уточнить услугу" || findings[0].Step.OperationLabel() != "Сопоставить услугу с каталогом" {
		t.Fatalf("wrong recovery diagnosis: %+v", findings)
	}
	saved, err := json.Marshal(turn)
	if err != nil || strings.Contains(string(saved), "untrusted") || strings.Contains(string(saved), "ExpectedFields") || strings.Contains(string(saved), "FormatIssue") {
		t.Fatal("diagnostics leaked to the permanent journal")
	}
	var history botTurn
	if err = json.Unmarshal(saved, &history); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		data   any
		inline bool
	}{
		{"bot.html", botPage{ID: "demo", Turns: []botTurn{history}}, false},
		{"dialog-preview", struct {
			Error string
			Turn  botTurn
			Debug   bool
			Through int64
		}{"", turn, true, 1}, true},
	} {
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, tc.name, tc.data); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		for _, text := range []string{"Как обработана ошибка", "Уточнить услугу", "service_output_invalid = ask_service", "data-trace-diagnosis=\"1\"", "data-trace-select=\"2\""} {
			if !strings.Contains(body, text) {
				t.Fatalf("missing %s in %s", text, tc.name)
			}
		}
		if strings.Contains(body, "<untrusted>") || strings.Contains(body, "&lt;untrusted&gt;") != tc.inline || strings.Contains(body, "строгая схема провайдера") != tc.inline {
			t.Fatalf("unsafe or missing data in %s", tc.name)
		}
	}
	// The same failure in an older deployment may have selected handoff.
	history.Events[3].Reason = "handoff"
	history.Events[3].Detail = draftFailureActionsRuleID + ".normalization_unavailable = handoff"
	history.Events = append(history.Events, botEvent{Component: "handoff", Result: "requested", Reason: "normalization_unavailable"})
	history.State.Handoff = &botHandoff{Reason: "normalization_unavailable"}
	findings = history.DebugFindings(history.DebugRows())
	if len(findings) != 1 || findings[0].Heading != "Причина передачи оператору" || findings[0].Action != "Передать оператору" || !strings.Contains(findings[0].Rule, "normalization_unavailable") {
		t.Fatalf("historical rule lost: %+v", findings)
	}
}

func TestDebugFindingsSeparateSuccessfulRetryFromBusinessHandoff(t *testing.T) {
	turn := botTurn{State: botState{Handoff: &botHandoff{Reason: "intent_complaint_postservice"}}, Events: []botEvent{
		{StepID: 1, ParentStepID: 3, Component: "Router", Attempt: 1, Result: errStructuredModelReply.Error()},
		{StepID: 2, ParentStepID: 3, Component: "Router", Attempt: 2, Result: "ok"},
		{StepID: 3, Component: "router", Reason: "intent_complaint_postservice", Result: "ok"},
		{StepID: 4, Component: "orchestrator-route", Checkpoint: "complaint_triage", Reason: "handoff", Detail: "complaint_triage · urgent"},
		{StepID: 5, Component: "orchestrator-dispatch"},
		{StepID: 6, Component: "handoff", Reason: "intent_complaint_postservice", Result: "requested"},
	}}
	findings := turn.DebugFindings(turn.DebugRows())
	if len(findings) != 2 || !findings[0].Recovered || findings[0].Rule != "" || findings[1].Rule != "complaint_triage · urgent" || findings[1].Recovered {
		t.Fatalf("mixed causes: %+v", findings)
	}
	if turn.HandoffRule() != findings[1].Rule || turn.HandoffReason() != findings[1].Cause {
		t.Fatal("operator panel did not use the handoff finding")
	}
}
