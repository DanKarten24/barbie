package main

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSandboxTimeline(t *testing.T) {
	var p sandboxPage
	add := func(role, text, at string) bool {
		return p.apply(url.Values{"action": {"add"}, "role": {role}, "at": {at}, "text": {text}}, time.UTC)
	}
	at := "2026-12-07T09:00"
	if add("bot", "forged", at) || add("client", "text", "bad") || !add("operator", "Привет", at) || !add("client", "Запись", at) {
		t.Fatal("validation")
	}
	if p.apply(url.Values{"action": {"run"}, "id": {p.Lines[0].ID}}, time.UTC) {
		t.Fatal("operator launch")
	}
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchID: 1, ServiceID: 1, Date: "2026-12-08"}}
	turn, err := p.generate(context.Background(), 1, botFixture{}, model, botID(), false)
	if err != nil || turn.ReferenceAt.Format(sandboxTime) != at || !strings.Contains(turn.Reply, "18:30") {
		t.Fatalf("generation %v %+v", err, turn.Events)
	}
	if _, ok := any(sandboxCatalog{yclientsBooking{}}).(Booking); ok {
		t.Fatal("client reads exposed")
	}
	p.Lines = append(p.Lines, sandboxLine{Role: "bot", Debug: true, ID: botID(), At: at, Text: turn.Reply, Turn: &turn})
	var b strings.Builder
	if err := panelTemplates.ExecuteTemplate(&b, "sandbox.html", p); err != nil || !strings.Contains(b.String(), `data-sandbox-trace="`+turn.TraceID+`"`) || !strings.Contains(b.String(), `class="sidebar"`) || strings.Contains(b.String(), "Продолжить отсюда") || strings.Contains(b.String(), "Umnico отключён") {
		t.Fatal("render", err)
	}
	if !strings.Contains(b.String(), `value="refresh"`) || strings.Contains(b.String(), "Запустить здесь") {
		t.Fatal("refresh control")
	}
	retry := p
	if !retry.apply(url.Values{"action": {"refresh"}, "id": {p.Lines[2].ID}}, time.UTC) || len(retry.Lines) != 2 || !retry.apply(url.Values{"action": {"run"}, "id": {p.Lines[1].ID}}, time.UTC) {
		t.Fatal("refresh must retain the complete input")
	}
	if !add("client", "раньше", "2026-12-07T08:59") || len(p.Lines) != 3 || p.Lines[0].Text != "раньше" {
		t.Fatal("stale answer")
	}
	if !p.apply(url.Values{"action": {"edit"}, "id": {p.Lines[0].ID}, "role": {"operator"}, "at": {"2026-12-07T09:01"}, "text": {"позже"}}, time.UTC) || p.Lines[2].Text != "позже" {
		t.Fatal("edit")
	}
	if p.apply(url.Values{"action": {"run"}, "id": {p.Lines[1].ID}}, time.UTC) || len(p.Lines) != 3 {
		t.Fatal("run must not truncate history")
	}
	if !p.apply(url.Values{"action": {"delete"}, "id": {p.Lines[0].ID}}, time.UTC) || len(p.Lines) != 2 {
		t.Fatal("delete")
	}
}

func TestSandboxAdmin(t *testing.T) {
	for _, admin := range []bool{false, true} {
		var b strings.Builder
		if err := panelTemplates.ExecuteTemplate(&b, "dialog-list", panelPage{Admin: admin}); err != nil || strings.Contains(b.String(), "/sandbox") != admin || strings.Count(b.String(), "/sandbox") > 1 {
			t.Fatal("entry", err)
		}
	}
	for _, method := range []string{"GET", "POST"} {
		w := httptest.NewRecorder()
		showSandbox(nil, credentialStore{})(w, httptest.NewRequest(method, "/sandbox", nil), tenant{}, account{Role: "operator"})
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}

func TestSandboxPostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_SANDBOX_DB") != "1" {
		t.Skip("requires disposable sandbox_test on loopback")
	}
	db, err := sql.Open("pgx", "postgres://postgres@127.0.0.1:5432/sandbox_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var empty bool
	if err = db.QueryRow("SELECT to_regclass('tenants') IS NULL").Scan(&empty); err != nil || !empty {
		t.Fatal("expected empty database", err)
	}
	if err = migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other')"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO messages(tenant_id,provider,account_id,conversation_id,channel_id,message_id,sender,body,has_attachments,sent_at)
 VALUES(1,'umnico','8','9','1','1','demo','visible-preview',false,now()),(2,'umnico','8','7','1','1','demo','other-preview',false,now())`); err != nil {
		t.Fatal(err)
	}
	handler := showSandbox(db, credentialStore{})
	for _, path := range []string{"/sandbox", "/sandbox?list="} {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", path, nil), tenant{ID: 1}, account{Login: "a", Role: "admin"})
		html := w.Body.String()
		if w.Code != 200 || !strings.Contains(html, `href="/dialogs/umnico/8/9"`) || !strings.Contains(html, `href="/sandbox" aria-current="page"`) || strings.Contains(html, "other-preview") || strings.Contains(html, "← Диалоги") || strings.Contains(html, `id="compose"`) != (path == "/sandbox") {
			t.Fatal("workspace", w.Code, html)
		}
		if path == "/sandbox" && (!strings.Contains(html, `id="write-client"`) || !strings.Contains(html, `id="write-operator"`) || strings.Contains(html, `id="zone"`) || strings.Contains(html, "Сейчас")) {
			t.Fatal("composer")
		}
	}
	request := func(id int64, login, body string, want int) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/sandbox", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		handler(w, r, tenant{ID: id}, account{Login: login, Role: "admin"})
		if w.Code != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := "action=add&role=client&at=2026-12-12T10:10&text=isolated-test"
	request(1, "a", body, 303)
	if !strings.Contains(request(1, "a", "", 200), "isolated-test") || strings.Contains(request(2, "a", "", 200)+request(1, "b", "", 200), "isolated-test") {
		t.Fatal("isolation")
	}
	var rev string
	if err = db.QueryRow("SELECT revision FROM sandbox_dialogs").Scan(&rev); err != nil {
		t.Fatal(err)
	}

	if _, err = db.Exec("INSERT INTO tenant_debug_settings(tenant_id,enabled,changed_by) VALUES(1,true,'test'),(2,true,'test')"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	turn := botTurn{TraceID: botID(), CreatedAt: time.Now(), ReferenceAt: time.Now().AddDate(-1, 0, 0), JudgeCount: 1,
		Events: []botEvent{{Component: "router", Result: "ok", HasPayload: true}}, Payloads: []botPayload{{Event: 0, Request: "sample-debug-data"}}}
	page := sandboxPage{Lines: []sandboxLine{{Turn: &turn}}}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = page.syncDebug(ctx, tx, 1, "a", &turn); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = page.markDebug(ctx, db, 1, "a"); err != nil || !page.Lines[0].Debug {
		t.Fatal("missing icon", err)
	}
	check := func() int64 {
		result, err := db.Exec(sandboxJudgeSQL, 1, turn.TraceID, 0, "final", "fail", "sample-check", botDebugExpiry(turn.CreatedAt), []string{"sample-request"}, 1, 2, "0.1", 3, false)
		if err != nil {
			t.Fatal(err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if check() != 1 {
		t.Fatal("save check")
	}
	w := httptest.NewRecorder()
	showJudge(db)(w, httptest.NewRequest("GET", "/bot/judge?trace="+turn.TraceID, nil), tenant{ID: 1}, account{Login: "a"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "sample-check") {
		t.Fatal(w.Body.String())
	}
	open := func(id int64, login string, want int) string {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", "/sandbox?trace="+turn.TraceID, nil), tenant{ID: id}, account{Login: login, Role: "admin"})
		if w.Code != want {
			t.Fatal("trace status", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if html := open(1, "a", 200); !strings.Contains(html, "sample-debug-data") || !strings.Contains(html, "preview-debug") {
		t.Fatal("incomplete debug", html)
	}
	open(1, "b", 404)
	open(2, "a", 404)
	if _, err = db.Exec("UPDATE tenant_debug_settings SET enabled=false WHERE tenant_id=1"); err != nil {
		t.Fatal(err)
	}
	open(1, "a", 404)
	request(1, "a", "action=clear&revision="+rev, 303)
	if check() != 0 {
		t.Fatal("late check restored")
	}

	request(1, "a", body+"&revision="+rev, 409)
	if strings.Contains(request(1, "a", "", 200), "isolated-test") {
		t.Fatal("clear")
	}
	trace := botID()
	sandboxLog(db, 1, botTurn{TraceID: trace, Events: []botEvent{{Component: "router", Result: "error", Reason: "safe_failure"}, {Component: "handoff", Result: "ok"}, {Component: "router", Result: "error", LogID: 1}}})
	var count int
	if err = db.QueryRow("SELECT count(*) FROM app_alerts WHERE tenant_id=1 AND trace=$1 AND detail LIKE '%safe_failure%'", trace).Scan(&count); err != nil || count != 1 {
		t.Fatal("logs", count, err)
	}
}
