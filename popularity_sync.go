package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type popularityRecord struct {
	ID              ycID
	Company         ycID `json:"company_id"`
	DateTime        time.Time
	Attendance      int
	Deleted, Online json.RawMessage
	Services        []ycService
}
type dailyKey struct {
	Day string
	ID  int64
}
type dailyCount struct {
	Title                                                  string
	Bookings, Attended, Missed, Confirmed, Deleted, Online int
	Price                                                  float64
}
type dailyCounts map[dailyKey]dailyCount

func (d dailyCounts) add(r popularityRecord) {
	seen := map[ycID]bool{}
	for _, s := range r.Services {
		if s.ID <= 0 || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		k := dailyKey{r.DateTime.Format(time.DateOnly), int64(s.ID)}
		c := d[k]
		c.Title = s.Title
		c.Bookings++
		switch r.Attendance {
		case 1:
			c.Attended++
		case -1:
			c.Missed++
		case 2:
			c.Confirmed++
		}
		if ycFlag(r.Deleted) {
			c.Deleted++
		}
		if ycFlag(r.Online) {
			c.Online++
		}
		if s.Cost != nil {
			c.Price += *s.Cost
		}
		d[k] = c
	}
}
func ycFlag(raw json.RawMessage) bool {
	switch strings.Trim(string(raw), "\"") {
	case "1", "true":
		return true
	}
	return false
}

type popularityReadKey struct{}

func (b yclientsBooking) daily(ctx context.Context, company int64, from, to string, loc *time.Location) (dailyCounts, error) {
	ctx = context.WithValue(ctx, popularityReadKey{}, true)
	counts := dailyCounts{}
	seen := map[ycID]bool{}
	expected := -1
	for page := 1; page <= 2000; page++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		q := url.Values{"start_date": {from}, "end_date": {to}, "with_deleted": {"1"}, "page": {strconv.Itoa(page)}, "count": {"100"}}
		var rows []popularityRecord
		total, err := b.request(ctx, "service_popularity", fmt.Sprintf("/records/%d", company), q, nil, true, &rows)
		if err != nil {
			return nil, err
		}
		if expected < 0 {
			expected = total
		}
		if total != expected {
			return nil, errors.New("changed_total")
		}
		for _, r := range rows {
			r.DateTime = r.DateTime.In(loc)
			day := r.DateTime.Format(time.DateOnly)
			if r.ID <= 0 || int64(r.Company) != company || day < from || day > to || seen[r.ID] {
				return nil, errors.New("unexpected_record")
			}
			seen[r.ID] = true
			counts.add(r)
		}
		if len(seen) == total {
			return counts, nil
		}
		if len(rows) == 0 || len(seen) > total {
			return nil, errors.New("incomplete_page")
		}
	}
	return nil, errors.New("page_limit")
}

func runPopularity(ctx context.Context, s credentialStore) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		if err := popularityTick(ctx, s); err != nil && ctx.Err() == nil {
			recordAlert(s.db, 0, "Статистика услуг", "Ошибка планировщика · "+safeCause(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
func popularityTick(parent context.Context, s credentialStore) error {
	policy := activeSpecBundle.baseServices.Popularity
	if !policy.Enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	// Hold one transaction-level lock across workers, never across application requests.
	lock, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer lock.Rollback()
	var held bool
	if err = lock.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(369719019)").Scan(&held); err != nil || !held {
		return err
	}
	instant := time.Now()
	rows, err := s.db.QueryContext(ctx, `SELECT b.tenant_id,b.id,b.company_id,coalesce((p.through_day+1)::text,''),coalesce(p.branch_name,''),t.timezone,b.timezone
 FROM yclients_branches b JOIN tenants t ON t.id=b.tenant_id
 LEFT JOIN service_popularity_sync p ON (p.tenant_id,p.branch_id)=(b.tenant_id,b.id)
 WHERE p.retry_at IS NULL OR p.retry_at<=now()
 ORDER BY b.tenant_id,b.id`)
	if err != nil {
		return err
	}
	type task struct {
		tenant, branch, company int64
		orgZone, branchZone string
		from                    string
		name                    string
	}
	var jobs []task
	for rows.Next() {
		var j task
		if err = rows.Scan(&j.tenant, &j.branch, &j.company, &j.from, &j.name, &j.orgZone, &j.branchZone); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	names := map[int64]map[int64]string{}
	for _, j := range jobs {
		org, orgErr := parseTimezone(j.orgZone)
		loc, branchErr := parseTimezone(j.branchZone)
		if orgErr != nil || branchErr != nil {
			recordAlert(s.db, j.tenant, "Статистика услуг", "Не удалось определить часовой пояс организации или филиала")
			continue
		}
		local := instant.In(loc)
		end := local.AddDate(0, 0, -1).Format(time.DateOnly)
		cutoff := local.AddDate(0, 0, -policy.Days).Format(time.DateOnly)
		if j.from != "" && (j.from > end || instant.In(org).Hour() < *policy.Hour) {
			continue
		}
		if j.from < cutoff {
			j.from = cutoff
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO service_popularity_sync(tenant_id,branch_id,started_at,retry_at) VALUES($1,$2,now(),now()+interval '30 minutes')
 ON CONFLICT(tenant_id,branch_id) DO UPDATE SET started_at=now(),retry_at=excluded.retry_at`, j.tenant, j.branch)
		if err != nil {
			return err
		}
		b := s.booking(j.tenant).(yclientsBooking)
		if j.name == "" {
			if names[j.tenant] == nil {
				var branches []BookingBranch
				branches, err = b.GetBranches(context.WithValue(ctx, popularityReadKey{}, true))
				names[j.tenant] = map[int64]string{}
				for _, br := range branches {
					names[j.tenant][br.ID] = shortBranchName(br.Name)
				}
			}
			j.name = names[j.tenant][j.branch]
		}
		var counts dailyCounts
		if err == nil {
			counts, err = b.daily(ctx, j.company, j.from, end, loc)
		}
		if err == nil {
			err = publishPopularity(ctx, s.db, j.tenant, j.branch, j.name, cutoff, j.from, end, counts)
		}
		if err != nil {
			if parent.Err() != nil {
				return err
			}
			recordAlert(s.db, j.tenant, "Статистика услуг", fmt.Sprintf("Филиал %d · загрузка не завершена · %s", j.branch, safeCause(err)))
			_, saveErr := s.db.ExecContext(parent, `UPDATE service_popularity_sync SET started_at=NULL,retry_at=now()+interval '1 hour' WHERE tenant_id=$1 AND branch_id=$2`, j.tenant, j.branch)
			return saveErr
		}
	}
	return nil
}
func publishPopularity(ctx context.Context, db *sql.DB, tenant, branch int64, name, cutoff, from, end string, data dailyCounts) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM service_popularity_daily WHERE tenant_id=$1 AND branch_id=$2 AND (day<$3 OR day>=$4)`, tenant, branch, cutoff, from); err != nil {
		return err
	}
	for k, c := range data {
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_popularity_daily VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, tenant, branch, k.Day, k.ID, c.Title, c.Bookings, c.Attended, c.Missed, c.Confirmed, c.Deleted, c.Online, c.Price); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE service_popularity_sync SET branch_name=$3,through_day=$4,updated_at=now(),retry_at=NULL,started_at=NULL,requested_at=NULL WHERE tenant_id=$1 AND branch_id=$2`, tenant, branch, name, end)
	if err != nil {
		return err
	}
	return tx.Commit()
}
