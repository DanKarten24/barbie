package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type pilotTraceContextKey struct{}

type pilotPayload struct {
	FormatIssue      string `json:",omitempty"`
	ExpectedFields   string `json:",omitempty"`
	UnexpectedFields string `json:",omitempty"`
	SchemaMode       string `json:",omitempty"`
	Event            int
	Request          string
	Response         string
	ProviderResponse string `json:",omitempty"`
	Input            string `json:",omitempty"`
	Output           string `json:",omitempty"`
	Changes          string `json:",omitempty"`
	Rule             string `json:",omitempty"`
}

type pilotTrace struct {
	branches []BookingBranch
	turn     *pilotTurn
	debug    bool
	last     map[string]any
	pending  []int
	purpose  string
}

func pilotDebugEnabled(ctx context.Context, db *sql.DB, tenantID int64) (bool, error) {
	var enabled bool
	err := db.QueryRowContext(ctx, "SELECT enabled FROM tenant_debug_settings WHERE tenant_id=$1", tenantID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

func savePilotDebugSetting(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if r.ParseForm() != nil {
			panelError(w, "Некорректная форма", 400)
			return
		}
		value := r.PostForm.Get("enabled")
		if value != "1" && value != "0" {
			panelError(w, "Выберите режим Debug", 400)
			return
		}
		_, err := db.ExecContext(r.Context(), `
			INSERT INTO tenant_debug_settings(tenant_id,enabled,changed_by) VALUES ($1,$2,$3)
			ON CONFLICT (tenant_id) DO UPDATE SET enabled=EXCLUDED.enabled,changed_by=EXCLUDED.changed_by,changed_at=now()
		`, current.ID, value == "1", user.Login)
		if err != nil {
			panelError(w, "Настройка Debug недоступна", 503)
			return
		}
		slog.InfoContext(r.Context(), "pilot debug setting changed", "tenant_id", current.ID, "enabled", value == "1")
		http.Redirect(w, r, "/settings?saved=1#debug", http.StatusSeeOther)
	}
}

func (t *pilotTrace) append(event pilotEvent, request, response string) {
	index := len(t.turn.Events)
	event.StepID = index + 1
	t.turn.Events = append(t.turn.Events, event)
	t.pending = append(t.pending, index)
	if t.debug && (request != "" || response != "") {
		p := t.payload(index)
		p.Request, p.Response = limitDebugText(request), limitDebugText(response)
	}
}

var debugCredentials = regexp.MustCompile(`(?i)("?(?:api[_-]?key|authorization|access[_-]?token|password|secret|user[_-]?token)"?\s*[:=]\s*"?|bearer\s+)(?:bearer\s+)?[^"\s,}]+`)
var debugString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

func redactModelDebug(value, token string) string {
	if token != "" {
		value = strings.ReplaceAll(value, token, "[redacted]")
	}
	value = debugCredentials.ReplaceAllString(value, "${1}[redacted]")
	if json.Valid([]byte(value)) {
		return debugString.ReplaceAllStringFunc(value, modelText)
	}
	return modelText(value)
}

func showPilotPayload(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		id := r.URL.Query().Get("id")
		version, versionErr := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		index, indexErr := strconv.Atoi(r.URL.Query().Get("event"))
		if !validPilotID(id) || versionErr != nil || version < 1 || indexErr != nil || index < 0 {
			http.NotFound(w, r)
			return
		}
		var raw []byte
		err := db.QueryRowContext(r.Context(), `
			SELECT item FROM pilot_turn_debug
			CROSS JOIN LATERAL jsonb_array_elements(payloads) AS entries(item)
			WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND version=$4 AND expires_at>now()
			  AND item->>'Event'=$5 LIMIT 1
		`, current.ID, user.Login, id, version, strconv.Itoa(index)).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		var payload pilotPayload
		if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Event != index {
			panelError(w, "Данные Debug недоступны", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func limitDebugText(value string) string {
	const limit = 128 << 10
	if len(value) <= limit {
		return value
	}
	end := limit
	for !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "\n[сокращено]"
}

func runPilotDebugCleanup(ctx context.Context, db *sql.DB) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := db.ExecContext(queryCtx, "DELETE FROM pilot_turn_debug WHERE expires_at <= now()")
		cancel()
		if err != nil && ctx.Err() == nil {
			recordAlert(db, 0, "Debug", "Не удалось удалить просроченные данные диагностики")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (event pilotEvent) DebugHeading() string {
	stage := event.StageLabel()
	component := event.Component
	switch component {
	case "router":
		component = "Router"
	case "orchestrator", "orchestrator-start", "orchestrator-route", "orchestrator-model", "validation", "confirmation":
		component = "Orchestrator"
	case "conversation-ux":
		component = "Conversation UX"
	case "booking-extraction":
		component = "Нормализация"
	case "handoff":
		component = "Handoff"
	}
	if component == stage {
		return component
	}
	return component + " · " + stage
}

type pilotDebugEntry struct {
	pilotEvent
	Index   int
	Payload pilotPayload
}

type pilotDebugRow struct {
	Outcome pilotDebugEntry
	Calls   []pilotDebugEntry
}

func (row pilotDebugRow) Heading() string {
	if row.Outcome.Component == "orchestrator-dispatch" {
		heading := "Orchestrator · " + row.Outcome.Reason
		if row.Outcome.Why != "" {
			heading += " · " + row.Outcome.Why
		}
		return heading
	}
	if row.Outcome.Component == "orchestrator" && row.Outcome.Why != "" {
		return "Orchestrator · " + row.Outcome.Explanation() + " · " + row.Outcome.Why
	}
	if row.Outcome.Component == "orchestrator-model" || row.Outcome.Component == "Orchestrator · проверка неоднозначности" {
		return "Модель проверки неоднозначности · " + row.Outcome.Explanation()
	}
	if row.Outcome.Component == "booking-extraction" && row.Outcome.Result == "ok" && row.Outcome.Reason == "intent_booking_create" {
		return "Нормализация · Параметры записи проверены"
	}
	if len(row.Calls) != 0 && row.Outcome.Attempt == 0 {
		component, _, _ := strings.Cut(row.Calls[0].Component, " · ")
		return component + " · " + row.Outcome.Explanation()
	}
	if row.Outcome.Component == "router" {
		return "Router · " + row.Outcome.Explanation()
	}
	heading := row.Outcome.DebugHeading() + " · " + row.Outcome.Explanation()
	if row.Outcome.Why != "" && row.Outcome.Component != "conversation-ux" {
		heading += " · " + row.Outcome.Why
	}
	return heading
}

func (row pilotDebugRow) StartedByOrchestrator() bool {
	switch row.Outcome.Component {
	case "Router", "router", "YCLIENTS", "Нормализация", "booking-extraction",
		"Orchestrator · проверка неоднозначности", "orchestrator-model",
		"Conversation UX", "conversation-ux", "handoff",
		"branch-directory-read", "service-catalog-read", "master-directory-read", "slot-search":
		return true
	default:
		return false
	}
}

func (row pilotDebugRow) Entries() []pilotDebugEntry {
	return append(slices.Clone(row.Calls), row.Outcome)
}

func (turn pilotTurn) DebugRows() []pilotDebugRow {
	payloads := make(map[int]pilotPayload, len(turn.Payloads))
	for _, payload := range turn.Payloads {
		payloads[payload.Event] = payload
	}
	var rows []pilotDebugRow
	children := map[int][]pilotDebugEntry{}
	for i, e := range turn.Events {
		if e.ParentStepID > 0 && e.ParentStepID <= len(turn.Events) && turn.Events[e.ParentStepID-1].StepID == e.ParentStepID {
			children[e.ParentStepID] = append(children[e.ParentStepID], pilotDebugEntry{e, i, payloads[i]})
		}
	}
	for index, event := range turn.Events {
		if event.ParentStepID > 0 && len(children[event.ParentStepID]) > 0 {
			continue
		}
		entry := pilotDebugEntry{event, index, payloads[index]}
		row := pilotDebugRow{Outcome: entry, Calls: children[event.StepID]}
		if event.StepID > 0 {
			rows = append(rows, row)
			continue
		}
		for len(rows) > 0 {
			last := rows[len(rows)-1]
			if !debugCallMatches(event, last.Outcome.pilotEvent) {
				break
			}
			calls := append(last.Calls, last.Outcome)
			row.Calls = append(calls, row.Calls...)
			rows = rows[:len(rows)-1]
			if event.Component != "slot-search" {
				break
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Calls and their outcomes are emitted synchronously in the turn. Match the
// operation as well as adjacency so separate calls on the same trace stay distinct.
func debugCallMatches(outcome, call pilotEvent) bool {
	if outcome.Attempt > 1 {
		return outcome.Attempt == call.Attempt+1 && outcome.Component == call.Component &&
			outcome.Reason == call.Reason && outcome.Model == call.Model
	}
	switch outcome.Component {
	case "router":
		return call.Component == "Router"
	case "booking-extraction":
		return call.Component == "Нормализация"
	case "orchestrator-model":
		return call.Component == "Orchestrator · проверка неоднозначности"
	case "conversation-ux":
		return call.Component == "Conversation UX"
	}
	if call.Component != "YCLIENTS" {
		return false
	}
	switch outcome.Component {
	case "branch-directory-read":
		return call.Reason == "eligible_branches"
	case "service-catalog-read":
		return call.Reason == "services"
	case "master-directory-read":
		return call.Reason == "masters"
	case "slot-search":
		return call.Reason == "slots" || call.Reason == "masters"
	}
	return false
}
