package main

import (
	"context"
	"slices"
	"testing"
	"time"
)

type sandboxMemoryRecorder struct{ seen []memoryLine }

func (m *sandboxMemoryRecorder) remember(_ context.Context, in memoryInput) (memoryPatch, botUsage, error) {
	m.seen = append(m.seen, in.New...)
	return memoryPatch{}, botUsage{}, nil
}

func TestSandboxMemoryWithoutDatabase(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, organizationLocation(ctx))
	req := memoryRequest{botID: "test", sandbox: []memoryLine{
		{"1", "client", "Здравствуйте", now.Add(-2 * time.Minute)},
		{"2", "operator", "Какая услуга нужна?", now.Add(-time.Minute)},
		{"3", "client", "Маникюр", now},
	}}
	model := new(sandboxMemoryRecorder)
	turn := botTurn{CreatedAt: now.AddDate(0, 0, 1), ReferenceAt: now}
	got, err := req.resolve(ctx, model, &turn)
	if err != nil || got.Processed != 3 || !slices.Equal(model.seen, req.sandbox) ||
		!got.greetingAt.IsZero() || len(got.Recent) == 0 || got.Recent[len(got.Recent)-1].Role != "operator" {
		t.Fatalf("sandbox history: %+v, %v", got, err)
	}
	if err := req.rememberDerivedBranch(ctx, got, BookingBranch{ID: 1, Name: "Арбат"}, "staff", now); err != nil || got.After["Branch"].BranchID != 1 {
		t.Fatalf("branch: %+v, %v", got.After, err)
	}
	got.After["Service"] = memoryFact{Source: "3", Value: "Маникюр"}
	fact := got.After["Service"]
	fact.CatalogID = 1
	if err := req.saveCatalogFact(ctx, got, "Service", fact); err != nil || got.After["Service"] != fact {
		t.Fatalf("service: %+v, %v", got.After, err)
	}
	req.sandbox = req.sandbox[2:]
	fresh, err := req.resolve(ctx, model, &turn)
	if err != nil || fresh.Processed != 1 || len(fresh.After) != 0 || !fresh.greetingAt.Equal(now) {
		t.Fatalf("fresh history: %+v, %v", fresh, err)
	}
	req.sandbox = []memoryLine{}
	if _, err := req.resolve(ctx, model, &turn); err == nil {
		t.Fatal("empty history must fail without a database read")
	}
}
