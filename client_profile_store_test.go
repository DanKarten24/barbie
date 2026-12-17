package main

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

type profileHistoryFixture struct {
	Booking
	rows    []BookingAppointment
	queries []BookingClientQuery
	failure error
}

func (f *profileHistoryFixture) GetVisitHistory(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	f.queries = append(f.queries, q)
	return f.rows, f.failure
}

func TestClientProfileVisitDelta(t *testing.T) {
	now := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour)
	past := now.AddDate(0, 0, -activeSpecBundle.profile.OverlapDays-2)
	row := func(id int64, at time.Time) BookingAppointment {
		return BookingAppointment{ID: id, BranchID: 1, StartAt: at, Attendance: 1}
	}
	book := &profileHistoryFixture{rows: []BookingAppointment{
		row(2, recent), row(2, recent), row(3, now), row(4, now.Add(time.Hour)),
		{BranchID: 2, ID: 5, StartAt: recent, Attendance: 1},
		{BranchID: 1, ID: 6, StartAt: recent, Attendance: -1},
	}}
	saved := []BookingAppointment{row(1, past), row(2, past), row(7, recent)}
	rows, err := readProfileVisits(context.Background(), book, []BookingBranch{{ID: 1}}, "test", now, "delta", now, saved)
	if err != nil || len(rows) != 2 || rows[0].ID != 2 || !rows[0].StartAt.Equal(recent) || rows[1].ID != 1 {
		t.Fatal("overlap, cancellation, move, future or isolation", rows, err)
	}
}

// Run only in a dedicated temporary instance, separate from the history sync test.
func TestClientProfilePostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_PROFILE_DB") != "1" {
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
	exec := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
		INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other');
		INSERT INTO messaging_webhooks VALUES (1,'umnico','713');
		INSERT INTO dialog_profiles(tenant_id, provider, account_id, conversation_id, umnico_customer_id, umnico_phone, phone_updated_at)
		VALUES (1,'umnico','713','456','789','9990000001',now());
		INSERT INTO umnico_client_links(tenant_id,account_id,customer_id,company_id,client_id) VALUES (1,'713','789',900,10);
	`)
	t.Run("booking preferences", func(t *testing.T) {
		req := memoryRequest{tenant: 1, db: db, login: "test"}
		if _, err := db.ExecContext(ctx, `INSERT INTO conversation_memory(tenant_id,scope,digest,message_count,facts)
			SELECT id,$1,'choices',1,'{"Level":{"Value":"standard"}}' FROM tenants`, req.scope()); err != nil {
			t.Fatal(err)
		}
		snapshot := memoryResult{After: conversationFacts{}, digest: "choices"}
		choices := []BookingAlternative{{Preferences: []BookingPreference{{Field: "level", Preferred: []string{"standard", "top"}}}}}
		if err := req.rememberChoices(ctx, snapshot, choices, time.Now()); err != nil {
			t.Fatal(err)
		}
		var isolated bool
		if err := db.QueryRowContext(ctx, `SELECT count(*)=2 AND bool_and((facts ? 'Preferences')=(tenant_id=1) AND (facts ? 'Level')=(tenant_id=2))
			FROM conversation_memory WHERE scope=$1`, req.scope()).Scan(&isolated); err != nil || !isolated {
			t.Fatal("tenant isolation", err)
		}
		if err := req.rememberChoices(ctx, snapshot, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	const phone = "79990000001"
	s := credentialStore{db: db, webhookKey: []byte("test")}
	ctx = withDialogIdentity(ctx, db, s, 1, dialogKey{"umnico", "713", "456"}, "", "", false)
	ident := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	ident.source, ident.phone = "umnico", phone
	now := time.Now().UTC().Truncate(time.Second)
	book := &profileHistoryFixture{rows: []BookingAppointment{{
		ID: 11, BranchID: 1, VisitID: 2, Attendance: 1, StartAt: now.Add(-time.Hour),
		Services: []BookingService{{ID: 2, Name: "Услуга"}},
	}}}
	branches := []BookingBranch{{ID: 1, CompanyID: 900}}
	load := func(at time.Time, mode string, count int) {
		t.Helper()
		rows, source, err := s.clientVisits(ctx, 1, book, branches, phone, at)
		if err != nil || source != mode || len(rows) != count {
			t.Fatal("unexpected profile", source, len(rows), err)
		}
	}
	load(now, "full", 1)
	load(now.Add(time.Minute), "cache", 1)
	if _, _, err := s.clientVisits(ctx, 2, book, branches, phone, now); err == nil || len(book.queries) != 1 {
		t.Fatal("tenant isolation or cache miss")
	}
	var row string
	if err := db.QueryRowContext(ctx, "SELECT to_jsonb(p)::text FROM client_visit_profiles p").Scan(&row); err != nil ||
		strings.Contains(row, phone) || !strings.Contains(row, "Услуга") {
		t.Fatal("profile serialization", err)
	}
	delta := now.Add(time.Duration(activeSpecBundle.profile.RefreshHours) * time.Hour)
	ident.replay = true
	load(now.Add(-time.Hour), "replay", 0)
	load(now.Add(-time.Minute), "replay", 1)
	before := now.AddDate(0, 0, -5)
	load(before, "replay", 0)
	if len(book.queries) != 4 || book.queries[3].DateTo != before.Format(time.DateOnly) {
		t.Fatal("replay did not use historical window")
	}
	load(delta, "replay", 1)
	var after string
	if err := db.QueryRowContext(ctx, "SELECT to_jsonb(p)::text FROM client_visit_profiles p").Scan(&after); err != nil || after != row {
		t.Fatal("replay overwrote live cache", err)
	}
	ident.replay = false
	book.failure = bookingError(BookingUnavailable)
	if _, _, err := s.clientVisits(ctx, 1, book, branches, phone, delta); err == nil {
		t.Fatal("failed refresh not propagated")
	}
	book.failure = nil
	book.rows = nil
	load(delta.Add(time.Minute), "delta", 0)
	load(now.AddDate(0, 0, activeSpecBundle.profile.ReconcileDays+1), "full", 0)
	exec("UPDATE dialog_profiles SET umnico_phone='79990000002' WHERE tenant_id=1")
	load(now.AddDate(0, 0, activeSpecBundle.profile.ReconcileDays+1), "", 0)
	checkProfileIdentityDB(t, db)
}
