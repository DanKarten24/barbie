package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"time"
	_ "time/tzdata"
)

type requestZones struct {
	organization, viewer *time.Location
}

var zoneName = regexp.MustCompile(`^(UTC|[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)+)$`)

func parseTimezone(name string) (*time.Location, error) {
	if len(name) > 100 || !zoneName.MatchString(name) {
		return nil, errors.New("invalid IANA timezone")
	}
	return time.LoadLocation(name)
}

func withRequestZones(r *http.Request, organization, preference string) (*http.Request, error) {
	org, err := parseTimezone(organization)
	if err != nil {
		return nil, err
	}
	viewer := org
	switch preference {
	case "auto":
		if c, err := r.Cookie("barbie_timezone"); err == nil {
			// A browser hint is optional. Unknown browser aliases use salon time.
			if name, err := url.PathUnescape(c.Value); err == nil {
				if loc, err := parseTimezone(name); err == nil {
					viewer = loc
				}
			}
		}
	case "organization":
	default:
		viewer, err = parseTimezone(preference)
		if err != nil {
			return nil, err
		}
	}
	return r.WithContext(context.WithValue(r.Context(), requestZones{}, requestZones{org, viewer})), nil
}

func organizationLocation(ctx context.Context) *time.Location {
	if z, ok := ctx.Value(requestZones{}).(requestZones); ok {
		return z.organization
	}
	return time.UTC
}

func viewerZone(ctx context.Context) *time.Location {
	if z, ok := ctx.Value(requestZones{}).(requestZones); ok {
		return z.viewer
	}
	return organizationLocation(ctx)
}

func viewerLocation(r *http.Request) *time.Location { return viewerZone(r.Context()) }

func timeHint(ctx context.Context, at time.Time) string {
	org := organizationLocation(ctx)
	return at.In(org).Format("02.01.2006 15:04:05") + " · " + org.String() +
		" / " + at.UTC().Format("02.01.2006 15:04:05 UTC")
}
