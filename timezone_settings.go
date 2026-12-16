package main

import (
	"database/sql"
	"net/http"
	"time"
)

type timezoneSettings struct {
	Organization string
	Viewer       string
	Mode         string
	Clock        string
}

func newTimezoneSettings(r *http.Request, preference string) timezoneSettings {
	mode := preference
	if mode != "auto" && mode != "organization" {
		mode = "manual"
	}
	viewer := viewerLocation(r)
	return timezoneSettings{
		Organization: organizationLocation(r.Context()).String(),
		Viewer:       viewer.String(),
		Mode:         mode,
		Clock:        time.Now().In(viewer).Format("15:04"),
	}
}

func timezoneFormValue(r *http.Request, organization bool) (string, bool) {
	if !organization {
		switch mode := r.PostForm.Get("mode"); mode {
		case "auto", "organization":
			return mode, true
		case "manual":
		default:
			return "", false
		}
	}
	name := r.PostForm.Get("timezone")
	_, err := parseTimezone(name)
	return name, err == nil
}

func saveOrganizationTimezone(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return saveTimezoneSetting(db, true)
}

func saveViewerTimezone(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return saveTimezoneSetting(db, false)
}

func saveTimezoneSetting(db *sql.DB, organization bool) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		if organization && user.Role != "admin" {
			panelError(w, "Изменять часовой пояс организации может только администратор", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Не удалось прочитать настройки времени", http.StatusBadRequest, err)
			return
		}
		value, ok := timezoneFormValue(r, organization)
		if !ok {
			panelError(w, "Выберите корректный часовой пояс или режим отображения времени", http.StatusBadRequest)
			return
		}
		query := `UPDATE users u SET timezone=$1
			FROM memberships m WHERE m.user_id=u.id AND m.tenant_id=$2 AND u.email=$3 RETURNING u.id`
		target := "/"
		if organization {
			query = `UPDATE tenants t SET timezone=$1
				FROM memberships m JOIN users u ON m.user_id=u.id
				WHERE t.id=$2 AND m.tenant_id=t.id AND m.role='admin' AND u.email=$3 RETURNING t.id`
			target = "/settings?saved=1#organization-timezone"
		}
		var id int64
		if err := db.QueryRowContext(r.Context(), query, value, current.ID, user.Login).Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				panelError(w, "Нет доступа к настройкам времени", http.StatusForbidden)
				return
			}
			panelError(w, "Не удалось сохранить часовой пояс в базе данных", http.StatusServiceUnavailable, err)
			return
		}
		if !organization && r.Header.Get("Accept") == "application/json" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}
