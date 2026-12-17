package main

import (
	"context"
	"net/url"
	"testing"
	"time"
)

func TestHistoryIgnoresDeletedVisits(t *testing.T) {
	q := BookingClientQuery{BranchID: 1, DateFrom: "2026-12-01", DateTo: "2026-12-31"}
	branch := BookingBranch{ID: 1, CompanyID: 22}
	row := ycAppointmentRow{ID: 1, CompanyID: 22, DateTime: time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC), Attendance: 1}
	row.Client.ID = 33
	deleted := row
	deleted.ID, deleted.Deleted = 2, []byte("true")
	items, err := readAppointmentPages(q, branch, 33, true, row.DateTime.Add(time.Hour), func(query url.Values, data *[]ycAppointmentRow) (int, error) {
		*data = []ycAppointmentRow{row, deleted}
		return 2, nil
	})
	if err != nil || len(items) != 1 || items[0].ID != 1 {
		t.Fatal("deleted visit used in profile", err)
	}
}

func TestUpcomingPagesAcrossYears(t *testing.T) {
	q := BookingClientQuery{BranchID: 1, DateFrom: "2026-12-16"}
	branch := BookingBranch{ID: 1, CompanyID: 22}
	row := ycAppointmentRow{ID: 1, CompanyID: 22, DateTime: time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)}
	row.Client.ID = 33
	otherClient, otherCompany, deleted, next := row, row, row, row
	otherClient.ID, otherClient.Client.ID = 2, 44
	otherCompany.ID, otherCompany.CompanyID = 3, 55
	deleted.ID, deleted.Deleted = 4, []byte("true")
	next.ID, next.DateTime = 5, row.DateTime.AddDate(2, 0, 0)
	items, err := readAppointmentPages(q, branch, 33, false, time.Now(), func(query url.Values, data *[]ycAppointmentRow) (int, error) {
		if query.Has("end_date") || query.Get("start_date") != q.DateFrom || query.Get("client_id") != "33" {
			t.Fatal("wrong upcoming scope")
		}
		switch query.Get("page") {
		case "1":
			*data = []ycAppointmentRow{row, otherClient, otherCompany, deleted}
		case "2":
			*data = []ycAppointmentRow{row, next}
		default:
			t.Fatal("read beyond last page")
		}
		return 5, nil
	})
	if err != nil || len(items) != 2 || items[0].ID != 1 || items[1].ID != 5 {
		t.Fatal("unexpected list across pages", err)
	}
}

func TestUpcomingIncompletePages(t *testing.T) {
	q := BookingClientQuery{BranchID: 1, DateFrom: "2026-12-16"}
	items, err := readAppointmentPages(q, BookingBranch{ID: 1, CompanyID: 22}, 33, false, time.Now(), func(query url.Values, data *[]ycAppointmentRow) (int, error) {
		if query.Get("page") == "1" {
			row := ycAppointmentRow{ID: 1, CompanyID: 22, DateTime: time.Now().AddDate(3, 0, 0)}
			row.Client.ID = 33
			*data = []ycAppointmentRow{row}
		}
		return 2, nil
	})
	if err == nil || items != nil {
		t.Fatal("partial result returned as complete")
	}
	b := yclientsBooking{}
	if _, err := b.GetAppointments(context.Background(), q); err == nil {
		t.Fatal("bounded lookup requires an end date")
	}
	if _, err := b.GetAllUpcomingAppointments(context.Background(), BookingClientQuery{}); err == nil {
		t.Fatal("upcoming lookup requires a start date")
	}
}
