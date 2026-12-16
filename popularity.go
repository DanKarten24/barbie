package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

type popularityQuery struct {
	Branch int64
	Scope  string
	IDs    []int64
	Names  []string
}

type popularityReader interface {
	serviceCounts(context.Context, popularityQuery) (map[int64]int, error)
}

// Keep the panel and booking lookup on the same tenant-scoped snapshot.
const popularityRowsSQL = `WITH demand AS (
 SELECT p.branch_id,p.service_id,s.branch_name,p.title,p.bookings,
 lower(trim(regexp_replace(p.title,'[[:space:]]+',' ','g'))) AS title_key
 FROM service_popularity p JOIN service_popularity_sync s USING(tenant_id,branch_id)
 WHERE p.tenant_id=$1 AND s.updated_at>now()-interval '72 hours'
)`

func (b yclientsBooking) serviceCounts(ctx context.Context, q popularityQuery) (map[int64]int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Candidate IDs belong to the live local catalog. A local service may have
	// no bookings yet, so use its current title even when it has no local row.
	rows, err := b.store.db.QueryContext(ctx, popularityRowsSQL+`
 SELECT c.id,sum(d.bookings)::bigint
 FROM unnest($3::bigint[],$4::text[]) AS c(id,title_key)
 JOIN demand d ON ($5='organization' AND d.title_key=c.title_key)
               OR ($5='branch' AND d.branch_id=$2 AND d.service_id=c.id)
 WHERE EXISTS (SELECT 1 FROM yclients_branches WHERE tenant_id=$1 AND id=$2)
 GROUP BY c.id`, b.tenantID, q.Branch, q.IDs, q.Names, q.Scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}

type serviceRank struct {
	ID       int64
	Name     string
	Bookings int
}

func (p popularityPolicy) excluded(title string) bool {
	key := strings.ToLower(title)
	return slices.ContainsFunc(p.ExcludeTitleFragments, func(fragment string) bool {
		return strings.Contains(key, strings.ToLower(fragment))
	})
}

func (p popularityPolicy) choose(ctx context.Context, b BookingCatalog, in botModelInput, ids []int64) (int64, []serviceRank, error) {
	reader, ok := b.(popularityReader)
	if !ok || !p.Enabled || len(ids) < 2 || len(ids) > len(in.Services) || in.State.Service.ID != 0 {
		return 0, nil, nil
	}
	var ranks []serviceRank
	for i, id := range ids {
		idx := slices.IndexFunc(in.Services, func(s BookingService) bool { return s.ID == id })
		if idx < 0 || id <= 0 || slices.Contains(ids[:i], id) {
			return 0, nil, fmt.Errorf("invalid candidate")
		}
		name := in.Services[idx].Name
		if p.excluded(name) {
			return 0, nil, nil
		}
		ranks = append(ranks, serviceRank{ID: id, Name: name})
	}
	q := popularityQuery{Branch: in.State.Branch.ID, Scope: p.Scope, IDs: ids}
	for _, rank := range ranks {
		q.Names = append(q.Names, serviceKey(rank.Name))
	}
	counts, err := reader.serviceCounts(ctx, q)
	if err != nil {
		return 0, nil, err
	}
	for i := range ranks {
		ranks[i].Bookings = counts[ranks[i].ID]
	}
	slices.SortFunc(ranks, func(a, b serviceRank) int {
		return cmp.Or(cmp.Compare(b.Bookings, a.Bookings), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	top := ranks[0]
	if top.Bookings == 0 {
		return 0, ranks, nil
	}
	return top.ID, ranks, nil
}
