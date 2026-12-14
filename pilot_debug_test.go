package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPilotDebugGroupsCallsWithOutcomesAndPayloads(t *testing.T) {
	turn := pilotTurn{
		TraceID: "preview",
		Events: []pilotEvent{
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
		Payloads: []pilotPayload{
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
			Turn  pilotTurn
			Debug bool
		}{"", turn, true}, "router-response"},
		{"pilot.html", pilotPage{ID: "preview", Turns: []pilotTurn{turn}}, `data-trace-payload="11"`},
	} {
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, template.name, template.data); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if strings.Count(body, "<strong>Определить цель обращения</strong>") != 1 || !strings.Contains(body, "История параметров") ||
			!strings.Contains(body, template.want) || strings.Contains(body, "Данные модели · шаг") {
			t.Fatalf("unexpected debug markup for %s", template.name)
		}
	}
}

func TestTraceProviderFailureAndIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"bad format user@domain.org +7 999 123 45 67","api_key":"other-secret","authorization":"Bearer my-secret","created":1700000000}`))
	}))
	defer server.Close()
	for _, debug := range []bool{false, true} {
		turn := pilotTurn{}
		ctx := context.WithValue(context.Background(), pilotTraceContextKey{}, &pilotTrace{turn: &turn, debug: debug})
		m := polzaModel{config: pilotModelConfig{Router: "test/model"}, token: "my-secret", endpoint: server.URL, client: server.Client()}
		_, _, err := m.Draft(ctx, pilotDraftInput{Action: "clarify_intent"})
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
		if !json.Valid([]byte(body)) || !strings.Contains(body, "bad format") || !strings.Contains(body, "1700000000") || strings.Contains(body, "secret") || strings.Contains(body, "999") || strings.Contains(body, "@") {
			t.Fatal("unsafe or malformed provider payload")
		}
	}
}

func TestTraceCallAssociationAcrossDecision(t *testing.T) {
	turn := pilotTurn{}
	tr := pilotTrace{turn: &turn, debug: true}
	tr.append(pilotEvent{Component: "Нормализация", Attempt: 1, Model: "model"}, "req", "resp")
	turn.Events = append(turn.Events, pilotEvent{Component: "orchestrator-route", Checkpoint: "day_reference"})
	tr.outcome()
	turn.Events = append(turn.Events, pilotEvent{Component: "booking-extraction"})
	tr.outcome()
	rows := turn.DebugRows()
	if len(rows) != 2 || len(rows[0].Calls) != 0 || len(rows[1].Calls) != 1 || rows[1].Calls[0].Payload.Response != "resp" {
		t.Fatal("wrong parent")
	}
}
