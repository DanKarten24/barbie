package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

type staffVisitCatalog struct {
	Booking
	rows    map[int64][]BookingAppointment
	queries []BookingClientQuery
	failAt  int64
}

func (c *staffVisitCatalog) GetVisitHistory(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	c.queries = append(c.queries, q)
	if q.BranchID == c.failAt {
		return nil, errors.New("unavailable")
	}
	return c.rows[q.BranchID], nil
}

func TestLastStaffVisit(t *testing.T) {
	now := time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC)
	const phone = "79991234567"
	one := BookingBranch{ID: 1, TimeZone: "UTC"}
	two := BookingBranch{ID: 2, TimeZone: "Asia/Tomsk"}
	candidates := []staffBranchMatch{
		{one, BookingMaster{ID: 11}},
		{two, BookingMaster{ID: 21}},
		{two, BookingMaster{ID: 22}},
		{BookingBranch{ID: 3}, BookingMaster{}},
	}
	visit := BookingAppointment{
		ID: 42, MasterID: 21, BranchID: 2, Attendance: 1, StartAt: now.Add(-48 * time.Hour),
		Services: []BookingService{{ID: 7, Name: "Стрижка"}},
	}
	recent := now.Add(-time.Hour)
	c := &staffVisitCatalog{rows: map[int64][]BookingAppointment{
		1: {
			{BranchID: 1, MasterID: 11, Attendance: 1, StartAt: now.Add(-72 * time.Hour)},
			{BranchID: 1, MasterID: 21, Attendance: 1, StartAt: recent},
			{BranchID: 2, MasterID: 21, Attendance: 1, StartAt: recent},
			{BranchID: 1, MasterID: 11, Attendance: -1, StartAt: recent},
			{BranchID: 1, MasterID: 11, Attendance: 1, StartAt: now},
		},
		2: {visit},
	}}
	lookup := func() (BookingAppointment, error) {
		return lastStaffVisit(context.Background(), c, candidates, phone, now)
	}
	if _, err := lastStaffVisit(context.Background(), c, candidates, "", now); err != nil || len(c.queries) != 0 {
		t.Fatal("looked up without a phone")
	}
	if got, err := lookup(); err != nil || got.ID != visit.ID || got.BranchID != 2 || len(got.Services) != 1 || got.Services[0].ID != 7 {
		t.Fatal("wrong staff visit or missing service")
	}
	if len(c.queries) != 2 || c.queries[0].Phone != phone || c.queries[0].DateTo != "2026-12-15" || c.queries[1].DateTo != "2026-12-16" {
		t.Fatal("expected one read per candidate branch, in its local time")
	}
	c.rows[1] = append(c.rows[1], BookingAppointment{BranchID: 1, MasterID: 11, Attendance: 1, StartAt: visit.StartAt})
	if got, err := lookup(); err != nil || got.BranchID != 0 {
		t.Fatal("simultaneous visits must not choose a branch")
	}
	c.rows[2] = append(c.rows[2], BookingAppointment{BranchID: 2, MasterID: 22, Attendance: 1, StartAt: recent})
	if got, err := lookup(); err != nil || got.MasterID != 22 {
		t.Fatal("a newer visit should supersede the tie")
	}
	c.failAt = 2
	if got, err := lookup(); err == nil || got.BranchID != 0 {
		t.Fatal("partial history must not supply a hint")
	}
}
