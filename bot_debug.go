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
)

type botTraceContextKey struct{}

type botPayload struct {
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

type botTrace struct {
	branches []BookingBranch
	turn     *botTurn
	debug    bool
	last     map[string]any
	pending  []int
	purpose  string
}

func botDebugEnabled(ctx context.Context, db *sql.DB, tenantID int64) (bool, error) {
	var enabled bool
	err := db.QueryRowContext(ctx, "SELECT enabled FROM tenant_debug_settings WHERE tenant_id=$1", tenantID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

func saveBotDebugSetting(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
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
		slog.InfoContext(r.Context(), "bot debug setting changed", "tenant_id", current.ID, "enabled", value == "1")
		http.Redirect(w, r, "/settings?saved=1#debug", http.StatusSeeOther)
	}
}

func (t *botTrace) append(event botEvent, request, response string) {
	index := len(t.turn.Events)
	event.StepID = index + 1
	t.turn.Events = append(t.turn.Events, event)
	t.pending = append(t.pending, index)
	if t.debug && (request != "" || response != "") {
		p := t.payload(index)
		p.Request, p.Response = request, response
	}
}

var debugCredentials = regexp.MustCompile(`(?i)(\b(?:api[_-]?key|authorization|access[_-]?token|password|secret|user[_-]?token|refresh[_-]?token|client[_-]?secret|cookie|set-cookie)\b"?\s*[:=]\s*|\bbearer\s+)(?:"(?:[^"\\]|\\.)*"|(?:bearer\s+)?[^"\s,;}]+)`)
func redactDebugText(value, token string) string {
	if token != "" {
		value = strings.ReplaceAll(value, token, "[redacted]")
	}
	return debugCredentials.ReplaceAllString(value, "${1}[redacted]")
}

func redactModelDebug(value, token string) string {
	if json.Valid([]byte(value)) {
		if raw, err := redactDebugJSON([]byte(value), token); err == nil {
			return string(raw)
		}
	}
	return redactDebugText(value, token)
}

func showBotPayload(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		id := r.URL.Query().Get("id")
		version, versionErr := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		index, indexErr := strconv.Atoi(r.URL.Query().Get("event"))
		if !validBotID(id) || versionErr != nil || version < 1 || indexErr != nil || index < 0 {
			http.NotFound(w, r)
			return
		}
		var raw []byte
		err := db.QueryRowContext(r.Context(), `
			WITH matching_payloads AS (
				SELECT debug.payloads
				FROM pilot_turns AS saved
				JOIN bot_debug_traces AS debug ON debug.tenant_id=saved.tenant_id AND debug.trace_id=saved.request_id
					AND debug.login=saved.login AND debug.conversation_id=saved.conversation_id
				WHERE saved.tenant_id=$1 AND saved.login=$2 AND saved.conversation_id=$3 AND saved.version=$4
				  AND debug.source='test_panel' AND debug.expires_at>now()
				UNION ALL
				SELECT payloads FROM pilot_turn_debug
				WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND version=$4 AND expires_at>now()
			)
			SELECT item FROM matching_payloads
			CROSS JOIN LATERAL jsonb_array_elements(payloads) AS entries(item)
			WHERE item->>'Event'=$5 LIMIT 1
		`, current.ID, user.Login, id, version, strconv.Itoa(index)).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		var payload botPayload
		if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Event != index {
			panelError(w, "Данные Debug недоступны", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func (event botEvent) DebugHeading() string {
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

type botDebugEntry struct {
	botEvent
	Index   int
	Payload botPayload
}

type botDebugRow struct {
	Outcome botDebugEntry
	Calls   []botDebugEntry
}

func (row botDebugRow) Heading() string {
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

func (row botDebugRow) StartedByOrchestrator() bool {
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

func (turn botTurn) MissingCost() bool {
	for _, event := range turn.Events {
		if event.Model != "" && event.Attempt > 0 && (event.Tokens == nil || event.Tokens.Cost == nil) {
			return true
		}
	}
	return false
}

func (usage botUsage) DisplayCost() string {
	if usage.Cost == nil {
		return ""
	}
	return strconv.FormatFloat(*usage.Cost, 'f', 2, 64)
}

func (row botDebugRow) StepCost() string {
	var total botUsage
	for _, entry := range row.Entries() {
		if entry.Attempt > 0 && entry.Tokens != nil {
			total.add(*entry.Tokens)
		}
	}
	return total.DisplayCost()
}

func (row botDebugRow) Entries() []botDebugEntry {
	return append(slices.Clone(row.Calls), row.Outcome)
}

func (turn botTurn) DebugRows() []botDebugRow {
	payloads := make(map[int]botPayload, len(turn.Payloads))
	for _, payload := range turn.Payloads {
		payloads[payload.Event] = payload
	}
	var rows []botDebugRow
	children := map[int][]botDebugEntry{}
	for i, e := range turn.Events {
		if e.ParentStepID > 0 && e.ParentStepID <= len(turn.Events) && turn.Events[e.ParentStepID-1].StepID == e.ParentStepID {
			children[e.ParentStepID] = append(children[e.ParentStepID], botDebugEntry{e, i, payloads[i]})
		}
	}
	for index, event := range turn.Events {
		if event.ParentStepID > 0 && len(children[event.ParentStepID]) > 0 {
			continue
		}
		entry := botDebugEntry{event, index, payloads[index]}
		row := botDebugRow{Outcome: entry, Calls: children[event.StepID]}
		if event.StepID > 0 {
			rows = append(rows, row)
			continue
		}
		for len(rows) > 0 {
			last := rows[len(rows)-1]
			if !debugCallMatches(event, last.Outcome.botEvent) {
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
func debugCallMatches(outcome, call botEvent) bool {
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
