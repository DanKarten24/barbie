package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type rankedCatalog struct {
	lashCatalog
	query *popularityQuery
	counts map[int64]int
	fail   bool
}

func (b rankedCatalog) serviceCounts(_ context.Context, q popularityQuery) (map[int64]int, error) {
	if b.query != nil {
		*b.query = q
	}
	if b.fail {
		return nil, errors.New("test")
	}
	return b.counts, nil
}

type rankModel struct{ alternativeFixtureModel }

func (m rankModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botServiceInstruction {
		return botDecision{CandidateIDs: []int64{11, 12}}, botUsage{}, nil
	}
	return m.alternativeFixtureModel.Extract(ctx, instruction, in)
}
func TestPopularityRouting(t *testing.T) {
	b := rankedCatalog{counts: map[int64]int{11: 20, 12: 50, 13: 1000}}
	m := rankModel{alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, botDecision{RequestedService: "уголки с эффектом", BranchIDs: []int64{2}, Nearest: true}}}
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	run := func() botTurn {
		return botRun(context.Background(), sandboxCatalog{b}, m, botState{}, "уголки с эффектом", botID(), now, false)
	}
	turn := run()
	if len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != 12 || turn.State.RequestedService != "уголки с эффектом" {
		t.Fatalf("bad pick %s %s", turn.State.Step, turn.Reply)
	}
	b.fail = true
	turn = run()
	for _, e := range turn.Events {
		if e.Component == "service-popularity" && e.Result == "error" && len(turn.State.Options) == 0 {
			return
		}
	}
	t.Fatal("missing error without debug or unsafe fallback")
}
func TestPopularityLimits(t *testing.T) {
	b := rankedCatalog{}
	services, _ := b.GetServices(context.Background(), 1)
	in := botModelInput{Services: services}
	for _, tc := range []struct {
		a, b, c int
		want    int64
	}{{84, 28, 21, 11}, {18, 17, 4, 11}, {11, 10, 9, 11}, {10, 9, 0, 11}, {10, 10, 0, 12}, {1, 0, 0, 11}, {0, 0, 0, 0}, {0, 31, 3, 12}} {
		b.counts = map[int64]int{11: tc.a, 12: tc.b, 13: tc.c}
		got, _, err := activeSpecBundle.baseServices.Popularity.choose(context.Background(), b, in, []int64{11, 12, 13})
		if err != nil || got != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	for _, ids := range [][]int64{{11, 11}, {11, 4321}} {
		if id, _, err := activeSpecBundle.baseServices.Popularity.choose(context.Background(), b, in, ids); id != 0 || err == nil {
			t.Fatal(ids)
		}
	}
}
func TestPopularityScopeSpec(t *testing.T) {
	src := activeSpecBundle.Sources[servicePolicyPath]
	for _, value := range []string{"scope: branch", "scope: organization", "scope: global", ""} {
		var policy baseServicePolicy
		err := policy.compile(strings.Replace(src, "scope: organization", value, 1), activeSpecBundle.bookingContext.Levels)
		if value == "" || value == "scope: global" {
			if err == nil || !strings.Contains(err.Error(), "popularity.scope") {
				t.Fatal(value, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var query popularityQuery
		b := rankedCatalog{query: &query, counts: map[int64]int{11: 2, 12: 1}}
		menu, _ := b.GetServices(context.Background(), 1)
		id, _, err := policy.Popularity.choose(context.Background(), b, botModelInput{Services: menu}, []int64{11, 12})
		if err != nil || id != 11 || "scope: "+query.Scope != value || len(query.Names) != 2 || query.Names[0] != serviceKey(menu[0].Name) {
			t.Fatal("changed scope ignored", id, query, err)
		}
	}
}

func TestPopularityAllStatuses(t *testing.T) {
	d := dailyCounts{}
	for _, a := range []int{-1, 0, 1, 2} {
		r := popularityRecord{Attendance: a, Services: []ycService{{ID: 1}, {ID: 1}, {ID: 2}}}
		if a == -1 {
			r.Deleted = []byte("true")
		}
		d.add(r)
	}
	if len(d) != 2 {
		t.Fatal(d)
	}
	for _, c := range d {
		if c.Bookings != 4 || c.Deleted != 1 || c.Attended != 1 || c.Missed != 1 || c.Confirmed != 1 {
			t.Fatal(c)
		}
	}
}
func TestPopularityBackoff(t *testing.T) {
	old := popularityPause.Swap(0)
	defer popularityPause.Store(old)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "90"); w.WriteHeader(429) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	res, err := retryYClients(server.Client(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if time.Until(time.Unix(0, popularityPause.Load())) < 85*time.Second {
		t.Fatal("missing pause")
	}
}
func TestPopularityPostgres(t *testing.T) {
	if os.Getenv("BARBIE_TEST_RANK_DB") != "1" {
		t.Skip("requires disposable database")
	}
	db, err := sql.Open("pgx", "postgres://postgres@127.0.0.1:5432/rank_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO tenants(slug,name) VALUES ('first','First'),('other','Other');
 INSERT INTO yclients_branches(tenant_id,company_id,timezone) VALUES(1,111,'Europe/Moscow'),(2,222,'Europe/Moscow'),(1,333,'Europe/Moscow');
 INSERT INTO service_popularity_sync(tenant_id,branch_id) VALUES(1,1),(2,2),(1,3)`)
	if err != nil {
		t.Fatal(err)
	}
	b := yclientsBooking{tenantID: 1, store: credentialStore{db: db}}
	for _, n := range []int{8, 10} {
		err = publishPopularity(ctx, db, 1, 1, "Гоголя", "2026-09-16", "2026-12-14", "2026-12-14", dailyCounts{{"2026-12-14", 7}: {Title: "Снятие", Bookings: n}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct{ tenant, branch int64; n int }{{1, 3, 6}, {2, 2, 700}} {
		if err := publishPopularity(ctx, db, row.tenant, row.branch, "Другой", "2026-09-16", "2026-12-14", "2026-12-14", dailyCounts{
			{"2026-12-14", 17}: {Title: " СНЯТИЕ ", Bookings: row.n},
			{"2026-12-14", 18}: {Title: "Укладка", Bookings: 4},
		}); err != nil {
			t.Fatal(err)
		}
	}
	q := popularityQuery{Branch: 1, Scope: "organization", IDs: []int64{7, 8}, Names: []string{"снятие", "укладка"}}
	counts, err := b.serviceCounts(ctx, q)
	if err != nil || counts[7] != 16 || counts[8] != 4 || len(counts) != 2 {
		t.Fatal(counts, err)
	}
	q.Scope = "branch"
	counts, err = b.serviceCounts(ctx, q)
	if err != nil || counts[7] != 10 || len(counts) != 1 {
		t.Fatal(counts, err)
	}
	b.tenantID = 2
	q.Scope = "organization"
	counts, err = b.serviceCounts(ctx, q)
	if err != nil || len(counts) != 0 {
		t.Fatal(counts, err)
	}
	for _, id := range []int64{1, 2} {
		w := httptest.NewRecorder()
		showPopularity(db)(w, httptest.NewRequest("GET", "/popularity?branch=999&q=unused", nil), tenant{ID: id}, account{})
		// The shared navigation has a timezone selector, independent of report filters.
		_, report, found := strings.Cut(w.Body.String(), `<main class="pop-main"`)
		if !found {
			t.Fatal("missing popularity report", w.Code)
		}
		for _, removed := range []string{"pop-filters", "← Настройки", "<select", `name="q"`} {
			if strings.Contains(report, removed) {
				t.Fatalf("unexpected control %q", removed)
			}
		}
		if !strings.Contains(w.Body.String(), "sidebar-menu") || strings.Count(w.Body.String(), "</th>") != 4 || !strings.Contains(w.Body.String(), "По сети") ||
			strings.Contains(w.Body.String(), "<strong>16</strong>") != (id == 1) {
			t.Fatal("missing menu, network totals or four-column table", w.Code)
		}
		if w.Code != 200 || strings.Contains(w.Body.String(), "Снятие") != (id == 1) {
			t.Fatal(id, w.Code)
		}
	}
}
