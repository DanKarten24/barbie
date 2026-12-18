package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestJudgeScope(t *testing.T) {
	m := polzaModel{config: botModelConfig{Judge: "test", JudgeStages: ",final,extract,"}}
	ctx, j := startJudge(context.Background(), m, botState{})
	if currentJudge(ctx) != j || j == nil {
		t.Fatal("missing judge")
	}
	result := map[string]string{"value": "original"}
	j.capture("Нормализация", "rules", "input", result)
	result["value"] = "edited"
	j.capture("Router", "rules", "input", result)
	j.capture("Проверка качества", "", "", result)
	turn := botTurn{Reply: "Цена во всех филиалах"}
	j.finish(&turn)
	if turn.JudgeCount != 2 || j.jobs[0].Stage != "extract" || !strings.Contains(string(j.jobs[0].Output), "original") || j.jobs[1].Stage != "final" {
		t.Fatal(j.jobs)
	}
	for _, job := range j.jobs {
		b, err := json.Marshal(j.input(turn, job))
		if err != nil || (job.Stage == "final") != bytes.Contains(b, []byte(turn.Reply)) {
			t.Fatal(string(b), err)
		}
	}
	_, off := startJudge(ctx, polzaModel{}, botState{})
	off.finish(&turn)
	if off != nil {
		t.Fatal("unexpected checks")
	}
}
func TestJudgeUsesSharedStageRules(t *testing.T) {
	previous := activeSpecBundle
	defer func() { activeSpecBundle = previous }()
	sources := maps.Clone(previous.Sources)
	setSpecTestValue(t, sources, routerSpecPath, "VISIT_TEST", "bot_prompts", "visit_branch")
	setSpecTestValue(t, sources, routerSpecPath, "FOCUS_TEST", "bot_prompts", "booking_branch_focus")
	setSpecTestValue(t, sources, routerSpecPath, "LEVEL_TEST", "bot_prompts", "staff_levels")
	setSpecTestValue(t, sources, routerSpecPath, "DATE_TEST", "bot_prompts", "booking_calendar")
	setSpecTestValue(t, sources, routerSpecPath, "SERVICE_TEST", "bot_prompts", "service_fragments")
	setSpecTestValue(t, sources, routerSpecPath, "CLOCK_TEST", "bot_prompts", "salon_clock")
	setSpecTestValue(t, sources, routerSpecPath, "AVAIL_TEST", "bot_prompts", "booking_availability")
	setSpecTestValue(t, sources, appointmentSpecPath, "APPT_TEST", "bot_prompts", "appointment_dates")
	const path = "specs/core/orchestrator.yaml"
	setSpecTestValue(t, sources, path, "STEP_TEST", "bot_prompts", "quality_step")
	setSpecTestValue(t, sources, path, "{rule:staff_levels} FINAL_TEST", "bot_prompts", "quality_final")
	bundle, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	for marker, keys := range map[string][]string{
		"VISIT_TEST":   {"conversation_memory", "prior_preferences", "memory_usage"},
		"FOCUS_TEST":   {"conversation_memory", "branch"},
		"LEVEL_TEST":   {"conversation_memory", "branch", "service", "service_information", "quality_final"},
		"DATE_TEST":    {"branch", "timing"},
		"SERVICE_TEST": {"conversation_memory", "branch", "service"},
		"CLOCK_TEST":   {"branch", "timing", botAppointmentInstruction, "prepare_cancel", "prepare_reschedule"},
		"AVAIL_TEST":   {"branch", "timing"},
		"APPT_TEST":    {"prepare_cancel", "prepare_reschedule"},
	} {
		for _, key := range keys {
			if strings.Count(botPrompt(key), marker) != 1 {
				t.Fatalf("%s missing or repeated in %s", marker, key)
			}
		}
	}
	_, j := startJudge(context.Background(), polzaModel{config: botModelConfig{Judge: "test", JudgeStages: ",extract,final,"}}, botState{})
	j.capture("Память диалога", botPrompt("conversation_memory"), nil, true)
	for range 2 {
		j.capture("Нормализация", botPrompt("branch")+"\n"+botPrompt("memory_usage"), nil, true)
	}
	turn := botTurn{Reply: "test"}
	j.finish(&turn)
	step, final := j.jobs[0], j.jobs[2]
	if strings.Count(step.Instruction, "VISIT_TEST") != 1 || !strings.HasSuffix(step.prompt(), "STEP_TEST") ||
		!strings.HasSuffix(final.prompt(), "FINAL_TEST") || strings.Contains(step.prompt(), "FINAL_TEST") {
		t.Fatal("wrong stage instructions")
	}
	data := j.input(turn, final).(map[string]any)
	if _, ok := data["Instructions"]; ok || len(j.Decisions) != 3 {
		t.Fatal("final check must keep outcomes without stage prompts")
	}
	for i, raw := range j.Decisions {
		var d map[string]any
		if json.Unmarshal(raw, &d) != nil || len(d) != 2 || d["Stage"] == nil || d["Output"] != true {
			t.Fatal("incorrect decision", i)
		}
	}
}

func TestFinalJudgeEvidence(t *testing.T) {
	_, j := startJudge(context.Background(), polzaModel{config: botModelConfig{Judge: "test", JudgeStages: ",final,"}},
		botState{Branch: BookingBranch{ID: 1}, Service: BookingService{ID: 1}})
	j.catalog(1, []BookingService{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}, {ID: 3, Name: "C"},
		{ID: 4, Name: "Детская стрижка"}, {ID: 5, Name: "B"}, {ID: 6, Name: "unrelated"}})
	j.catalog(2, []BookingService{{ID: 1, Name: "other branch"}})
	j.slots(1, 3, 0, "", nil)
	turn := botTurn{Reply: "Детская стрижка?", State: botState{ProposedServices: []serviceProposal{{BranchID: 1, ServiceID: 2}}},
		Events: []botEvent{{Component: "noise", Result: "ok"}, {Component: "failed", Result: "error"}}}
	for checkpoint, rules := range activeSpecBundle.bookingDecisions {
		if len(rules) > 1 {
			turn.Events = append(turn.Events, botEvent{Checkpoint: checkpoint, Reason: rules[0].Action, Detail: "path · " + rules[0].ID})
			break
		}
	}
	data := j.input(turn, judgeCall{Stage: "final"}).(map[string]any)
	menu := data["Catalog"].(map[int64][]BookingService)
	raw, err := json.Marshal(data)
	if err != nil || len(menu) != 1 || len(menu[1]) != 5 || bytes.Contains(raw, []byte("unrelated")) ||
		bytes.Contains(raw, []byte("noise")) || !bytes.Contains(raw, []byte("failed")) || len(j.Catalog[1]) != 6 {
		t.Fatal("wrong final evidence", err)
	}
	rules := data["Rules"].(map[string][]bookingDecisionRule)
	if len(rules) != 1 || len(rules[turn.Events[2].Checkpoint]) != 1 {
		t.Fatal("expected only the selected rule")
	}
}

func TestJudgeRejectsBrokenRuleSources(t *testing.T) {
	for _, tc := range []struct{ path, key, value string }{
		{routerSpecPath, "visit_branch", " "},
		{routerSpecPath, "booking_branch_focus", " "},
		{routerSpecPath, "branch", "{rule:booking_branch_focus} {rule:booking_branch_focus}"},
		{routerSpecPath, "booking_calendar", "{rule:booking_calendar}"},
		{routerSpecPath, "memory_usage", "{rule:unknown}"},
		{routerSpecPath, "prior_preferences", "{rule:visit_branch} {rule:visit_branch}"},
		{"specs/core/orchestrator.yaml", "quality_final", ""},
		{"specs/core/orchestrator.yaml", "quality_step", " "},
	} {
		sources := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, sources, tc.path, tc.value, "bot_prompts", tc.key)
		if _, err := loadBotPrompts(sources); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("%s: %v", tc.key, err)
		}
	}
}

func TestJudgeVerdict(t *testing.T) {
	for _, v := range []judgeVerdict{{"fail", "reason", ""}, {"unknown", "reason", ""}, {"pass", "", ""}} {
		if v.valid() {
			t.Fatal(v)
		}
	}
	if !(judgeVerdict{"fail", "Лишний вопрос", "Перечислить цены"}).valid() {
		t.Fatal("valid verdict")
	}
}
func TestJudgeTemplate(t *testing.T) {
	var buf bytes.Buffer
	err := panelTemplates.ExecuteTemplate(&buf, "panel.html", panelPage{Admin: true, Settings: true, LLM: botModelConfig{JudgeStages: ",final,"}})
	if err != nil || !strings.Contains(buf.String(), "judge_final") {
		t.Fatal(err, "missing settings")
	}
}

func TestJudgePostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_JUDGE_DB") != "1" {
		t.Skip("requires disposable judge_test")
	}
	db, err := sql.Open("pgx", "postgres://postgres@127.0.0.1:5432/judge_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other'); INSERT INTO tenant_debug_settings(tenant_id,enabled,changed_by) VALUES(1,true,'test'),(2,false,'test')"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id      int64
		source  string
		through int64
	}{
		{1, "dialog_preview", 0},
		{1, "dialog_replay", 42},
		{2, "test_panel", 0},
	} {
		id := tc.id
		m := polzaModel{tenantID: id, db: db, config: botModelConfig{Judge: "test", JudgeStages: ",final,"}, endpoint: "https://example.invalid", client: &http.Client{Transport: attemptTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method == "GET" {
				return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
			}
			v := judgeVerdict{"fail", "Лишний вопрос", "Перечислить цены"}
			if id == 2 {
				v.Verdict = "invalid"
			}
			b, _ := json.Marshal(v)
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(b)}}}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
		})}}
		judgeCtx, j := startJudge(ctx, m, botState{})
		turn := botTurn{TraceID: botID(), Message: "Сколько стоит маникюр?", Reply: "В каком филиале?", CreatedAt: time.Now()}
		turn.Events = []botEvent{{Component: "Router", Attempt: 1, Model: "test", HasPayload: true, Result: "ok"}}
		turn.Payloads = []botPayload{{Event: 0, Request: "archive-fixture"}}
		j.finish(&turn)
		conversation := botID()
		turn.State.Version = 1
		if err := insertBotDebugTrace(ctx, db, id, tc.source, "test", conversation, tc.through, turn); err != nil {
			t.Fatal(err)
		}
		if tc.source == "test_panel" {
			j.run(turn, false)
		} else {
			if err := finishDialogPreview(judgeCtx, db, id, "test", conversation, 0, tc.through, turn, true); err != nil {
				t.Fatal(tc.source, err)
			}
			var saved bool
			if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pilot_conversations WHERE tenant_id=$1 AND id=$2)", id, conversation).Scan(&saved); err != nil || saved != (tc.through == 0) {
				t.Fatal(tc.source, saved, err)
			}
		}
		var verdict string
		for i := 0; i < 100; i++ {
			err = db.QueryRow("SELECT verdict FROM judge_results WHERE tenant_id=$1 AND trace_id=$2", id, turn.TraceID).Scan(&verdict)
			if err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil || verdict != map[int64]string{1: "fail", 2: "error"}[id] {
			t.Fatal(err, verdict)
		}
		var requestCount int
		if err := db.QueryRow("SELECT cardinality(requests) FROM judge_results WHERE tenant_id=$1 AND trace_id=$2", id, turn.TraceID).Scan(&requestCount); err != nil || requestCount != 2-int(id) {
			t.Fatal("unexpected debug requests", requestCount, err)
		}
		if id == 1 {
			if _, err := db.Exec(`UPDATE bot_debug_traces SET turn=jsonb_set(turn,'{TraceID}','"[phone]"') WHERE tenant_id=$1 AND trace_id=$2`, id, turn.TraceID); err != nil {
				t.Fatal(err)
			}
			for _, viewer := range []struct {
				tenantID int64
				login    string
				allowed  bool
			}{{1, "test", true}, {2, "test", false}, {1, "other", false}} {
				for _, path := range []string{"issues=final", "issues=all", "trace=" + turn.TraceID} {
					w := httptest.NewRecorder()
					showQuality(db)(w, httptest.NewRequest("GET", "/quality?"+path, nil), tenant{ID: viewer.tenantID}, account{Login: viewer.login})
					html := w.Body.String()
					if strings.HasPrefix(path, "trace=") {
						if (w.Code == 200 && strings.Contains(html, "archive-fixture") && strings.Contains(html, "preview-debug") && strings.Contains(html, turn.TraceID)) != viewer.allowed || (!viewer.allowed && w.Code != 404) {
							t.Fatal("unexpected archive access", viewer, w.Code)
						}
					} else if w.Code != 200 || strings.Contains(html, "Лишний вопрос") != viewer.allowed || strings.Contains(html, "data-quality-trace=") != viewer.allowed {
						t.Fatal("unexpected issue visibility", viewer, path, w.Code)
					}
				}
			}
		}
		if tc.source == "dialog_preview" {
			if _, err := db.Exec("UPDATE bot_debug_traces SET login='' WHERE tenant_id=1 AND trace_id=$1", turn.TraceID); err != nil { t.Fatal(err) }
			for _, viewer := range []struct{ org int64; role string; allowed bool }{{1,"admin",true},{1,"operator",false},{2,"admin",false}} {
				for _, path := range []string{"/bot/judge?trace="+turn.TraceID, "/quality?issues=final", "/quality?trace="+turn.TraceID} {
					w := httptest.NewRecorder()
					handler := showQuality(db)
					marker := "Лишний вопрос"
					if strings.HasPrefix(path,"/bot") { handler = showJudge(db) }
					if strings.HasPrefix(path,"/quality?trace") { marker = "archive-fixture" }
					handler(w, httptest.NewRequest("GET",path,nil), tenant{ID:viewer.org}, account{Login:"viewer",Role:viewer.role})
					if strings.Contains(w.Body.String(),marker) != viewer.allowed || w.Code >= 500 { t.Fatal(path,viewer,w.Code) }
				}
			}
			if _, err := db.Exec("UPDATE bot_debug_traces SET login='test' WHERE tenant_id=1 AND trace_id=$1", turn.TraceID); err != nil { t.Fatal(err) }
		}
		for _, owner := range []int64{1, 2} {
			w := httptest.NewRecorder()
			showJudge(db)(w, httptest.NewRequest("GET", "/bot/judge?trace="+turn.TraceID, nil), tenant{ID: owner}, account{Login: "test"})
			if strings.Contains(w.Body.String(), turn.Message) != (owner == 1 && id == 1) || strings.Contains(w.Body.String(), "независимый контролёр качества") != (owner == 1 && id == 1) {
				t.Fatal("wrong judge request visibility", owner, id)
			}
			if w.Code != 200 || strings.Contains(w.Body.String(), "Лишний вопрос") != (owner == 1 && id == 1) {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
	if _, err := db.Exec("UPDATE bot_debug_traces SET expires_at=now()+interval '1 hour'; UPDATE judge_results SET expires_at=now()+interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(debugRetentionMigration); err != nil {
		t.Fatal(err)
	}
	if !cleanupBotDebug(ctx, db, time.Now().Add(6*24*time.Hour)) {
		t.Fatal("early cleanup failed")
	}
	var retained int
	if err := db.QueryRow(`SELECT count(*) FROM judge_results j JOIN bot_debug_traces d USING(tenant_id,trace_id)
		WHERE j.expires_at=d.expires_at AND j.detail<>'' AND cardinality(j.requests)>0`).Scan(&retained); err != nil || retained != 2 {
		t.Fatal("existing checks did not migrate", retained, err)
	}
	if !cleanupBotDebug(ctx, db, botDebugExpiry(time.Now())) {
		t.Fatal("debug cleanup failed")
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM judge_results WHERE cardinality(requests)>0").Scan(&n); err != nil || n != 0 {
		t.Fatal("expired requests retained", n, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM app_alerts WHERE tenant_id=2 AND component='Проверка качества'").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	w := httptest.NewRecorder()
	showQuality(db)(w, httptest.NewRequest("GET", "/quality", nil), tenant{ID: 1}, account{Login: "test"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Финальный ответ</td><td>2</td>") {
		t.Fatal(w.Code, w.Body.String())
	}
}
