package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHistorySyncResume(t *testing.T) {
	ctx := context.Background()
	calls := 0
	read := func(_ context.Context, source, cursor string) (historyPage, error) {
		calls++
		i := 0
		if cursor != "" {
			i, _ = strconv.Atoi(cursor)
		}
		next := ""
		if i < 10 {
			next = strconv.Itoa(i + 1)
		}
		return historyPage{Next: next, Messages: []dialogMessage{
			{Timestamp: time.Unix(int64(1000-i), 0).UTC().Format(time.RFC3339), Channel: "1", ID: strconv.Itoa(i)},
		}}, nil
	}
	rows, checkpoint, err := fetchHistorySource(ctx, read, "1.token", historyPosition{}, true)
	if err != nil || len(rows) != 8 || checkpoint.Next != "8" {
		t.Fatal(len(rows), checkpoint, err)
	}
	rows, checkpoint, err = fetchHistorySource(ctx, read, "1.newtoken", checkpoint, false)
	if err != nil || len(rows) != 4 || rows[1].ID != "8" || checkpoint.Next != "" {
		t.Fatal(len(rows), checkpoint, err)
	}
	calls = 0
	_, _, err = fetchHistorySource(ctx, read, "1.newtoken", checkpoint, false)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	loop := func(context.Context, string, string) (historyPage, error) { return historyPage{Next: "1"}, nil }
	if _, saved, err := fetchHistorySource(ctx, loop, "1.token", checkpoint, true); !errors.Is(err, errHistoryLoop) || saved != checkpoint {
		t.Fatal("bad cursor committed", err)
	}
}

// Opt-in on a disposable PostgreSQL instance in an isolated network namespace.
func TestHistorySyncPostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_HISTORY_DB") != "1" {
		t.Skip("requires disposable history_test database")
	}
	db, err := sql.Open("pgx", "postgres://postgres@127.0.0.1:5432/history_test?sslmode=disable")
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
		INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other');
		INSERT INTO tenant_debug_settings(tenant_id,enabled,changed_by) VALUES (1,false,'test'),(2,false,'test');
	`); err != nil {
		t.Fatal(err)
	}
	key := dialogKey{"umnico", "12", "34"}
	at := time.Now().UTC().Truncate(time.Millisecond)
	in := incomingMessage{AccountID: "12", ConversationID: "34", ChannelID: "7", MessageID: "10", Text: "new", WebhookID: "102", SentAt: at}
	for _, tenant := range []int64{1, 2} {
		if err := saveIncomingMessage(ctx, db, tenant, key.Provider, in); err != nil {
			t.Fatal(err)
		}
	}
	body := "old"
	read := func(ctx context.Context, source, cursor string) (historyPage, error) {
		if source == "" {
			return historyPage{Sources: []string{"7.proof", "8.proof"}}, nil
		}
		return historyPage{Messages: []dialogMessage{
			{Channel: source[:1], ID: "10", Timestamp: at.Format(time.RFC3339Nano), Text: "new"},
			{Channel: source[:1], ID: "9", Timestamp: at.Add(-time.Hour).Format(time.RFC3339Nano), Outgoing: true, Text: body},
		}}, nil
	}
	s, err := refreshHistory(ctx, db, 1, key, read)
	if err != nil || !s.Complete || s.Added != 1 || s.Updated != 0 || s.Total != 2 || s.Fetched != 4 {
		t.Fatal(s, err)
	}
	in.MessageID, in.WebhookID, in.ChannelID, in.Outgoing, in.SentAt, in.Text = "9", "103", "8", true, at.Add(-time.Hour), body
	if err := saveIncomingMessage(ctx, db, 1, key.Provider, in); err != nil {
		t.Fatal(err)
	}
	body = "edited"
	s, err = refreshHistory(ctx, db, 1, key, read)
	if err != nil || !s.Complete || s.Added != 0 || s.Updated != 1 || s.Total != 2 {
		t.Fatal(s, err)
	}
	lines, err := loadDialogMessages(ctx, db, 1, key, 0, 0)
	if err != nil || len(lines) != 2 || lines[0].Text != body || !lines[0].Outgoing || lines[1].Text != "new" {
		t.Fatal(lines, err)
	}
	lines, err = loadDialogMessages(ctx, db, 2, key, 0, 0)
	if err != nil || len(lines) != 1 {
		t.Fatal("tenant isolation", err)
	}
	ctx = context.WithValue(ctx, bookingTraceKey{}, "sync-test")
	if _, err := db.ExecContext(ctx, "ALTER TABLE messages ADD CONSTRAINT sync_test CHECK(body<>'sensitive')"); err != nil {
		t.Fatal(err)
	}
	body = "sensitive"
	s, err = refreshHistory(ctx, db, 1, key, read)
	if err == nil || s.Complete || s.Updated != 0 {
		t.Fatal("expected write error", s, err)
	}
	var total, local int
	var detail string
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER(WHERE tenant_id=1), min(detail) FROM app_alerts WHERE trace='sync-test'`).Scan(&total, &local, &detail); err != nil ||
		total != 1 || local != 1 || strings.Contains(detail, body) || !strings.Contains(detail, "save_history") {
		t.Fatal("expected isolated sanitized log without debug", err, total, local, detail)
	}
}
