package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestStaffBookable(t *testing.T) {
	var staff []ycStaff
	if err := json.Unmarshal([]byte(`[{"id":1,"bookable":false},{"id":2,"bookable":true},{"id":3},{"id":0,"bookable":true}]`), &staff); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, true, true, false} {
		if staff[i].available() != want {
			t.Fatalf("staff %d: want available=%v", i, want)
		}
	}
}

type staffAvailabilityCatalog struct {
	botFixture
	failed, missing int64
	hours           map[int64]string
}

func (c staffAvailabilityCatalog) services(_ context.Context, company, master int64) ([]BookingService, error) {
	if master != company+10 {
		return nil, bookingError(BookingInvalidInput)
	}
	if company == c.missing {
		return nil, nil
	}
	return []BookingService{{ID: company + 20, Name: "Мужская стрижка — Топ-мастер"}}, nil
}

func (c staffAvailabilityCatalog) SearchAvailableSlots(_ context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	if q.BranchID == c.failed || q.ServiceID != q.BranchID+20 || q.MasterID != q.BranchID+10 {
		return nil, bookingError(BookingUnavailable)
	}
	hour := c.hours[q.BranchID]
	if hour == "" {
		return nil, nil
	}
	start, err := time.Parse(time.DateTime, q.Date+" "+hour+":00")
	if err != nil {
		return nil, err
	}
	return []BookingSlot{{q.BranchID, q.ServiceID, q.MasterID, start, start.Add(time.Hour)}}, nil
}

func TestStaffAvailability(t *testing.T) {
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"GenderHint": {Value: "мужской"}})
	matches := []staffBranchMatch{
		{BookingBranch{ID: 1, CompanyID: 1}, BookingMaster{ID: 11}},
		{BookingBranch{ID: 2, CompanyID: 2}, BookingMaster{ID: 12}},
	}
	state := botState{RequestedService: "стрижка", Date: "2030-12-22"}
	c := staffAvailabilityCatalog{hours: map[int64]string{2: "10:00"}}
	check := func(want ...int64) {
		t.Helper()
		got, err := filterStaffAvailability(ctx, c, matches, state)
		if err != nil || len(got) != len(want) {
			t.Fatalf("got %v, %v want %v", got, err, want)
		}
		for i, branch := range want {
			if got[i].branch.ID != branch {
				t.Fatalf("got branch %d, want %d", got[i].branch.ID, branch)
			}
		}
	}
	check(2)
	c.hours[1] = "12:00"
	check(1, 2)
	state.PreferredTime = "12:00"
	check(1)
	state.PreferredTime = ""
	c.failed = 2
	if got, err := filterStaffAvailability(ctx, c, matches, state); err == nil || len(got) != 0 {
		t.Fatal("partial lookup must not choose a branch")
	}
	c.failed, c.hours = 0, nil
	check(1, 2)
	c.missing = 1
	check(2)
	state.Date = ""
	check(2)
}
