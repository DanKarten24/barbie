package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

func caller(skip int) string {
	_, file, line, ok := runtime.Caller(skip + 1)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s:%d", filepath.Base(file), line)
}

// Only pass safe descriptions. Tenant zero is reserved for shared infrastructure.
func recordAlert(db *sql.DB, id int64, component, detail string) {
	writeAlert(db, id, component, detail, caller(1))
}
func writeAlert(db *sql.DB, id int64, component, detail, location string) {
	writeTraceAlert(db, id, component, detail, location, "")
}
func writeTraceAlert(db *sql.DB, id int64, component, detail, location, trace string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "INSERT INTO app_alerts(tenant_id,component,detail,location,trace) VALUES(NULLIF($1::bigint,0),$2,$3,$4,$5)", id, component, detail, location, trace); err != nil {
		log.Printf("alert persistence failed tenant=%d component=%s location=%s detail=%s", id, component, location, detail)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status            int
	message, location string
	db                *sql.DB
	tenant            int64
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) WriteHeader(n int) {
	if w.status == 0 {
		w.status = n
	}
	w.ResponseWriter.WriteHeader(n)
}
func watchTenant(db *sql.DB, id int64, w http.ResponseWriter, r *http.Request, next func(http.ResponseWriter)) {
	out := &statusWriter{ResponseWriter: w, db: db, tenant: id}
	defer func() {
		if v := recover(); v != nil {
			writeAlert(db, id, r.Pattern, fmt.Sprintf("Внутренняя ошибка приложения (%T)", v), caller(2))
			panic(v)
		}
		if out.status >= 400 {
			if out.message == "" {
				out.message = http.StatusText(out.status)
			}
			writeAlert(db, id, r.Pattern, fmt.Sprintf("HTTP %d · %s", out.status, out.message), out.location)
		}
	}()
	next(out)
}

func safeCause(err error) string {
	var provider providerStatusError
	var state interface{ SQLState() string }
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "истекло время ожидания"
	case errors.Is(err, context.Canceled):
		return "запрос отменён"
	case errors.Is(err, sql.ErrNoRows):
		return "данные не найдены"
	case errors.As(err, &provider):
		return fmt.Sprintf("HTTP провайдера %d", provider)
	case errors.As(err, &state):
		return "SQLSTATE " + state.SQLState()
	default:
		return fmt.Sprintf("%T", err)
	}
}
func panelError(w http.ResponseWriter, message string, status int, causes ...error) {
	if out, ok := w.(*statusWriter); ok {
		out.message = message
		out.location = caller(1)
		if len(causes) > 0 && causes[0] != nil {
			out.location += " · " + safeCause(causes[0])
		}
	}
	http.Error(w, message, status)
}
func renderChecked(w http.ResponseWriter, name string, data any) {
	if err := panelTemplates.ExecuteTemplate(w, name, data); err != nil {
		if out, ok := w.(*statusWriter); ok {
			writeAlert(out.db, out.tenant, "Шаблон "+name, fmt.Sprintf("Ошибка вывода (%T)", err), caller(1))
		}
	}
}

type alertRow struct{ Time, Component, Detail, Trace, Outcome, Location string }

const alertQuery = `
SELECT to_char(created_at AT TIME ZONE 'Europe/Moscow','DD.MM.YYYY HH24:MI:SS'),
 component,detail,trace,result,model,attempt,recovered,location
 FROM app_alerts WHERE tenant_id=$1 OR tenant_id IS NULL
 ORDER BY created_at DESC,id DESC LIMIT 51 OFFSET $2`

func showAlerts(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		offset = max(offset, 0)
		rows, err := db.QueryContext(r.Context(), alertQuery, t.ID, offset)
		fail := func() { panelError(w, "Журнал недоступен", 503) }
		if err != nil {
			fail()
			return
		}
		defer rows.Close()
		p := panelPage{Alerts: true, Admin: true, Login: u.Login}
		for rows.Next() {
			var a alertRow
			var result, model, n string
			var recovered bool
			if rows.Scan(&a.Time, &a.Component, &a.Detail, &a.Trace, &result, &model, &n, &recovered, &a.Location) != nil {
				fail()
				return
			}
			if len(p.Rows) == 50 {
				p.Next = offset + 50
				break
			}
			if result != "" {
				reason := a.Detail
				a.Detail = (pilotEvent{Component: a.Component, Reason: reason, Result: result}).Explanation()
				if reason != "" {
					a.Detail += " · " + reason
				}
				if result == "error" && debugReasons[reason] == "" {
					a.Detail = "Ошибка обработки · " + reason
				}
				if model != "" {
					a.Component += " · " + model
				}
				if n != "" {
					a.Outcome = "Попытка " + n
				}
				if recovered && n != "" {
					a.Outcome += " · Повтор помог"
				}
			}
			p.Rows = append(p.Rows, a)
		}
		if rows.Err() != nil {
			fail()
			return
		}
		renderPanel(w, "panel.html", 200, p)
	}
}
