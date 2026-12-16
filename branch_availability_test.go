package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

type branchMenuFixture struct {
	baseRankCatalog
	menus map[int64][]BookingService
	failed int64
	reads []int64
}

func (c *branchMenuFixture) GetBranches(ctx context.Context) ([]BookingBranch, error) {
	b, _ := c.sakkoCatalog.GetBranches(ctx)
	return append(b, BookingBranch{ID: 3, Name: "Говорова 50/1", TimeZone: "Europe/Moscow"}), nil
}

func (c *branchMenuFixture) GetServices(_ context.Context, id int64) ([]BookingService, error) {
	c.reads = append(c.reads, id)
	if id == c.failed {
		return nil, errors.New("private provider response")
	}
	return c.menus[id], nil
}

func TestBranchAvailability(t *testing.T) {
	c := &branchMenuFixture{menus: map[int64][]BookingService{
		1: {{ID: 14, Name: "Женская стрижка"}},
		2: {{ID: 12, Name: "Мужская стрижка — Топ-мастер"}, {ID: 13, Name: "Мужская стрижка — Мастер-эксперт"}},
		3: {{ID: 11, Name: "Мужская стрижка"}},
	}}
	c.counts = map[int64]int{12: 21, 13: 44}
	run := func(prev botState, d botDecision, msg string) botTurn {
		c.reads = nil
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(context.Background(), sandboxCatalog{c}, model, prev, msg, botID(), time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC), false)
	}
	request := botDecision{RequestedService: "мужская стрижка", Date: "2026-12-14", After: "13:00"}
	first := run(botState{}, request, "На завтра после обеда запишите")
	if first.State.Step != "branch" || strings.Contains(first.Reply, "Сакко") || !strings.Contains(first.Reply, "Гоголя") || !strings.Contains(first.Reply, "Говорова") {
		t.Fatal(first.State.Step, first.Reply, c.reads)
	}
	second := run(first.State, botDecision{BranchIDs: []int64{1}}, "Сакко")
	if second.State.ExpectedAnswerFor != "branch" || second.State.Branch.ID != 0 || second.State.Date != request.Date ||
		second.State.After != request.After || second.State.RequestedService != request.RequestedService ||
		!strings.Contains(second.Reply, "Сакко") || !strings.Contains(second.Reply, "Гоголя") || !strings.Contains(second.Reply, "Говорова") ||
		!slices.Equal(c.reads, []int64{1, 2, 3}) || c.lookups != 0 || len(c.searches) != 0 {
		t.Fatal(second.State, second.Reply, c.reads)
	}
	third := run(second.State, botDecision{BranchIDs: []int64{2}}, "Гоголя")
	if c.lookups != 1 || len(third.State.Options) == 0 || third.State.Options[0].ServiceID != 13 || third.State.Options[0].BranchID != 2 {
		t.Fatal(third.State, third.Reply, c.reads)
	}
	request.BranchIDs = []int64{1}
	delete(c.menus, 3)
	only := run(botState{}, request, "Сакко")
	if !strings.Contains(only.Reply, "Гоголя") || strings.Contains(only.Reply, "Говорова") {
		t.Fatal(only.Reply)
	}
	delete(c.menus, 2)
	none := run(botState{}, request, "Сакко")
	if none.Reply != renderBotPrompt("service_missing_in_network", "{service}", "Мужская стрижка") || none.State.Step != "service" {
		t.Fatal(none.Reply)
	}
	c.failed = 2
	failed := run(botState{}, request, "Сакко")
	if failed.State.Handoff == nil || !slices.ContainsFunc(failed.Events, func(e botEvent) bool {
		return e.Component == "service-catalog-read" && e.Result == "error" && e.Reason == "catalog_unavailable" && !strings.Contains(e.Detail, "private")
	}) {
		t.Fatal(failed.Reply, failed.Events)
	}
}

func TestProposeOnlyMatchingBranch(t *testing.T) {
	const service = "Снятие наращенных ресниц"
	c := &branchMenuFixture{menus: map[int64][]BookingService{
		1: {{ID: 11, Name: "Ламинирование ресниц"}},
		2: {{ID: 12, Name: service}},
		3: {{ID: 13, Name: service}},
	}}
	run := func(prev botState, choice botDecision, msg string) botTurn {
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, choice}
		return botRun(context.Background(), sandboxCatalog{c}, model, prev, msg, botID(), time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC), false)
	}
	request := botDecision{RequestedService: "снятие ресниц", Date: "2026-12-14"}
	two := run(botState{}, request, "Снятие ресниц завтра")
	if two.State.ProposedBranchID != 0 || !strings.Contains(two.Reply, "Гоголя") || !strings.Contains(two.Reply, "Говорова") || strings.Contains(two.Reply, "Сакко") {
		t.Fatal(two.Reply)
	}
	delete(c.menus, 3)
	one := run(botState{}, request, "Снятие ресниц завтра")
	if one.State.ProposedBranchID != 2 || one.State.Branch.ID != 0 || one.State.Step != "branch" ||
		!strings.Contains(one.Reply, "Гоголя") || strings.Contains(one.Reply, "Говорова") || strings.Contains(one.Reply, "Сакко") {
		t.Fatal(one.State.Step, one.State.ProposedBranchID, one.Reply)
	}
	for _, yes := range []botDecision{{BranchIDs: []int64{2}}, {Confirm: true}} {
		next := run(one.State, yes, "да")
		if next.State.ProposedBranchID != 0 || next.State.Branch.ID != 2 || next.State.Date != request.Date || len(next.State.Options) == 0 || next.State.Selected != nil {
			t.Fatal(next.State.Step, next.State.Branch.ID, next.State.Date, next.Reply)
		}
	}
	c.menus[1] = []BookingService{{ID: 11, Name: "Уход за ресницами"}}
	exact := run(botState{}, botDecision{RequestedService: "уход за ресницами"}, "Уход за ресницами")
	if exact.State.ProposedBranchID != 1 || !strings.Contains(exact.Reply, "Сакко") {
		t.Fatal(exact.Reply)
	}
}

func TestBranchAvailabilityPolicy(t *testing.T) {
	matrix := activeSpecBundle.Sources[transitionSpecPath]
	const guard = "- {id: service_absent, all: [service_absent_in_branch], action: offer_other_branches}"
	if _, err := loadBookingDecisions(strings.Replace(matrix, guard, strings.Replace(guard, "service_absent_in_branch", "ranking_enabled", 1), 1)); err == nil {
		t.Fatal("accepted branch switch without verified absence")
	}
	decisions, err := loadBookingDecisions(strings.Replace(matrix, guard, "", 1))
	if err != nil || selectBookingDecision(decisions["base_service_fallback"], map[string]bool{"service_absent_in_branch": true}).Action != "ask_service" {
		t.Fatal("changed matrix ignored", err)
	}
	src := activeSpecBundle.Sources[servicePolicyPath]
	const key = "check_before_branch_question: true"
	var p baseServicePolicy
	if err := p.compile(strings.Replace(src, key, "", 1), activeSpecBundle.bookingContext.Levels); err == nil || !strings.Contains(err.Error(), "check_before_branch_question") {
		t.Fatal(err)
	}
	if err := p.compile(strings.Replace(src, key, "check_before_branch_question: false", 1), activeSpecBundle.bookingContext.Levels); err != nil {
		t.Fatal(err)
	}
	old := activeSpecBundle.baseServices
	defer func() { activeSpecBundle.baseServices = old }()
	activeSpecBundle.baseServices = p
	c := &branchMenuFixture{}
	model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, botDecision{RequestedService: "мужская стрижка"}}
	turn := botRun(context.Background(), c, model, botState{}, "Мужская стрижка", botID(), time.Now(), false)
	if len(c.reads) != 0 || !strings.Contains(turn.Reply, "Сакко") {
		t.Fatal(c.reads, turn.Reply)
	}
}
