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
	"strings"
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
	status                   int
	message, location, trace string
	db                       *sql.DB
	tenant                   int64
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) WriteHeader(n int) {
	if w.status == 0 {
		w.status = n
	}
	w.ResponseWriter.WriteHeader(n)
}
func watchTenant(db *sql.DB, id int64, w http.ResponseWriter, r *http.Request, next func(http.ResponseWriter)) {
	out := &statusWriter{ResponseWriter: w, db: db, tenant: id, trace: botID()}
	defer func() {
		if v := recover(); v != nil {
			writeTraceAlert(db, id, r.Pattern, fmt.Sprintf("Внутренняя ошибка приложения (%T)", v), caller(2), out.trace)
			panic(v)
		}
		if out.status >= 400 {
			if out.message == "" {
				out.message = http.StatusText(out.status)
			}
			writeTraceAlert(db, id, r.Pattern, fmt.Sprintf("HTTP %d · %s", out.status, out.message), out.location, out.trace)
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
			writeTraceAlert(out.db, out.tenant, "Шаблон "+name, fmt.Sprintf("Ошибка вывода (%T)", err), caller(1), out.trace)
		}
	}
}

func logProviderFailure(db *sql.DB, tenant int64, trace string, e botEvent) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	location := fmt.Sprintf("%d мс", e.DurationMS)
	if e.HTTPStatus != 0 {
		location = fmt.Sprintf("HTTP %d · %s", e.HTTPStatus, location)
	}
	var id int64
	err := db.QueryRowContext(ctx, `INSERT INTO app_alerts(tenant_id,component,detail,location,trace,result,model,attempt,important)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, tenant, e.Component, e.Reason, location, trace, e.Result, e.Model, strconv.Itoa(e.Attempt), e.Exhausted || e.HTTPStatus == http.StatusTooManyRequests).Scan(&id)
	if err != nil {
		log.Printf("model log unavailable tenant=%d trace=%s attempt=%d", tenant, trace, e.Attempt)
	}
	return id
}
func markRecovered(db *sql.DB, tenant int64, trace, component, model, operation string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `UPDATE app_alerts SET recovered=true WHERE tenant_id=$1 AND trace=$2 AND component=$3 AND model=$4 AND detail=$5 `, tenant, trace, component, model, operation)
	if err != nil {
		writeTraceAlert(db, tenant, "Логи", "Не удалось отметить успешный повтор", caller(0), trace)
	}
}

type alertRow struct {
	TimeHint string
	ID                                                int64
	Time, Component, Detail, Trace, Outcome, Location string
	Important, Unread, Selected, Recovered            bool
}
type logGroup struct {
	Key, Trace, Time, Summary string
	Rows                      []alertRow
	Important, Recovered      bool
}

const alertQuery = `
WITH visible AS (
 SELECT a.*,CASE WHEN $2 OR trace='' THEN 'row:'||id ELSE 'trace:'||trace END AS g
 FROM app_alerts a WHERE (tenant_id=$1 OR tenant_id IS NULL) AND (NOT $2 OR important)
 AND ($5::text='' OR trace=$5)
), groups_page AS (
 SELECT g,max(id) latest FROM visible
 WHERE $3::bigint=0 OR g=(SELECT g FROM visible WHERE id=$3)
 GROUP BY g ORDER BY latest DESC LIMIT 51 OFFSET $4
)
SELECT a.id,a.created_at,
 component,detail,trace,result,model,attempt,recovered,location,important,a.g,
 important AND NOT EXISTS(SELECT 1 FROM alert_reads WHERE tenant_id=$1 AND login=$6 AND log_id=a.id)
 FROM visible a JOIN groups_page p ON p.g=a.g ORDER BY p.latest DESC,a.id`

func showAlerts(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))
		offset = max(offset, 0)
		id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
		important := r.URL.Path == "/alerts"
		p := panelPage{Alerts: important, Logs: !important, Admin: true, Login: u.Login, SingleLog: id > 0, TraceFilter: q.Get("trace"), Timezones: newTimezoneSettings(r, u.Timezone)}
		rows, err := db.QueryContext(r.Context(), alertQuery, t.ID, important, id, offset, p.TraceFilter, u.Login)
		if err != nil {
			panelError(w, "Журнал недоступен", 503, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var a alertRow
			var result, model, n, key string
			var at time.Time
			if err := rows.Scan(&a.ID, &at, &a.Component, &a.Detail, &a.Trace, &result, &model, &n, &a.Recovered, &a.Location, &a.Important, &key, &a.Unread); err != nil {
				panelError(w, "Ошибка чтения журнала", 503, err)
				return
			}
			a.Time = at.In(viewerLocation(r)).Format("02.01.2006 15:04:05")
			a.TimeHint = timeHint(r.Context(), at)
			if len(p.Groups) == 0 || p.Groups[len(p.Groups)-1].Key != key {
				if len(p.Groups) == 50 {
					p.Next = offset + 50
					break
				}
				p.Groups = append(p.Groups, logGroup{Key: key, Trace: a.Trace})
			}
			a.Selected = id == a.ID
			if result != "" {
				reason := a.Detail
				a.Detail = (botEvent{Component: a.Component, Reason: reason, Result: result}).Explanation()
				switch result {
				case "context canceled":
					a.Detail = "Запрос отменён"
				case "LLM provider HTTP 500", "LLM provider HTTP 502", "LLM provider HTTP 503", "LLM provider HTTP 504":
					a.Detail = "Ошибка на стороне провайдера модели"
				case "LLM provider unavailable":
					a.Detail = "Нет соединения с провайдером модели"
				case "LLM provider HTTP 429", "rate_limited":
					a.Detail = "Превышен лимит запросов"
				case "error":
					if debugReasons[reason] == "" {
						a.Detail = "Ошибка обработки"
					}
				}
				a.Location = reason + " · " + a.Location
				if model != "" {
					a.Component += " · " + model
				}
				if n != "" {
					a.Outcome = "Попытка " + n
				}
				if a.Recovered {
					a.Outcome += " · Повтор помог"
				}
				if a.Important && n == "10" && !strings.HasPrefix(a.Component, "YCLIENTS") {
					a.Detail = "За 10 попыток не удалось получить пригодный ответ. " + a.Detail
				}
			}
			g := &p.Groups[len(p.Groups)-1]
			if len(g.Rows) == 0 || a.Important || a.Selected {
				g.Summary = a.Component + " · " + a.Detail
			}
			g.Time = a.Time
			g.Important = g.Important || a.Important
			g.Recovered = g.Recovered || a.Recovered
			g.Rows = append(g.Rows, a)
			p.Rows = append(p.Rows, a)
		}
		if err := rows.Err(); err != nil {
			panelError(w, "Ошибка чтения журнала", 503, err)
			return
		}
		renderPanel(w, "panel.html", 200, p)
	}
}

func alertStatus(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, t tenant, u account) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if r.ParseForm() != nil || len(r.PostForm["id"]) > 50 {
				panelError(w, "Некорректный список", 400)
				return
			}
			ids := []int64{}
			for _, v := range r.PostForm["id"] {
				id, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					panelError(w, "Некорректный номер", 400)
					return
				}
				ids = append(ids, id)
			}
			_, err := db.ExecContext(r.Context(), `INSERT INTO alert_reads(tenant_id,login,log_id)
 SELECT $1,$2,id FROM app_alerts WHERE (tenant_id=$1 OR tenant_id IS NULL) AND important AND id=ANY($3::bigint[]) ON CONFLICT DO NOTHING`, t.ID, u.Login, ids)
			if err != nil {
				panelError(w, "Не удалось отметить прочитанные алерты", 503, err)
				return
			}
		}
		var unread bool
		err := db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM app_alerts a WHERE (tenant_id=$1 OR tenant_id IS NULL) AND important AND NOT EXISTS(SELECT 1 FROM alert_reads WHERE tenant_id=$1 AND login=$2 AND log_id=a.id))`, t.ID, u.Login).Scan(&unread)
		if err != nil {
			panelError(w, "Не удалось проверить алерты", 503, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, unread)
	}
}
