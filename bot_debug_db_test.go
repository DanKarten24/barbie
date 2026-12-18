package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Opt in only in an empty, disposable PostgreSQL instance on loopback.
func TestDebugArchivePostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_ARCHIVE_DB") != "1" {
		t.Skip("requires disposable archive_test database")
	}
	db, err := sql.Open("pgx", "postgres://postgres@127.0.0.1:5432/archive_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var empty bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('tenants') IS NULL").Scan(&empty); err != nil || !empty {
		t.Fatal("expected empty test database", err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other'),('disabled','Disabled');
		INSERT INTO tenant_debug_settings(tenant_id,enabled,changed_by) VALUES (1,true,'test'),(2,true,'test'),(3,false,'test');
	`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Microsecond)
	id, trace := botID(), botID()
	turn := botTurn{TraceID: trace, CreatedAt: now, Reply: "Сводка", State: botState{Version: 1},
		Payloads: []botPayload{{Event: 1, Request: strings.Repeat("x", 150000)+"tail", Response: "sample-response"}}}
	for _, tenantID := range []int64{1, 2, 3} {
		if err := insertBotDebugTrace(ctx, db, tenantID, "dialog_replay", "test", id, 42, turn); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("got %d, want %d: %s (%v)", got, want, query, err)
		}
	}
	count("SELECT count(*) FROM bot_debug_traces", 2)
	count("SELECT count(*) FROM bot_debug_traces WHERE tenant_id=3", 0)
	count("SELECT count(*) FROM pilot_turns", 0)
	var request string
	var expires time.Time
	err = db.QueryRowContext(ctx, `SELECT payloads->0->>'Request', expires_at FROM bot_debug_traces
		WHERE tenant_id=1 AND trace_id=$1 AND source='dialog_replay' AND through_message_id=42`, trace).Scan(&request, &expires)
	if err != nil || request != turn.Payloads[0].Request || !expires.Equal(botDebugExpiry(now)) {
		t.Fatal("archive payload or expiry mismatch", err)
	}
	turn.TraceID = botID()
	if _, err = db.ExecContext(ctx, "INSERT INTO pilot_conversations(tenant_id,login,id,source) VALUES(1,'test',$1,'fixture')", id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO pilot_turns(tenant_id,login,conversation_id,version,request_id,turn) VALUES(1,'test',$1,1,$2,'{}')", id, turn.TraceID); err != nil {
		t.Fatal(err)
	}
	if err := insertBotDebugTrace(ctx, db, 1, "test_panel", "test", id, 0, turn); err != nil {
		t.Fatal(err)
	}
	payload := func(owner int64, login string) int {
		req := httptest.NewRequest("GET", "/bot/debug?id="+id+"&version=1&event=1", nil)
		w := httptest.NewRecorder()
		showBotPayload(db)(w, req, tenant{ID: owner}, account{Login: login})
		return w.Code
	}
	if payload(1, "test") != 200 || payload(2, "test") != 404 || payload(1, "other") != 404 {
		t.Fatal("unexpected archive access")
	}
	if !cleanupBotDebug(ctx, db, expires.Add(-time.Microsecond)) {
		t.Fatal("early cleanup failed")
	}
	count("SELECT count(*) FROM bot_debug_traces", 3)
	if !cleanupBotDebug(ctx, db, expires) {
		t.Fatal("seven-day cleanup failed")
	}
	count("SELECT count(*) FROM bot_debug_traces", 0)
	count("SELECT count(*) FROM pilot_turns", 1)
	failed := botRun(ctx, levelDirectory{err: errors.New("private upstream text")},
		scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}}},
		botState{}, "Анна топ? На Арбате", botID(), now, false)
	logUnsavedEvents(db, 3, failed)
	count("SELECT count(*) FROM app_alerts WHERE tenant_id=3 AND component='staff-directory-read' AND trace='"+failed.TraceID+"' AND NOT important AND detail NOT LIKE '%private%'", 1)
	count("SELECT count(*) FROM app_alerts WHERE tenant_id IS DISTINCT FROM 3 AND component='staff-directory-read'", 0)
}
