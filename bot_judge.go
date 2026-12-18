package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"time"
	"unicode"
)

type judgeStage struct {
	ID, Label, Component string
	Enabled              bool
}

var judgeStages = []judgeStage{
	{ID: "final", Label: "Финальный ответ"},
	{ID: "memory", Label: "Память диалога", Component: "Память диалога"},
	{ID: "route", Label: "Маршрутизация", Component: "Router"},
	{ID: "extract", Label: "Нормализация", Component: "Нормализация"},
	{ID: "clarify", Label: "Проверка неоднозначности", Component: "Orchestrator · проверка неоднозначности"},
	{ID: "draft", Label: "Формулировка ответа", Component: "Conversation UX"},
}

func (c botModelConfig) Checks() []judgeStage {
	stages := append([]judgeStage(nil), judgeStages...)
	for i, s := range stages {
		stages[i].Enabled = strings.Contains(c.JudgeStages, ","+s.ID+",")
	}
	return stages
}

func judgeLabel(id string) string {
	for _, s := range judgeStages {
		if s.ID == id {
			return s.Label
		}
	}
	return id
}

type judgeKey struct{}
type judgeCall struct {
	Stage         string
	Instruction   string
	Input, Output json.RawMessage
}
type judgeSession struct {
	sandbox          bool
	location         *time.Location
	model            polzaModel
	jobs             []judgeCall
	Before           json.RawMessage
	History          []memoryLine
	HistoryTruncated bool
	Decisions        []json.RawMessage
	references       map[proposalKey]bool
	Catalog          map[int64][]BookingService
	Prices           []string
	Availability     []any
}

func startJudge(ctx context.Context, model botModel, before botState) (context.Context, *judgeSession) {
	m, ok := model.(polzaModel)
	if !ok || m.config.Judge == "" || m.config.JudgeStages == "" {
		return ctx, nil
	}
	j := &judgeSession{location: organizationLocation(ctx), model: m, Catalog: make(map[int64][]BookingService)}
	j.Before, _ = json.Marshal(before)
	j.references = make(map[proposalKey]bool)
	collectJudgeServices(j.references, before)
	return context.WithValue(ctx, judgeKey{}, j), j
}
func currentJudge(ctx context.Context) *judgeSession {
	j, _ := ctx.Value(judgeKey{}).(*judgeSession)
	return j
}

func (j *judgeSession) history(lines []memoryLine) {
	limit := activeSpecBundle.modelLimits.QualityHistoryMessages
	if len(lines) > limit {
		j.HistoryTruncated = true
		lines = lines[len(lines)-limit:]
	}
	j.History = append([]memoryLine(nil), lines...)
}
func (j *judgeSession) catalog(branch int64, services []BookingService) {
	j.Catalog[branch] = append([]BookingService(nil), services...)
}
func (j *judgeSession) slots(branch, service, master int64, date string, slots []BookingSlot) {
	if j.references == nil {
		j.references = make(map[proposalKey]bool)
	}
	j.references[proposalKey{branch, service}] = true
	for _, slot := range slots {
		j.references[proposalKey{slot.BranchID, slot.ServiceID}] = true
	}
	j.Availability = append(j.Availability, struct {
		Branch, Service, Master int64
		Date                    string
		Slots                   []BookingSlot
	}{branch, service, master, date, append([]BookingSlot(nil), slots...)})
}

func collectJudgeServices(refs map[proposalKey]bool, state botState) {
	refs[proposalKey{state.Branch.ID, state.Service.ID}] = true
	for _, option := range state.FlexibleBooking {
		refs[proposalKey{option.BranchID, option.ServiceID}] = true
	}
	for _, slot := range state.Options {
		refs[proposalKey{slot.BranchID, slot.ServiceID}] = true
	}
	if slot := state.Selected; slot != nil {
		refs[proposalKey{slot.BranchID, slot.ServiceID}] = true
	}
	for _, p := range state.ProposedServices {
		refs[proposalKey{p.BranchID, p.ServiceID}] = true
	}
	if state.ProfileSuggestion != nil {
		for _, p := range state.ProfileSuggestion.Services {
			refs[proposalKey{p.BranchID, p.ServiceID}] = true
		}
	}
}

func (j *judgeSession) finalCatalog(turn botTurn) map[int64][]BookingService {
	refs := make(map[proposalKey]bool)
	maps.Copy(refs, j.references)
	collectJudgeServices(refs, turn.State)
	// Match whole names, including punctuation variants. Keep equal names at
	// different tiers so a quoted price can be checked against each tier.
	words := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}), " ")
	}
	var mentions strings.Builder
	for _, text := range append([]string{turn.Message, turn.DraftText(), turn.State.RequestedService}, j.Prices...) {
		mentions.WriteString(" " + words(text) + " \n")
	}
	result := make(map[int64][]BookingService)
	for branch, menu := range j.Catalog {
		names := make(map[string]bool)
		for _, service := range menu {
			if service.ID > 0 && (refs[proposalKey{branch, service.ID}] || refs[proposalKey{0, service.ID}]) {
				names[words(service.Name)] = true
			}
		}
		for _, service := range menu {
			name := words(service.Name)
			if name != "" && (names[name] || strings.Contains(mentions.String(), " "+name+" ")) {
				result[branch] = append(result[branch], service)
			}
		}
	}
	return result
}

func (j *judgeSession) capture(component, instruction string, input, output any) {
	for _, s := range j.model.config.Checks() {
		if component != s.Component || component == "" {
			continue
		}
		out, _ := json.Marshal(output)
		decision, _ := json.Marshal(map[string]any{"Stage": s.ID, "Output": json.RawMessage(out)})
		j.Decisions = append(j.Decisions, decision)
		if s.Enabled {
			in, _ := json.Marshal(input)
			j.jobs = append(j.jobs, judgeCall{s.ID, instruction, in, out})
		}
		return
	}
}

func (j *judgeSession) finish(turn *botTurn) {
	if j == nil {
		return
	}
	if strings.Contains(j.model.config.JudgeStages, ",final,") && strings.TrimSpace(turn.DraftText()) != "" {
		reply, _ := json.Marshal(turn.DraftText())
		j.jobs = append(j.jobs, judgeCall{Stage: "final", Output: reply})
	}
	turn.JudgeCount = len(j.jobs)
}

type judgeVerdict struct{ Verdict, Reason, Suggestion string }

func (v judgeVerdict) valid() bool {
	return strings.TrimSpace(v.Reason) != "" && (v.Verdict == "pass" || v.Verdict == "uncertain" || v.Verdict == "fail" && strings.TrimSpace(v.Suggestion) != "")
}

func (j *judgeSession) input(turn botTurn, job judgeCall) any {
	now := turn.CreatedAt
	if !turn.ReferenceAt.IsZero() {
		now = turn.ReferenceAt
	}
	if j.location != nil {
		now = now.In(j.location)
	}
	data := map[string]any{"Target": job, "Now": now, "Message": turn.Message, "History": j.History, "HistoryTruncated": j.HistoryTruncated, "Before": j.Before}
	if job.Stage == "final" {
		data["After"] = turn.State
		data["Questions"], data["Replies"], data["ReplyMode"] = turn.Questions, turn.Replies, turn.ReplyMode
		data["UXRules"] = activeSpecBundle.uxRules
		data["GreetingRule"] = activeSpecBundle.dailyGreeting
		data["IntentAction"] = activeSpecBundle.intentActions[turn.State.Intent]
		rules := map[string][]bookingDecisionRule{}
		type evidence struct{ Component, Result, Reason string }
		var events []evidence
		for _, event := range turn.Events {
			if event.Checkpoint != "" {
				for _, rule := range activeSpecBundle.bookingDecisions[event.Checkpoint] {
					if rule.Action == event.Reason && strings.HasSuffix(event.Detail, " · "+rule.ID) {
						rules[event.Checkpoint] = append(rules[event.Checkpoint], rule)
						break
					}
				}
			}
			if event.Checkpoint != "" || event.HasChanges || event.Result != "ok" || event.Component == "handoff" {
				events = append(events, evidence{event.Component, event.Result, event.Reason})
			}
		}
		data["Rules"] = rules
		data["Events"] = events
		data["Intent"] = turn.Intent
		data["Decisions"] = j.Decisions
		data["Catalog"] = j.finalCatalog(turn)
		data["Prices"] = j.Prices
		data["Availability"] = j.Availability
		if turn.AppointmentLookup != nil {
			data["AppointmentLookup"] = turn.AppointmentLookup
		}
	}
	return data
}

func (job judgeCall) prompt() string {
	key := "quality_step"
	if job.Stage == "final" {
		key = "quality_final"
	}
	prompt := botPrompt("quality_check") + "\n" + botPrompt(key)
	if job.Stage == "route" {
		prompt += "\n" + botPrompt("quality_route")
	}
	return prompt
}

// No request-scoped trace or mutable conversation state is shared with the worker.
func (j *judgeSession) run(turn botTurn, debug bool) {
	if j == nil || len(j.jobs) == 0 {
		return
	}
	turn.Payloads = nil
	limits, capacity := activeSpecBundle.modelLimits, activeSpecBundle.qualityCapacity
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(limits.QualityBatchSeconds)*time.Second)
		defer cancel()
		select {
		case capacity <- struct{}{}:
			defer func() { <-capacity }()
		case <-ctx.Done():
			j.problem(turn, "Истекло время ожидания проверки")
			return
		}
		m := j.model
		id := m.config.Judge
		mode, err := polzaSchemaProfile(ctx, m.client, id, m.token)
		if err != nil {
			j.problem(turn, "Не удалось проверить поддержку схемы")
		}
		m.profiles = map[string]func() polzaSchemaMode{id: func() polzaSchemaMode { return mode }}
		for i, job := range j.jobs {
			check, stop := context.WithTimeout(ctx, time.Duration(limits.QualityCheckSeconds)*time.Second)
			trace := &botTrace{debug: debug, turn: &botTurn{TraceID: turn.TraceID}}
			check = context.WithValue(check, botTraceContextKey{}, trace)
			started := time.Now()
			var v judgeVerdict
			usage, err := m.complete(check, "Проверка качества", id, job.prompt(), j.input(turn, job), &v)
			stop()
			detail := ""
			if err != nil || !v.valid() {
				if len(trace.turn.Events) == 0 || trace.turn.Events[len(trace.turn.Events)-1].LogID == 0 {
					j.problem(turn, "Не удалось получить корректный вердикт · "+job.Stage)
				}
				v.Verdict = "error"
			} else if debug {
				detail = redactDebugText(strings.TrimSpace(v.Reason+" "+v.Suggestion), m.token)
			}
			requests := []string{}
			for _, p := range trace.turn.Payloads {
				if p.Request != "" {
					requests = append(requests, p.Request)
				}
			}
			save, done := context.WithTimeout(context.Background(), 3*time.Second)
			query := `INSERT INTO judge_results(tenant_id,trace_id,ordinal,stage,verdict,detail,expires_at,requests,llm_usage)
    VALUES($1,$2,$3,$4,$5,CASE WHEN $7::timestamptz>now() THEN $6::text ELSE '' END,$7,CASE WHEN $7::timestamptz>now() THEN $8::text[] ELSE '{}' END,jsonb_build_object('InputTokens',$9::bigint,'OutputTokens',$10::bigint,'Cost',$11::numeric,'DurationMS',$12::bigint,'Incomplete',$13::boolean))
    ON CONFLICT DO NOTHING`
			if j.sandbox {
				query = sandboxJudgeSQL
			}
			_, err = m.db.ExecContext(save, query, m.tenantID, turn.TraceID, i, job.Stage, v.Verdict, detail, botDebugExpiry(turn.CreatedAt), requests, usage.InputTokens, usage.OutputTokens, usage.Cost, time.Since(started).Milliseconds(), trace.turn.MissingCost())
			done()
			if err != nil {
				j.problem(turn, "Не удалось сохранить вердикт · "+safeCause(err))
			}
		}
	}()
}
func (j *judgeSession) problem(turn botTurn, reason string) {
	writeTraceAlert(j.model.db, j.model.tenantID, "Проверка качества", reason, caller(0), turn.TraceID)
}

func showJudge(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		trace := r.URL.Query().Get("trace")
		if !validBotID(trace) {
			http.NotFound(w, r)
			return
		}
		rows, err := db.QueryContext(r.Context(), `SELECT j.ordinal,j.stage,j.verdict,j.detail,array_to_json(j.requests),COALESCE(j.llm_usage,'null'::jsonb) FROM judge_results j
    JOIN bot_debug_traces d USING(tenant_id,trace_id)
    JOIN tenant_debug_settings s USING(tenant_id)
    WHERE j.tenant_id=$1 AND j.trace_id=$2 AND (d.login=$3 OR ($4::boolean AND d.source='dialog_preview' AND d.login='')) AND s.enabled AND j.expires_at>now() AND d.expires_at>now()
    UNION ALL
    SELECT v.ordinal,v.stage,v.verdict,v.detail,v.requests,v.usage
    FROM bot_debug_traces d JOIN tenant_debug_settings s USING(tenant_id)
    CROSS JOIN LATERAL jsonb_to_recordset(d.turn->'SandboxChecks') AS v(ordinal int,stage text,verdict text,detail text,requests json,usage jsonb)
    WHERE d.tenant_id=$1 AND d.trace_id=$2 AND d.login=$3 AND s.enabled AND d.expires_at>now()
      AND d.source='test_panel' AND d.conversation_id='sandbox' ORDER BY 1`, t.ID, trace, u.Login, u.Role == "admin")
		if err != nil {
			panelError(w, "Не удалось загрузить проверку", 503)
			return
		}
		defer rows.Close()
		type item struct {
			Ordinal                int
			Stage, Verdict, Detail string
			Passed                 bool
			Requests, Usage        json.RawMessage
		}
		items := []item{}
		for rows.Next() {
			var v item
			if rows.Scan(&v.Ordinal, &v.Stage, &v.Verdict, &v.Detail, &v.Requests, &v.Usage) != nil {
				panelError(w, "Не удалось прочитать проверку", 503)
				return
			}
			v.Stage = judgeLabel(v.Stage)
			v.Passed = v.Verdict == "pass"
			v.Verdict = map[string]string{"pass": "В порядке", "fail": "Замечание", "uncertain": "Недостаточно данных", "error": "Сбой проверки"}[v.Verdict]
			items = append(items, v)
		}
		if rows.Err() != nil {
			panelError(w, "Не удалось прочитать проверки", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if json.NewEncoder(w).Encode(items) != nil {
			recordAlert(db, t.ID, "Проверка качества", "Ошибка выдачи проверки")
		}
	}
}

func showQuality(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		if trace := r.URL.Query().Get("trace"); trace != "" {
			showArchivedTrace(w, r, db, t, u, trace, false)
			return
		}
		rows, err := db.QueryContext(r.Context(), `SELECT stage,count(*),count(*) FILTER(WHERE verdict='pass'),count(*) FILTER(WHERE verdict='fail'),
    count(*) FILTER(WHERE verdict='uncertain'),count(*) FILTER(WHERE verdict='error')
    FROM judge_results WHERE tenant_id=$1 AND created_at>=now()-interval '7 days' GROUP BY stage ORDER BY stage='final' DESC,stage`, t.ID)
		if err != nil {
			panelError(w, "Статистика качества недоступна", 503)
			return
		}
		defer rows.Close()
		type row struct {
			ID, Stage                            string
			Total, Pass, Fail, Uncertain, Errors int
		}
		page := struct {
			Navigation panelPage
			Total      int
			Rows       []row
			Filter     string
			Issues     []qualityIssue
		}{Navigation: panelPage{Settings: true, Admin: true, Login: u.Login, Timezones: newTimezoneSettings(r, u.Timezone)}}
		for rows.Next() {
			var v row
			if rows.Scan(&v.Stage, &v.Total, &v.Pass, &v.Fail, &v.Uncertain, &v.Errors) != nil {
				panelError(w, "Ошибка чтения статистики", 503)
				return
			}
			v.ID = v.Stage
			v.Stage = judgeLabel(v.Stage)
			page.Total += v.Total
			page.Rows = append(page.Rows, v)
		}
		if rows.Err() != nil {
			panelError(w, "Ошибка чтения статистики", 503)
			return
		}
		if stage := r.URL.Query().Get("issues"); stage != "" {
			page.Filter = "Все этапы"
			if stage != "all" {
				page.Filter = judgeLabel(stage)
				if page.Filter == stage {
					http.NotFound(w, r)
					return
				}
			}
			page.Issues, err = qualityIssues(r.Context(), db, t.ID, u, stage, viewerLocation(r))
			if err != nil {
				panelError(w, "Не удалось загрузить замечания", 503)
				return
			}
		}
		renderChecked(w, "quality.html", page)
	}
}

type qualityIssue struct {
	Trace, Stage, Detail, Date string
	Available                  bool
}

func qualityIssues(ctx context.Context, db *sql.DB, tenantID int64, u account, stage string, location *time.Location) ([]qualityIssue, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT j.trace_id, j.stage, j.created_at, d.trace_id IS NOT NULL,
		       CASE WHEN d.trace_id IS NOT NULL THEN j.detail ELSE '' END
		FROM judge_results j
		LEFT JOIN bot_debug_traces d ON d.tenant_id=j.tenant_id AND d.trace_id=j.trace_id
		    AND (d.login=$2 OR ($4::boolean AND d.source='dialog_preview' AND d.login='')) AND d.expires_at>now() AND j.expires_at>now()
		    AND EXISTS (SELECT 1 FROM tenant_debug_settings s WHERE s.tenant_id=j.tenant_id AND s.enabled)
		WHERE j.tenant_id=$1 AND j.verdict='fail' AND j.created_at>=now()-interval '7 days'
		    AND ($3='all' OR j.stage=$3)
		ORDER BY j.created_at DESC, j.trace_id, j.ordinal`, tenantID, u.Login, stage, u.Role == "admin")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []qualityIssue
	for rows.Next() {
		var issue qualityIssue
		var created time.Time
		if err := rows.Scan(&issue.Trace, &issue.Stage, &created, &issue.Available, &issue.Detail); err != nil {
			return nil, err
		}
		issue.Date = created.In(location).Format("02.01 15:04")
		issue.Stage = judgeLabel(issue.Stage)
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

func showArchivedTrace(w http.ResponseWriter, r *http.Request, db *sql.DB, t tenant, u account, trace string, sandbox bool) {
	if !validBotID(trace) {
		http.NotFound(w, r)
		return
	}
	var raw, payloads []byte
	err := db.QueryRowContext(r.Context(), `
		SELECT d.turn, d.payloads FROM bot_debug_traces d
		JOIN tenant_debug_settings s USING(tenant_id)
		WHERE d.tenant_id=$1 AND (d.login=$2 OR ($5::boolean AND d.source='dialog_preview' AND d.login='')) AND d.trace_id=$3 AND s.enabled AND d.expires_at>now()
		AND CASE WHEN $4::boolean THEN d.source='test_panel' AND d.conversation_id='sandbox'
		ELSE EXISTS (SELECT 1 FROM judge_results j WHERE j.tenant_id=d.tenant_id AND j.trace_id=d.trace_id
		    AND j.verdict='fail' AND j.expires_at>now()) END`, t.ID, u.Login, trace, sandbox, !sandbox && u.Role == "admin").Scan(&raw, &payloads)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	var turn botTurn
	if err != nil || json.Unmarshal(raw, &turn) != nil || json.Unmarshal(payloads, &turn.Payloads) != nil {
		panelError(w, "Не удалось прочитать архив Debug", 503)
		return
	}
	// The JSON redactor can mistake runs of digits in a trace ID for a phone number.
	turn.TraceID = trace
	turn.CreatedAt = turn.CreatedAt.In(viewerLocation(r))
	renderChecked(w, "preview-debug", turn)
}
