package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

type repeatBookingPolicy struct {
	Selection                                           string `yaml:"selection"`
	Usual                                               string `yaml:"usual"`
	Latest                                              string `yaml:"latest"`
	Master                                              string `yaml:"master"`
	MasterReference                                     string `yaml:"master_reference"`
	Service                                             string `yaml:"service"`
	Excluded                                            string `yaml:"excluded"`
	MissingMaster                                       string `yaml:"missing_master"`
	usual, latest, master, reference, service, excluded *regexp.Regexp
	Refusal string `yaml:"refusal"`
	refusal *regexp.Regexp
}

func (p *repeatBookingPolicy) compile(build func(string) *regexp.Regexp) error {
	if p.Selection != "most_visits_then_latest" && p.Selection != "latest" {
		return fmt.Errorf("selection")
	}
	if strings.TrimSpace(p.MissingMaster) == "" {
		return fmt.Errorf("missing_master")
	}
	for _, f := range []struct {
		key, raw string
		dest     **regexp.Regexp
		captures int
	}{
		{"usual", p.Usual, &p.usual, 0}, {"latest", p.Latest, &p.latest, 0}, {"master", p.Master, &p.master, 0},
		{"refusal", p.Refusal, &p.refusal, 0},
		{"master_reference", p.MasterReference, &p.reference, 0}, {"service", p.Service, &p.service, 1}, {"excluded", p.Excluded, &p.excluded, 0},
	} {
		*f.dest = build(f.raw)
		if *f.dest == nil || (*f.dest).NumSubexp() != f.captures {
			return fmt.Errorf("%s", f.key)
		}
	}
	return nil
}

type repeatRequest struct {
	service, named         string
	master, latest, active bool
}

func (p repeatBookingPolicy) request(message, service string, d botDecision) repeatRequest {
	text, name := serviceKey(message), serviceKey(d.RequestedMaster)
	if p.refusal.MatchString(text) {
		return repeatRequest{}
	}
	latest := p.latest.MatchString(text)
	usual := p.usual.MatchString(text) || p.usual.MatchString(serviceKey(service))
	ref := p.reference.MatchString(name) || p.master.MatchString(name)
	r := repeatRequest{service: service, named: d.RequestedMaster, latest: latest || p.Selection == "latest"}
	if ref {
		r.named = ""
	}
	r.master = !d.AnyMaster && r.named == "" && (usual || latest || ref || p.master.MatchString(text))
	r.active = r.master || usual || latest || d.UseLastVisit && service != ""
	if m := p.service.FindStringSubmatch(serviceKey(service)); len(m) > 0 {
		r.service = m[1]
		r.active = true
	}
	if p.usual.MatchString(serviceKey(r.service)) || p.latest.MatchString(serviceKey(r.service)) {
		r.service = strings.Trim(strings.TrimSpace(p.latest.ReplaceAllString(p.usual.ReplaceAllString(serviceKey(r.service), " "), " ")), ",.!")
	}
	return r
}

type repeatChoice struct {
	branch  BookingBranch
	service BookingService
	master  BookingMaster
}

type repeatRow struct {
	a       BookingAppointment
	service BookingService
}

// Count distinct attended visits, keeping each service attached to its own staff record.
func repeatWinner(rows []repeatRow, key func(repeatRow) int64, latest bool) int64 {
	type vote struct {
		seen map[[2]int64]bool
		last time.Time
	}
	scores := map[int64]*vote{}
	var best int64
	for _, row := range rows {
		id := key(row)
		if id <= 0 {
			continue
		}
		v := scores[id]
		if v == nil {
			v = &vote{seen: map[[2]int64]bool{}}
			scores[id] = v
		}
		visit := row.a.VisitID
		if visit == 0 {
			visit = -row.a.ID
		}
		v.seen[[2]int64{row.a.BranchID, visit}] = true
		if row.a.StartAt.After(v.last) {
			v.last = row.a.StartAt
		}
	}
	for id, v := range scores {
		b := scores[best]
		if b == nil || !latest && len(v.seen) > len(b.seen) ||
			(latest || len(v.seen) == len(b.seen)) && (v.last.After(b.last) || v.last.Equal(b.last) && id < best) {
			best = id
		}
	}
	return best
}

func (r repeatRequest) resolve(ctx context.Context, booking BookingCatalog, reader clientProfileReader, branches []BookingBranch, phone string, fixed int64, level string, now time.Time) (*repeatChoice, error) {
	cfg := activeSpecBundle.profile
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	visits, source, err := reader.loadClientVisits(ctx, branches, phone, now)
	if err != nil || source == "" {
		return nil, err
	}
	demands := cfg.demands(r.service)
	var rows []repeatRow
	for _, a := range visits {
		if a.Attendance != 1 || a.StartAt.IsZero() || !a.StartAt.Before(now) || fixed != 0 && a.BranchID != fixed ||
			!slices.ContainsFunc(branches, func(b BookingBranch) bool { return b.ID == a.BranchID }) ||
			r.named != "" && !staffNameMatches(r.named, a.MasterName) {
			continue
		}
		for _, s := range a.Services {
			if s.ID <= 0 || cfg.RepeatBooking.excluded.MatchString(serviceKey(s.Name+" "+s.Category)) {
				continue
			}
			if r.service != "" && serviceKey(s.Name) != serviceKey(r.service) && (len(demands) != 1 || !cfg.matches(demands[0], s)) {
				continue
			}
			if r.service == "" && len(a.Services) != 1 {
				continue
			}
			rows = append(rows, repeatRow{a, s})
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	branch := repeatWinner(rows, func(v repeatRow) int64 { return v.a.BranchID }, r.latest)
	rows = slices.DeleteFunc(rows, func(v repeatRow) bool { return v.a.BranchID != branch })
	var master int64
	if r.master || r.named != "" {
		master = repeatWinner(rows, func(v repeatRow) int64 { return v.a.MasterID }, r.latest)
		if master == 0 {
			return nil, nil
		}
		rows = slices.DeleteFunc(rows, func(v repeatRow) bool { return v.a.MasterID != master })
	}
	menu, err := booking.GetServices(ctx, branch)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(v repeatRow) bool {
		return !slices.ContainsFunc(menu, func(s BookingService) bool {
			return s.ID == v.service.ID && serviceKey(s.Name) == serviceKey(v.service.Name) && !wrongServiceTier(s, level, menu)
		})
	})
	id := repeatWinner(rows, func(v repeatRow) int64 { return v.service.ID }, r.latest)
	if id == 0 {
		return nil, nil
	}
	out := &repeatChoice{}
	for _, b := range branches {
		if b.ID == branch {
			out.branch = b
		}
	}
	for _, s := range menu {
		if s.ID == id {
			out.service = s
		}
	}
	if master != 0 {
		staff, err := booking.GetMasters(ctx, branch, id)
		if err != nil {
			return nil, err
		}
		for _, m := range staff {
			if m.ID == master && m.Name != "" && (r.named == "" || staffNameMatches(r.named, m.Name)) {
				out.master = m
				break
			}
		}
		if out.master.ID == 0 {
			return nil, nil
		}
	}
	return out, nil
}

func (r memoryRequest) rememberRepeat(ctx context.Context, m memoryResult, c repeatChoice, now time.Time) error {
	if m.After == nil {
		return nil
	}
	branch := c.branch.ID
	fact := func(name string, id int64) memoryFact {
		f := memoryFact{Value: name, BranchID: branch, Source: fmt.Sprintf("profile:%d", branch), SentAt: now}
		if id != 0 {
			f.CatalogID, f.CatalogName = id, name
		}
		return f
	}
	patch := conversationFacts{"Branch": fact(shortBranchName(c.branch.Name), 0), "Service": fact(c.service.Name, c.service.ID)}
	if c.master.ID != 0 {
		patch["Master"] = fact(c.master.Name, c.master.ID)
	}
	if r.sandbox == nil {
		raw, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		result, err := r.db.ExecContext(ctx, `UPDATE conversation_memory SET facts=facts || $4::jsonb WHERE tenant_id=$1 AND scope=$2 AND digest=$3`, r.tenant, r.scope(), m.digest, raw)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return err
		}
	}
	for k, v := range patch {
		m.After[k] = v
	}
	return nil
}
