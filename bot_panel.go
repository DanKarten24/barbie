package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"strconv"
	"strings"
	"time"
)

type botFixture struct{}

func (botFixture) GetBranches(ctx context.Context) ([]BookingBranch, error) {
	zone := organizationLocation(ctx).String()
	return []BookingBranch{{ID: 1, Name: "Тверская", TimeZone: zone}, {ID: 2, Name: "Арбат", TimeZone: zone}}, nil
}

func (botFixture) GetServices(_ context.Context, branch int64) ([]BookingService, error) {
	if branch < 1 || branch > 2 {
		return nil, bookingError(BookingNotFound)
	}
	price := 2500.0
	return []BookingService{{ID: 1, Name: "Маникюр", PriceMin: &price, PriceMax: &price, DurationSeconds: 3600}}, nil
}

func (botFixture) GetMasters(_ context.Context, branch, service int64) ([]BookingMaster, error) {
	if branch < 1 || branch > 2 || service != 1 {
		return nil, bookingError(BookingNotFound)
	}
	return []BookingMaster{{ID: 1, Name: "Анна", Specialization: "Мастер маникюра", ServiceIDs: []int64{1}}}, nil
}

func (botFixture) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	if q.BranchID < 1 || q.BranchID > 2 || q.ServiceID != 1 || q.MasterID < 0 || q.MasterID > 1 || !validBookingRange(q.Date, q.Date, 0) {
		return nil, bookingError(BookingInvalidInput)
	}
	zone := organizationLocation(ctx)
	result := []BookingSlot{}
	for _, clock := range []string{"18:30", "19:00"} {
		start, err := time.ParseInLocation(time.DateTime, q.Date+" "+clock+":00", zone)
		if err != nil {
			return nil, err
		}
		result = append(result, BookingSlot{q.BranchID, q.ServiceID, 1, start, start.Add(time.Hour)})
	}
	return result, nil
}

type botPage struct {
	ID        string
	RequestID string
	Version   int64
	Source    string
	Turns     []botTurn
}

func botID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func validBotID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == 16 && id == strings.ToLower(id)
}

func showBot(db *sql.DB, credentials credentialStore) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
		defer cancel()
		page := botPage{RequestID: botID()}
		id := r.URL.Query().Get("id")
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			if r.ParseForm() != nil {
				panelError(w, "Некорректная форма", 400)
				return
			}
			id = r.PostForm.Get("id")
		}
		if id == "" && r.Method == http.MethodGet {
			page.ID, page.Source = botID(), "fixture"
			renderBot(w, page, http.StatusOK)
			return
		}
		if !validBotID(id) {
			http.NotFound(w, r)
			return
		}
		page.ID = id
		var state botState
		var stateJSON []byte
		err := db.QueryRowContext(ctx, `
			SELECT version, source, state FROM pilot_conversations WHERE tenant_id=$1 AND login=$2 AND id=$3
		`, current.ID, user.Login, id).Scan(&page.Version, &page.Source, &stateJSON)
		exists := err == nil
		switch {
		case exists:
			if json.Unmarshal(stateJSON, &state) != nil || state.Version != page.Version || state.SpecsVersion != botSpecsVersion {
				panelError(w, "Версия тестового чата недоступна", http.StatusConflict)
				return
			}
		case !errors.Is(err, sql.ErrNoRows):
			panelError(w, "Тестовый чат недоступен", 503)
			return
		case r.Method == http.MethodGet:
			http.NotFound(w, r)
			return
		default:
			page.Source = r.PostForm.Get("source")
		}
		if r.Method == http.MethodPost {
			requestID := r.PostForm.Get("request")
			message := strings.TrimSpace(r.PostForm.Get("message"))
			version, versionErr := strconv.ParseInt(r.PostForm.Get("version"), 10, 64)
			if !validBotID(requestID) || len(message) == 0 || len(message) > 4000 || versionErr != nil ||
				(page.Source != "fixture" && page.Source != "yclients") {
				panelError(w, "Некорректное тестовое сообщение", 400)
				return
			}
			var already bool
			err = db.QueryRowContext(ctx, `
				SELECT EXISTS (SELECT 1 FROM pilot_turns WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND request_id=$4)
			`, current.ID, user.Login, id, requestID).Scan(&already)
			if err != nil {
				panelError(w, "История тестового чата недоступна", 503)
				return
			}
			if already {
				http.Redirect(w, r, "/bot?id="+id, http.StatusSeeOther)
				return
			}
			if page.Version != version {
				panelError(w, "Чат уже обновился. Откройте актуальную версию.", 409)
				return
			}
			var booking BookingCatalog = botFixture{}
			if page.Source == "yclients" {
				booking = credentials.booking(current.ID)
			}
			model, err := credentials.botModel(ctx, current.ID)
			if errors.Is(err, errBotModelNotConfigured) {
				panelError(w, "Добавьте API-ключ в разделе «Языковые модели» и укажите модель маршрутизации в разделе «Модели компонентов».", http.StatusServiceUnavailable)
				return
			}
			if err != nil {
				panelError(w, "Проверьте настройки моделей для этой сети", http.StatusServiceUnavailable)
				return
			}
			debug, err := botDebugEnabled(ctx, db, current.ID)
			if err != nil {
				panelError(w, "Настройки Debug недоступны", 503)
				return
			}
			detailed := diagnosticsEnabled(ctx, db)
			if out, ok := w.(*statusWriter); ok {
				out.trace = requestID
			}
			traceCtx := context.WithValue(ctx, bookingTraceKey{}, requestID)
			traceCtx = context.WithValue(traceCtx, diagnosticsContextKey{}, detailed)
			traceCtx = context.WithValue(traceCtx, botPhoneContextKey{}, singleBotPhone(message))
			traceCtx = withConversationMemory(traceCtx, memoryRequest{db: db, tenant: current.ID, login: user.Login, botID: id, version: version, last: requestID, message: message})
			traceCtx, judge := startJudge(traceCtx, model, state)
			turn := botRun(traceCtx, booking, model, state, message, requestID, time.Now().In(organizationLocation(ctx)), debug)
			judge.finish(&turn)
			defer storeBotDebugTrace(ctx, db, debug, current.ID, "test_panel", user.Login, id, 0, turn)
			if ctx.Err() != nil {
				logInterruptedTurn(db, current.ID, turn, ctx.Err())
				if r.Context().Err() == nil {
					panelError(w, "Истекло время обработки", 504)
				}
				return
			}
			err = saveBotTurn(ctx, db, current.ID, user.Login, id, page.Source, version, turn)
			if errors.Is(err, errBotConflict) {
				if existsErr := db.QueryRowContext(ctx, `
					SELECT EXISTS (SELECT 1 FROM pilot_turns WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND request_id=$4)
				`, current.ID, user.Login, id, requestID).Scan(&already); existsErr != nil || !already {
					panelError(w, "Чат уже обновился. Откройте актуальную версию.", 409)
					return
				}
			} else if err != nil {
				panelError(w, "Не удалось сохранить тестовый чат", 503)
				return
			}
			if err == nil { judge.run(turn, debug) }
			http.Redirect(w, r, "/bot?id="+id, http.StatusSeeOther)
			return
		}
		rows, err := db.QueryContext(ctx, `
			SELECT turn FROM (SELECT version,turn FROM pilot_turns WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 ORDER BY version DESC LIMIT 50) recent
			ORDER BY version
		`, current.ID, user.Login, id)
		if err != nil {
			panelError(w, "История тестового чата недоступна", 503)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var turn botTurn
			if rows.Scan(&raw) != nil || json.Unmarshal(raw, &turn) != nil {
				panelError(w, "История тестового чата недоступна", 503)
				return
			}
			if !turn.CreatedAt.IsZero() {
				turn.CreatedAt = turn.CreatedAt.In(viewerLocation(r))
			}
			page.Turns = append(page.Turns, turn)
		}
		if rows.Err() != nil {
			panelError(w, "История тестового чата недоступна", 503)
			return
		}
		renderBot(w, page, http.StatusOK)
	}
}

var errBotConflict = errors.New("bot state version conflict")

func saveBotTurn(ctx context.Context, db *sql.DB, tenantID int64, login, id, source string, expected int64, turn botTurn) (failure error) {
	// Preserve diagnostic failures even when a cancelled or conflicting turn cannot be saved.
	defer func() {
		if failure == nil {
			return
		}
		for _, event := range turn.Events {
			if event.LogID != 0 {
				continue
			}
			if event.Result == "error" || ((event.Model != "" || event.Component == "YCLIENTS" || event.Tokens != nil) && event.Result != "ok") {
				writeTraceAlert(db, tenantID, event.Component, event.Result+" · "+event.Reason, caller(0), turn.TraceID)
			}
		}
	}()
	state, err := json.Marshal(turn.State)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if job, ok := ctx.Value(draftJobKey{}).(*draftJob); ok {
		if err := job.publish(ctx, tx, turn); err != nil {
			return err
		}
	}
	if expected == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO pilot_conversations (tenant_id,login,id,source) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, tenantID, login, id, source)
		if err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE pilot_conversations SET version=$1,state=$2 WHERE tenant_id=$3 AND login=$4 AND id=$5 AND version=$6 AND source=$7
	`, turn.State.Version, state, tenantID, login, id, expected, source)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errBotConflict
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO pilot_turns (tenant_id,login,conversation_id,version,request_id,turn) VALUES ($1,$2,$3,$4,$5,$6)
	`, tenantID, login, id, turn.State.Version, turn.TraceID, raw)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func renderBot(w http.ResponseWriter, page botPage, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	renderChecked(w, "bot.html", page)
}

type bookingCheckPage struct {
	Viewer *time.Location
	Trace        string
	Error        string
	Branches     []BookingBranch
	BranchID     int64
	ServiceID    int64
	MasterID     int64
	Date         string
	Services     []BookingService
	Masters      []BookingMaster
	Slots        []BookingSlot
	Appointments []BookingAppointment
	WorkDays     []BookingWorkDay
	Checked      string
}

func showBookingCheck(credentials credentialStore) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, _ account) {
		page := bookingCheckPage{Trace: botID(), Viewer: viewerLocation(r)}
		ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), bookingTraceKey{}, page.Trace), 12*time.Minute)
		defer cancel()
		ctx = context.WithValue(ctx, diagnosticsContextKey{}, diagnosticsEnabled(ctx, credentials.db))
		adapter := credentials.booking(current.ID)
		defer func() {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			renderChecked(w, "booking_check.html", page)
		}()
		explain := func(err error) {
			var provider *BookingError
			if errors.As(err, &provider) {
				page.Error = map[BookingErrorCode]string{
					BookingNotConfigured: "Проверьте настройку подключения и токенов.",
					BookingUnauthorized:  "YCLIENTS отклонил запрос. Проверьте права токена.",
					BookingInvalidInput:  "Проверьте выбранные параметры.",
					BookingNotFound:      "Данные недоступны для этой сети.",
					BookingRateLimited:   "YCLIENTS ограничил частоту запросов. Повторите позже.",
					BookingTimeout:       "YCLIENTS не ответил вовремя.",
					BookingAmbiguous:     "Найдено несколько карточек клиента. Уточните данные в YCLIENTS.",
				}[provider.Code]
			}
			if page.Error == "" {
				page.Error = "Не удалось получить данные YCLIENTS."
			}
		}
		var err error
		page.Branches, err = adapter.GetBranches(ctx)
		if err != nil {
			explain(err)
			return
		}
		if r.Method == http.MethodGet {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err = r.ParseForm(); err != nil {
			explain(bookingError(BookingInvalidInput))
			return
		}
		page.BranchID, _ = strconv.ParseInt(r.PostForm.Get("branch"), 10, 64)
		page.ServiceID, _ = strconv.ParseInt(r.PostForm.Get("service"), 10, 64)
		page.MasterID, _ = strconv.ParseInt(r.PostForm.Get("master"), 10, 64)
		page.Date = r.PostForm.Get("date")
		page.Services, err = adapter.GetServices(ctx, page.BranchID)
		if err != nil {
			explain(err)
			return
		}
		action := r.PostForm.Get("action")
		if action == "catalog" {
			page.ServiceID, page.MasterID = 0, 0
		}
		page.Masters, err = adapter.GetMasters(ctx, page.BranchID, page.ServiceID)
		if err != nil {
			explain(err)
			return
		}
		switch action {
		case "catalog":
		case "slots":
			page.Slots, err = adapter.SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: page.BranchID, ServiceID: page.ServiceID, MasterID: page.MasterID, Date: page.Date})
		case "records", "history":
			query := BookingClientQuery{BranchID: page.BranchID, Phone: r.PostForm.Get("phone"), DateFrom: page.Date, DateTo: r.PostForm.Get("end")}
			if action == "records" {
				page.Appointments, err = adapter.GetAppointments(ctx, query)
			} else {
				page.Appointments, err = adapter.GetVisitHistory(ctx, query)
			}
		case "schedule":
			page.WorkDays, err = adapter.GetSchedule(ctx, BookingScheduleQuery{BranchID: page.BranchID, MasterID: page.MasterID, DateFrom: page.Date, DateTo: r.PostForm.Get("end")})
		default:
			err = bookingError(BookingInvalidInput)
		}
		if err != nil {
			explain(err)
			return
		}
		page.Checked = action
	}
}
