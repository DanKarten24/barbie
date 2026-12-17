package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Cache ownership follows a verified customer, never a name, phone or lead alone.
type visitProfileKey struct {
	tenant            int64
	account, customer string
}

func (k visitProfileKey) binding(ctx context.Context, s credentialStore, phone string, branches []BookingBranch) ([]byte, error) {
	var links string
	err := s.db.QueryRowContext(ctx, `
		SELECT coalesce(string_agg(company_id::text || ':' || client_id::text, ',' ORDER BY company_id),'')
		FROM umnico_client_links WHERE tenant_id=$1 AND account_id=$2 AND customer_id=$3`,
		k.tenant, k.account, k.customer).Scan(&links)
	if err != nil {
		return nil, err
	}
	if links == "" {
		return nil, bookingError(BookingAmbiguous)
	}
	scope := make(map[int64]int64, len(branches))
	for _, b := range branches {
		scope[b.ID] = b.CompanyID
	}
	mac := hmac.New(sha256.New, s.webhookKey)
	err = json.NewEncoder(mac).Encode([]any{"visit-profile", k.tenant, k.account, k.customer, phone, links, scope,
		activeSpecBundle.readLimits.AppointmentHistoryDays})
	return mac.Sum(nil), err
}

type clientProfileReader interface {
	loadClientVisits(context.Context, []BookingBranch, string, time.Time) ([]BookingAppointment, string, error)
}

func (b yclientsBooking) loadClientVisits(ctx context.Context, branches []BookingBranch, phone string, now time.Time) ([]BookingAppointment, string, error) {
	if b.store.db == nil || len(b.store.webhookKey) == 0 || phone == "" || len(branches) == 0 {
		return nil, "", nil
	}
	return b.store.clientVisits(ctx, b.tenantID, b, branches, phone, now)
}

type replayProfileCustomerKey struct{}

// Today's rolling cache can omit visits near the start of the historical
// window. Read that window directly and never replace the live summary.
func (d *dialogIdentity) replayVisits(ctx context.Context, booking Booking, branches []BookingBranch, phone string, at time.Time) ([]BookingAppointment, string, error) {
	readOwner := func() (string, error) {
		var customer string
		err := d.db.QueryRowContext(ctx, profileOwnerSQL, d.tenant, d.key.AccountID, d.key.ConversationID, phone).Scan(&customer)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return customer, err
	}
	customer, err := readOwner()
	if err != nil || customer == "" {
		return nil, "", err
	}
	ctx = context.WithValue(ctx, replayProfileCustomerKey{}, customer)
	visits, err := readProfileVisits(ctx, booking, branches, phone, at, "full", time.Time{}, nil)
	if err != nil {
		return nil, "", err
	}
	if current, err := readOwner(); err != nil || current != customer {
		return nil, "", err
	}
	return visits, "replay", nil
}

func (s credentialStore) clientVisits(ctx context.Context, owner int64, booking Booking, branches []BookingBranch, phone string, now time.Time) ([]BookingAppointment, string, error) {
	d := profileReaderOwner(ctx, phone)
	if d == nil {
		return nil, "", nil
	}
	if d.tenant != owner || d.db != s.db {
		return nil, "", bookingError(BookingAmbiguous)
	}
	if d.replay {
		return d.replayVisits(ctx, booking, branches, phone, now)
	}
	tenant, account, customer, verified, err := profileIdentity(ctx, phone)
	if err != nil {
		return nil, "", err
	}
	var saved []BookingAppointment
	var updated, reconciled time.Time
	var binding []byte
	key := visitProfileKey{tenant, account, customer}
	if verified {
		binding, err = key.binding(ctx, s, phone, branches)
		if err != nil {
			return nil, "", err
		}
		var data []byte
		err = s.db.QueryRowContext(ctx, `
			SELECT visits,refreshed_at,reconciled_at FROM client_visit_profiles
			WHERE tenant_id=$1 AND account_id=$2 AND customer_id=$3 AND binding=$4 AND refreshed_at<=$5`,
			tenant, account, customer, binding, now).Scan(&data, &updated, &reconciled)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, "", err
		}
		if err == nil {
			if err := json.Unmarshal(data, &saved); err != nil {
				return nil, "", err
			}
		}
	} else if candidate, err := profileCandidate(ctx, phone); err != nil || !candidate {
		return nil, "", err
	}
	p := activeSpecBundle.profile
	mode := "full"
	if !reconciled.IsZero() && now.Before(reconciled.AddDate(0, 0, p.ReconcileDays)) {
		mode = "delta"
		if now.Sub(updated) < time.Duration(p.RefreshHours)*time.Hour {
			mode = "cache"
		}
	}
	visits, err := readProfileVisits(ctx, booking, branches, phone, now, mode, updated, saved)
	if err != nil {
		return nil, "", err
	}
	if mode == "cache" {
		return visits, mode, nil
	}
	// The first successful exact lookup may have established a binding. A replay,
	// an ambiguous lookup or a changed owner must never populate the profile.
	tenant, account, customer, verified, err = profileIdentity(ctx, phone)
	if err != nil || !verified {
		return nil, "", err
	}
	fresh := visitProfileKey{tenant, account, customer}
	if tenant != owner || key.customer != "" && key != fresh {
		return nil, "", bookingError(BookingAmbiguous)
	}
	current, err := fresh.binding(ctx, s, phone, branches)
	if err != nil {
		return nil, "", err
	}
	// A newly linked branch can contain older visits outside the overlap.
	// Do not mix the incremental result with records under an earlier binding.
	if mode == "delta" && !hmac.Equal(current, binding) {
		mode = "full"
		visits, err = readProfileVisits(ctx, booking, branches, phone, now, mode, updated, nil)
		if err != nil {
			return nil, "", err
		}
		t, a, c, ok, err := profileIdentity(ctx, phone)
		if err != nil {
			return nil, "", err
		}
		if !ok || t != tenant || a != account || c != customer {
			return nil, "", bookingError(BookingAmbiguous)
		}
		current, err = fresh.binding(ctx, s, phone, branches)
		if err != nil {
			return nil, "", err
		}
	}
	if mode == "full" {
		reconciled = now
	}
	raw, err := json.Marshal(visits)
	if err != nil {
		return nil, "", err
	}
	summary, err := json.Marshal(buildClientProfile(visits, now))
	if err != nil {
		return nil, "", err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO client_visit_profiles (tenant_id, account_id, customer_id, binding, visits, summary, refreshed_at, reconciled_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,$8)
		ON CONFLICT (tenant_id,account_id,customer_id) DO UPDATE SET
			binding=excluded.binding, visits=excluded.visits, summary=excluded.summary,
			refreshed_at=excluded.refreshed_at, reconciled_at=excluded.reconciled_at
		WHERE client_visit_profiles.refreshed_at <= excluded.refreshed_at`,
		tenant, account, customer, current, raw, summary, now, reconciled)
	if err != nil {
		return nil, "", err
	}
	return visits, mode, nil
}

// Re-read an overlapping date range, replacing it wholesale so cancellations,
// changed services and moved records are reflected even when counts are unchanged.
func readProfileVisits(ctx context.Context, booking Booking, branches []BookingBranch, phone string, now time.Time, mode string, updated time.Time, saved []BookingAppointment) ([]BookingAppointment, error) {
	result := make([]BookingAppointment, 0, len(saved))
	for _, b := range branches {
		zone, err := bookingLocation(b, now.Location())
		if err != nil {
			return nil, err
		}
		today := now.In(zone)
		start := today.AddDate(0, 0, -activeSpecBundle.readLimits.AppointmentHistoryDays).Format(time.DateOnly)
		from := start
		if mode == "delta" {
			from = max(start, updated.In(zone).AddDate(0, 0, -activeSpecBundle.profile.OverlapDays).Format(time.DateOnly))
		}
		seen := map[int64]bool{}
		appendRow := func(v BookingAppointment, fresh bool) {
			if v.ID <= 0 || seen[v.ID] || v.BranchID != b.ID || v.Attendance != 1 || !v.StartAt.Before(now) || v.StartAt.IsZero() {
				return
			}
			v.StartAt = v.StartAt.In(zone)
			date := v.StartAt.Format(time.DateOnly)
			if date < start || fresh && date < from || !fresh && mode != "cache" && date >= from {
				return
			}
			seen[v.ID] = true
			v.Services = slices.Clone(v.Services)
			for i := range v.Services {
				v.Services[i].PriceMin, v.Services[i].PriceMax = nil, nil
			}
			result = append(result, v)
		}
		if mode != "cache" {
			rows, err := booking.GetVisitHistory(ctx, BookingClientQuery{BranchID: b.ID, Phone: phone, DateFrom: from, DateTo: today.Format(time.DateOnly)})
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				appendRow(row, true)
			}
		}
		if mode != "full" {
			for _, row := range saved {
				appendRow(row, false)
			}
		}
	}
	slices.SortFunc(result, func(a, b BookingAppointment) int { return b.StartAt.Compare(a.StartAt) })
	return result, nil
}
