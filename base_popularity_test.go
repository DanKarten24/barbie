package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type baseRankCatalog struct {
	sakkoCatalog
	menu     []BookingService
	counts   map[int64]int
	fail     bool
	lookups  int
	branch   int64
	ranked   []int64
	searches []BookingSlotQuery
}

func (c *baseRankCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return c.menu, nil
}

func (c *baseRankCatalog) GetMasters(_ context.Context, _ int64, service int64) ([]BookingMaster, error) {
	var staff []BookingMaster
	for _, m := range []BookingMaster{
		{ID: 1, Name: "Алиса", Specialization: "Топ-мастер", ServiceIDs: []int64{12}},
		{ID: 2, Name: "Лидия", Specialization: "Мастер-эксперт", ServiceIDs: []int64{13}},
		{ID: 3, Name: "Алла", Specialization: "Мастер", ServiceIDs: []int64{11}},
	} {
		if service == 0 || slices.Contains(m.ServiceIDs, service) {
			staff = append(staff, m)
		}
	}
	return staff, nil
}

func (c *baseRankCatalog) serviceCounts(_ context.Context, branch int64, ids []int64) (map[int64]int, error) {
	c.lookups++
	c.branch = branch
	c.ranked = slices.Clone(ids)
	if c.fail {
		return nil, errors.New("test popularity unavailable")
	}
	return c.counts, nil
}

func (c *baseRankCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.searches = append(c.searches, q)
	staff, _ := c.GetMasters(ctx, q.BranchID, q.ServiceID)
	if len(staff) != 1 {
		return nil, nil
	}
	slots, err := c.sakkoCatalog.SearchAvailableSlots(ctx, q)
	for i := range slots {
		slots[i].MasterID = staff[0].ID
	}
	return slots, err
}

func TestBasePopularityRouting(t *testing.T) {
	base := BookingService{ID: 11, Name: "Мужская стрижка"}
	top := BookingService{ID: 12, Name: "Мужская стрижка — Топ-мастер"}
	expert := BookingService{ID: 13, Name: "Мужская стрижка — Мастер-эксперт"}
	tiers := []BookingService{top, expert}
	for _, tc := range []struct {
		name                     string
		menu                     []BookingService
		level, master            string
		nearest, tie, fail, rank bool
		want                     int64
	}{
		{name: "exact base wins", menu: []BookingService{top, expert, base}, want: 11},
		{name: "duplicate base needs clarification", menu: []BookingService{top, expert, base, {ID: 16, Name: base.Name}}},
		{name: "unrelated services only"},
		{name: "only one matching tier", menu: []BookingService{top}, want: 12},
		{name: "ranked alternatives", menu: tiers, rank: true, want: 13},
		{name: "flexible search", menu: tiers, rank: true, nearest: true, want: 13},
		{name: "tie uses first title in ranking", menu: tiers, rank: true, tie: true, want: 13},
		{name: "lookup failure without debug", menu: tiers, rank: true, fail: true},
		{name: "explicit tier", menu: tiers, level: "top", want: 12},
		{name: "unavailable explicit tier", menu: []BookingService{expert}, level: "top"},
		{name: "explicit master", menu: tiers, master: "Алиса", want: 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &baseRankCatalog{fail: tc.fail, menu: append(slices.Clone(tc.menu),
				BookingService{ID: 14, Name: "Женская стрижка"},
				BookingService{ID: 15, Name: "Мужская стрижка -20% Welcome-услуга"}),
				counts: map[int64]int{12: 21, 13: 44, 14: 500, 15: 250}}
			if tc.tie {
				c.counts[12] = 44
			}
			d := botDecision{BranchIDs: []int64{2}, RequestedService: "мужская стрижка", Date: "2026-12-14", MasterLevel: tc.level, RequestedMaster: tc.master}
			if tc.nearest {
				d.Date = ""
				d.Nearest = true
			}
			model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
			turn := botRun(context.Background(), c, model, botState{}, "Запишите на мужскую стрижку", botID(), time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC), false)
			if tc.rank {
				slices.Sort(c.ranked)
				if c.lookups != 1 || c.branch != 2 || !slices.Equal(c.ranked, []int64{12, 13}) {
					t.Fatalf("reads=%d branch=%d candidates=%v", c.lookups, c.branch, c.ranked)
				}
			} else if c.lookups != 0 {
				t.Fatal("unexpected popularity lookup")
			}
			logged := slices.ContainsFunc(turn.Events, func(e botEvent) bool {
				return e.Component == "service-popularity" && e.Result == "error" && e.Reason != ""
			})
			if logged != tc.fail {
				t.Fatalf("popularity error event=%v", logged)
			}
			if tc.want == 0 {
				if len(c.searches) != 0 || turn.State.Step != "service" || turn.Reply == "" {
					t.Fatalf("expected clarification; step=%s searches=%v", turn.State.Step, c.searches)
				}
				return
			}
			if len(c.searches) == 0 || len(turn.State.Options) == 0 {
				t.Fatalf("missing offer: %s %s", turn.State.Step, turn.Reply)
			}
			for _, q := range c.searches {
				if q.ServiceID != tc.want || q.BranchID != 2 || tc.master != "" && q.MasterID != 1 {
					t.Fatalf("unexpected slot query %+v", q)
				}
			}
		})
	}
}
