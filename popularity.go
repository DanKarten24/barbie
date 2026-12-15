package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

type popularityReader interface {
	serviceCounts(context.Context, int64, []int64) (map[int64]int, error)
}

func (b yclientsBooking) serviceCounts(ctx context.Context, branch int64, ids []int64) (map[int64]int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rows, err := b.store.db.QueryContext(ctx, `SELECT p.service_id,p.bookings FROM service_popularity p JOIN service_popularity_sync s USING(tenant_id,branch_id)
 WHERE p.tenant_id=$1 AND p.branch_id=$2 AND p.service_id=ANY($3::bigint[]) AND s.updated_at>now()-interval '72 hours'`, b.tenantID, branch, ids)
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
	Percent  float64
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
		key := strings.ToLower(name)
		for _, excluded := range []string{"welcome", "акци", "%", "детск", "доплат", "доп. услуг", "доп к ", "скидк"} {
			if strings.Contains(key, excluded) {
				return 0, nil, nil
			}
		}
		ranks = append(ranks, serviceRank{ID: id, Name: name})
	}
	counts, err := reader.serviceCounts(ctx, in.State.Branch.ID, ids)
	if err != nil {
		return 0, nil, err
	}
	total := 0
	for i := range ranks {
		ranks[i].Bookings = counts[ranks[i].ID]
		total += ranks[i].Bookings
	}
	if total == 0 {
		return 0, ranks, nil
	}
	for i := range ranks {
		ranks[i].Percent = float64(1000*ranks[i].Bookings/total) / 10
	}
	slices.SortStableFunc(ranks, func(a, b serviceRank) int { return b.Bookings - a.Bookings })
	top := ranks[0]
	if top.Bookings < p.Minimum || top.Bookings == ranks[1].Bookings || 100*top.Bookings < p.Share*total {
		return 0, ranks, nil
	}
	return top.ID, ranks, nil
}
