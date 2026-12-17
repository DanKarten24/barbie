package main

import (
	"context"
	"time"
)

// Booking is the read-only tool boundary. The implementation is bound to
// one authenticated tenant. Branch IDs are local to that tenant.
type BookingCatalog interface {
	GetBranches(context.Context) ([]BookingBranch, error)
	GetServices(context.Context, int64) ([]BookingService, error)
	GetMasters(context.Context, int64, int64) ([]BookingMaster, error)
	SearchAvailableSlots(context.Context, BookingSlotQuery) ([]BookingSlot, error)
}

type Booking interface {
	BookingCatalog
	GetSchedule(context.Context, BookingScheduleQuery) ([]BookingWorkDay, error)
	FindClientByPhone(context.Context, int64, string) ([]BookingClient, error)
	GetAppointments(context.Context, BookingClientQuery) ([]BookingAppointment, error)
	GetVisitHistory(context.Context, BookingClientQuery) ([]BookingAppointment, error)
}

type BookingBranch struct {
	ID        int64
	CompanyID int64
	Name      string
	Address   string
	TimeZone  string
	Hours     string
}

type BookingService struct {
	ID              int64
	Name            string
	CategoryID      int64
	Category        string
	PriceMin        *float64
	PriceMax        *float64
	DurationSeconds int
}

type BookingMaster struct {
	// Only the current staff-specific catalog read may supply this price.
	serviceQuote *BookingService
	ID             int64
	Name           string
	Specialization string
	ServiceIDs     []int64
}

type BookingScheduleQuery struct {
	BranchID int64
	MasterID int64
	DateFrom string
	DateTo   string
}

type BookingWorkDay struct {
	MasterID int64
	Date     string
	Hours    []BookingWorkInterval
}

type BookingWorkInterval struct {
	Start string
	End   string
}

type BookingSlotQuery struct {
	BranchID          int64
	ServiceID         int64
	MasterID          int64
	Date              string
	ExcludedMasterIDs []int64
}

type BookingSlot struct {
	BranchID  int64
	ServiceID int64
	MasterID  int64
	StartAt   time.Time
	EndAt     time.Time
}

type BookingClient struct {
	ID          int64
	Name        string
	PhoneMasked string
}

type BookingClientQuery struct {
	BranchID int64
	Phone    string
	DateFrom string
	DateTo   string
}

type BookingAppointment struct {
	ID         int64
	BranchID   int64
	VisitID    int64
	MasterID   int64
	MasterName string
	Services   []BookingService
	StartAt    time.Time
	Attendance int
}

type BookingErrorCode string

const (
	BookingInvalidInput  BookingErrorCode = "invalid_input"
	BookingNotConfigured BookingErrorCode = "not_configured"
	BookingNotFound      BookingErrorCode = "not_found"
	BookingAmbiguous     BookingErrorCode = "ambiguous"
	BookingUnauthorized  BookingErrorCode = "authorization_failed"
	BookingTimeout       BookingErrorCode = "timeout"
	BookingRateLimited   BookingErrorCode = "rate_limited"
	BookingUnavailable   BookingErrorCode = "provider_unavailable"
)

type BookingError struct {
	Code       BookingErrorCode
	RetryAfter time.Duration
}

func (err *BookingError) Error() string {
	return string(err.Code)
}
