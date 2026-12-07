package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"os"
	"strconv"
	"time"
)

type ycCompany struct {
	ID       ycID
	Title    string
	Address  string
	Schedule string
	TimeZone string `json:"timezone_name"`
	Currency string `json:"currency_short_title"`
}

func checkBookingCLI(ctx context.Context, db *sql.DB, slug string, args []string) error {
	if len(args) != 0 && len(args) != 3 {
		return fmt.Errorf("usage: barbie booking-check TENANT [COMPANY_ID SERVICE_ID DATE]")
	}
	var tenantID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM tenants WHERE slug=$1", slug).Scan(&tenantID); err != nil {
		return err
	}
	store, err := openCredentialStore(db, credentialKeyPath)
	if err != nil {
		return err
	}
	adapter := yclientsBooking{store, tenantID, providerHTTPClient(), yclientsAPI}
	ctx = context.WithValue(ctx, bookingTraceKey{}, pilotID())
	if len(args) == 0 {
		companies, err := adapter.eligibleCompanies(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(companies)
	}
	company, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return bookingError(BookingInvalidInput)
	}
	service, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return bookingError(BookingInvalidInput)
	}
	var branch int64
	if err = db.QueryRowContext(ctx, "SELECT id FROM yclients_branches WHERE tenant_id=$1 AND company_id=$2", tenantID, company).Scan(&branch); err != nil {
		return err
	}
	branches, err := adapter.GetBranches(ctx)
	if err != nil {
		return err
	}
	services, err := adapter.GetServices(ctx, branch)
	if err != nil {
		return err
	}
	if service == 0 && len(services) > 0 {
		service = services[0].ID
	}
	if service <= 0 {
		return bookingError(BookingNotFound)
	}
	masters, err := adapter.GetMasters(ctx, branch, service)
	if err != nil {
		return err
	}
	var masterID int64
	if len(masters) > 0 {
		masterID = masters[0].ID
	}
	slots, err := adapter.SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: branch, ServiceID: service, MasterID: masterID, Date: args[2]})
	if err != nil {
		return err
	}
	from, err := time.Parse(time.DateOnly, args[2])
	if err != nil {
		return err
	}
	hours, err := adapter.GetSchedule(ctx, BookingScheduleQuery{BranchID: branch, DateFrom: args[2], DateTo: from.AddDate(0, 0, 1).Format(time.DateOnly)})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"branches": len(branches), "services": len(services), "masters": len(masters), "service_id": service, "master_id": masterID, "slots": slots, "work_days": len(hours)})
}
