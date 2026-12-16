package main

import (
	"context"
	"time"
)

// All reads in a turn, including a replay, share one reference instant.
type bookingInstantKey struct{}

func bookingInstant(ctx context.Context) time.Time {
	if now, ok := ctx.Value(bookingInstantKey{}).(time.Time); ok {
		return now
	}
	return time.Now().In(organizationLocation(ctx))
}

func bookingLocation(branch BookingBranch, fallback *time.Location) (*time.Location, error) {
	if branch.TimeZone == "" {
		return fallback, nil
	}
	loc, err := time.LoadLocation(branch.TimeZone)
	if err != nil || branch.TimeZone == "Local" {
		return nil, bookingError(BookingNotConfigured)
	}
	return loc, nil
}

// The provider validates configured zones before handing out a catalog.
func bookingLocalTime(now time.Time, branch BookingBranch) time.Time {
	if zone, err := bookingLocation(branch, now.Location()); err == nil {
		return now.In(zone)
	}
	return now
}

func bookingScopeTime(now time.Time, branches []BookingBranch, selectedID int64) time.Time {
	for _, branch := range branches {
		if len(branches) == 1 || branch.ID == selectedID {
			return bookingLocalTime(now, branch)
		}
	}
	return now
}
