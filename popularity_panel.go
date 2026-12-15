package main

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

type popularityBranch struct {
	ID                             int64
	Name, Status, Through, Updated string
	CanRefresh                     bool
}
type popularityRow struct {
	Branch, Title                                              string
	ID, Bookings, Attended, Missed, Confirmed, Deleted, Online int64
	Price                                                      string
}
type popularityPage struct {
	Navigation panelPage
	Days, Hour int
	Branch     int64
	Search     string
	Branches   []popularityBranch
	Rows       []popularityRow
}

func showPopularity(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		ctx := r.Context()
		if r.Method == "POST" {
			r.Body = http.MaxBytesReader(w, r.Body, 2048)
			branch, err := strconv.ParseInt(r.PostFormValue("branch"), 10, 64)
			if err != nil || branch <= 0 {
				panelError(w, "Выберите филиал", 400)
				return
			}
			_, err = db.ExecContext(ctx, `UPDATE service_popularity_sync SET requested_at=now() WHERE tenant_id=$1 AND branch_id=$2 AND started_at IS NULL AND requested_at IS NULL AND (updated_at IS NULL OR updated_at<now()-interval '1 hour')`, t.ID, branch)
			if err != nil {
				panelError(w, "Не удалось поставить обновление в очередь", 500)
				return
			}
			http.Redirect(w, r, "/popularity?branch="+strconv.FormatInt(branch, 10), 303)
			return
		}
		p := activeSpecBundle.baseServices.Popularity
		page := popularityPage{Navigation: panelPage{Settings: true, Admin: true, Login: u.Login}, Days: p.Days, Hour: p.Hour, Search: strings.TrimSpace(r.URL.Query().Get("q"))}
		page.Branch, _ = strconv.ParseInt(r.URL.Query().Get("branch"), 10, 64)
		rows, err := db.QueryContext(ctx, `SELECT b.id,coalesce(nullif(s.branch_name,''),'Филиал '||b.id),
CASE WHEN started_at IS NOT NULL AND retry_at>now() THEN 'Обновляется' WHEN retry_at IS NOT NULL THEN 'Ожидает повтора' WHEN requested_at IS NOT NULL THEN 'В очереди' WHEN through_day IS NULL THEN 'Ожидает загрузки' WHEN updated_at<now()-interval '72 hours' THEN 'Данные устарели' ELSE 'Готово' END,
coalesce(to_char(through_day,'DD.MM.YYYY'),'—'),coalesce(to_char(updated_at AT TIME ZONE 'Europe/Moscow','DD.MM.YYYY HH24:MI'),'—'),
coalesce(started_at IS NULL AND requested_at IS NULL AND updated_at<now()-interval '1 hour',false)
FROM yclients_branches b LEFT JOIN service_popularity_sync s ON s.tenant_id=b.tenant_id AND s.branch_id=b.id WHERE b.tenant_id=$1 ORDER BY b.id`, t.ID)
		if err != nil {
			panelError(w, "Ошибка загрузки филиалов", 500)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var v popularityBranch
			if rows.Scan(&v.ID, &v.Name, &v.Status, &v.Through, &v.Updated, &v.CanRefresh) != nil {
				panelError(w, "Ошибка статуса", 500)
				return
			}
			page.Branches = append(page.Branches, v)
		}
		if rows.Err() != nil {
			panelError(w, "Ошибка чтения филиалов", 500)
			return
		}
		rows, err = db.QueryContext(ctx, `SELECT s.branch_name,p.title,p.service_id,p.bookings,p.attended,p.missed,p.confirmed,p.deleted,p.online,round(p.price_total,2)::text
FROM service_popularity p JOIN service_popularity_sync s USING(tenant_id,branch_id)
WHERE p.tenant_id=$1 AND ($2::bigint=0 OR p.branch_id=$2) ORDER BY p.bookings DESC,p.title,s.branch_name`, t.ID, page.Branch)
		if err != nil {
			panelError(w, "Ошибка статистики", 500)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var v popularityRow
			if rows.Scan(&v.Branch, &v.Title, &v.ID, &v.Bookings, &v.Attended, &v.Missed, &v.Confirmed, &v.Deleted, &v.Online, &v.Price) != nil {
				panelError(w, "Ошибка чтения услуги", 500)
				return
			}
			if strings.Contains(strings.ToLower(v.Title), strings.ToLower(page.Search)) {
				page.Rows = append(page.Rows, v)
			}
		}
		if rows.Err() != nil {
			panelError(w, "Ошибка чтения статистики", 500)
			return
		}
		renderChecked(w, "popularity.html", page)
	}
}
