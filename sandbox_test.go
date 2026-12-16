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
	p.Lines = append(p.Lines, sandboxLine{Role: "bot", ID: botID(), At: at, Text: turn.Reply, Turn: &turn})
	var b strings.Builder
	if err := panelTemplates.ExecuteTemplate(&b, "sandbox.html", p); err != nil || !strings.Contains(b.String(), turn.TraceID) {
		t.Fatal("render", err)
	}
	if !add("client", "раньше", "2026-12-07T08:59") || len(p.Lines) != 3 || p.Lines[0].Text != "раньше" {
		t.Fatal("stale answer")
	}
	if !p.apply(url.Values{"action": {"edit"}, "id": {p.Lines[0].ID}, "role": {"operator"}, "at": {"2026-12-07T09:01"}, "text": {"позже"}}, time.UTC) || p.Lines[2].Text != "позже" {
		t.Fatal("edit")
	}
	if !p.apply(url.Values{"action": {"run"}, "id": {p.Lines[1].ID}}, time.UTC) || len(p.Lines) != 2 {
		t.Fatal("prefix")
	}
	if !p.apply(url.Values{"action": {"delete"}, "id": {p.Lines[0].ID}}, time.UTC) || len(p.Lines) != 1 {
		t.Fatal("delete")
	}
}

func TestSandboxAdmin(t *testing.T) {
	for _, admin := range []bool{false, true} {
		var b strings.Builder
		if err := panelTemplates.ExecuteTemplate(&b, "dialog-list", panelPage{Admin: admin}); err != nil || strings.Contains(b.String(), "/sandbox") != admin {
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
	handler := showSandbox(db, credentialStore{})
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
	request(1, "a", "action=clear&revision="+rev, 303)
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
