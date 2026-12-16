package main

import (
	"database/sql"
	"net/http"
)

type popularityRow struct {
	Branch, Title string
	Bookings      int64
}
type popularityPage struct {
	Navigation panelPage
	Days, Hour int
	Zone       string
	Rows       []popularityRow
}

func showPopularity(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		ctx := r.Context()
		p := activeSpecBundle.baseServices.Popularity
		page := popularityPage{
			Navigation: panelPage{Settings: true, Admin: true, Login: u.Login, Timezones: newTimezoneSettings(r, u.Timezone)},
			Days: p.Days, Hour: *p.Hour, Zone: organizationLocation(ctx).String(),
		}
		rows, err := db.QueryContext(ctx, `SELECT s.branch_name,p.title,p.bookings
FROM service_popularity p JOIN service_popularity_sync s USING(tenant_id,branch_id)
WHERE p.tenant_id=$1 ORDER BY p.bookings DESC,p.title,s.branch_name`, t.ID)
		if err != nil {
			panelError(w, "Ошибка статистики", 500)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var v popularityRow
			if rows.Scan(&v.Branch, &v.Title, &v.Bookings) != nil {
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
