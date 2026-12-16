package main

import (
	"database/sql"
	"net/http"
)

type popularityRow struct {
	Branch, Title string
	Bookings, Total int64
}
type popularityPage struct {
	Navigation panelPage
	Days, Hour int
	Zone       string
	Network    bool
	Rows       []popularityRow
}

func showPopularity(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		ctx := r.Context()
		p := activeSpecBundle.baseServices.Popularity
		page := popularityPage{
			Navigation: panelPage{Settings: true, Admin: true, Login: u.Login, Timezones: newTimezoneSettings(r, u.Timezone)},
			Days: p.Days, Hour: *p.Hour, Zone: organizationLocation(ctx).String(), Network: p.Scope == "organization",
		}
		rows, err := db.QueryContext(ctx, popularityRowsSQL+`
SELECT branch_name,title,bookings,sum(bookings) OVER (PARTITION BY title_key)::bigint AS total
FROM demand ORDER BY CASE WHEN $2 THEN sum(bookings) OVER (PARTITION BY title_key) ELSE bookings END DESC,
title_key,bookings DESC,branch_name`, t.ID, page.Network)
		if err != nil {
			panelError(w, "Ошибка статистики", 500)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var v popularityRow
			if rows.Scan(&v.Branch, &v.Title, &v.Bookings, &v.Total) != nil {
				panelError(w, "Ошибка чтения услуги", 500)
				return
			}
			page.Rows = append(page.Rows, v)
		}
		if rows.Err() != nil {
			panelError(w, "Ошибка чтения статистики", 500)
			return
		}
		renderChecked(w, "popularity.html", page)
	}
}
