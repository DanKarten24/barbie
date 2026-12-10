package main

import (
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
		{"pilot.html", pilotPage{ID: "preview", Turns: []pilotTurn{turn}}, "event=11"},
	} {
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, template.name, template.data); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if strings.Count(body, "<summary><strong>Router · Новая запись</strong></summary>") != 1 ||
			!strings.Contains(body, template.want) || strings.Contains(body, "Данные модели · шаг") {
			t.Fatalf("unexpected debug markup for %s", template.name)
		}
	}
}
