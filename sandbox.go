package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Expose only catalog reads even if the underlying adapter implements Booking.
type sandboxCatalog struct{ BookingCatalog }

func (c sandboxCatalog) serviceCounts(ctx context.Context, q popularityQuery) (map[int64]int, error) {
	reader, ok := c.BookingCatalog.(popularityReader)
	if !ok {
		return nil, errors.New("sandbox catalog lacks popularity reader")
	}
	return reader.serviceCounts(ctx, q)
}

type sandboxLine struct {
	Debug              bool `json:"-"`
	ID, Role, Text, At string
	Turn               *botTurn `json:",omitempty"`
}

type sandboxPage struct {
	Panel                panelPage
	judge                *judgeSession
	Revision, Phone, Now string
	Lines                []sandboxLine
}

const sandboxTime = "2006-01-02T15:04"

func sandboxDate(at string, zone *time.Location) (time.Time, error) {
	t, err := time.ParseInLocation(sandboxTime, at, zone)
	if err != nil || t.Year() < 1 || t.Format(sandboxTime) != at {
		return time.Time{}, errors.New("invalid sandbox date")
	}
	return t, nil
}

func (p sandboxPage) RefreshID() string {
	n := len(p.Lines)
	if n >= 2 && p.Lines[n-1].Role == "bot" && p.Lines[n-2].Role == "client" {
		return p.Lines[n-1].ID
	}
	return ""
}

// Invalidate generated snapshots from the first changed position, retaining
// the administrator's later messages. Equal timestamps preserve input order.
func (p *sandboxPage) apply(form url.Values, zone *time.Location) bool {
	action := form.Get("action")
	if action == "clear" {
		p.Lines = []sandboxLine{}
		return true
	}
	i := slices.IndexFunc(p.Lines, func(l sandboxLine) bool { return l.ID == form.Get("id") })
	if action != "add" && i < 0 {
		return false
	}
	start := i
	switch action {
	case "run":
		return i == len(p.Lines)-1 && p.Lines[i].Role == "client"
	case "refresh":
		if p.RefreshID() == "" || i != len(p.Lines)-1 {
			return false
		}
		p.Lines = p.Lines[:i]
		return true
	case "delete":
		p.Lines = slices.Delete(p.Lines, i, i+1)
	case "add", "edit":
		l := sandboxLine{ID: botID(), Role: form.Get("role"), Text: strings.TrimSpace(form.Get("text")), At: form.Get("at")}
		if _, err := sandboxDate(l.At, zone); err != nil || (l.Role != "client" && l.Role != "operator") || l.Text == "" || len(l.Text) > 4000 || strings.ContainsRune(l.Text, 0) {
			return false
		}
		if action == "edit" {
			if p.Lines[i].Role == "bot" {
				return false
			}
			l.ID = p.Lines[i].ID
			p.Lines[i] = l
		} else {
			start = len(p.Lines)
			p.Lines = append(p.Lines, l)
		}
		slices.SortStableFunc(p.Lines, func(a, b sandboxLine) int { return strings.Compare(a.At, b.At) })
		start = min(start, slices.IndexFunc(p.Lines, func(row sandboxLine) bool { return row.ID == l.ID }))
	default:
		return false
	}
	kept := slices.DeleteFunc(p.Lines[start:], func(l sandboxLine) bool { return l.Role == "bot" })
	p.Lines = p.Lines[:start+len(kept)]
	return true
}

func (p *sandboxPage) generate(ctx context.Context, tenantID int64, source BookingCatalog, model botModel, trace string, debug bool) (botTurn, error) {
	var state botState
	var lines []memoryLine
	var messages []dialogMessage
	var history []dialogPreviewLine
	for i, l := range p.Lines {
		at, err := sandboxDate(l.At, organizationLocation(ctx))
		if err != nil {
			return botTurn{}, err
		}
		role := l.Role
		if l.Turn != nil {
			state = l.Turn.State
			role = "operator"
		}
		if l.Text == "" {
			continue
		}
		lines = append(lines, memoryLine{l.ID, role, l.Text, at})
		messages = append(messages, dialogMessage{Outgoing: role != "client", Text: l.Text, Timestamp: at.Format(time.RFC3339Nano)})
		if i < len(p.Lines)-1 {
			history = append(history, dialogPreviewLine{role, l.Text})
		}
	}
	last := lines[len(lines)-1]
	ctx = collectClientBatch(messages).context(ctx)
	ctx = context.WithValue(ctx, bookingTraceKey{}, trace)
	ctx = context.WithValue(ctx, dialogPreviewContextKey{}, history)
	ctx = context.WithValue(ctx, botPhoneContextKey{}, bookingPhone(p.Phone))
	ctx = withConversationMemory(ctx, memoryRequest{tenant: tenantID, botID: trace, replay: true, last: last.ID, message: last.Text, sandbox: lines})
	if debug {
		ctx, p.judge = startJudge(ctx, model, state)
	}
	turn := botRun(ctx, sandboxCatalog{source}, model, state, last.Text, trace, last.SentAt, debug)
	turn.ReferenceAt = last.SentAt
	turn.CreatedAt = time.Now()
	p.judge.finish(&turn)
	return turn, nil
}

func sandboxLog(db *sql.DB, tenantID int64, turn botTurn) {
	for _, e := range turn.Events {
		if e.LogID == 0 && (e.Result == "error" || ((e.Model != "" || e.Component == "YCLIENTS" || e.Tokens != nil) && e.Result != "ok")) {
			writeTraceAlert(db, tenantID, e.Component, e.Result+" · "+e.Reason, caller(0), turn.TraceID)
		}
	}
}

func showSandbox(db *sql.DB, credentials credentialStore) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		w.Header().Set("Cache-Control", "private, no-store")
		if user.Role != "admin" {
			panelError(w, "Доступ запрещён", 403)
			return
		}
		ctx := r.Context()
		if trace := r.URL.Query().Get("trace"); r.Method == http.MethodGet && trace != "" {
			showArchivedTrace(w, r, db, current, user, trace, true)
			return
		}
		zone := organizationLocation(ctx)
		p := sandboxPage{Now: time.Now().In(zone).Format(sandboxTime), Phone: os.Getenv("SANDBOX_CLIENT_PHONE")}
		if r.Method == http.MethodGet {
			p.Panel = panelPage{Admin: true, Sandbox: true, Login: user.Login, Timezones: newTimezoneSettings(r, user.Timezone)}
			if !populateDialogList(w, r, db, current, dialogKey{}, &p.Panel) {
				return
			}
			if r.URL.Query().Has("list") {
				renderPanel(w, "dialog-list", http.StatusOK, p.Panel)
				return
			}
		}
		if p.Phone == "" {
			p.Phone = "+70000000000"
		}
		var raw []byte
		err := db.QueryRowContext(ctx, "SELECT revision,lines FROM sandbox_dialogs WHERE tenant_id=$1 AND login=$2", current.ID, user.Login).Scan(&p.Revision, &raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) || err == nil && json.Unmarshal(raw, &p.Lines) != nil {
			panelError(w, "Не удалось загрузить тестовый диалог", 503)
			return
		}
		if r.Method == http.MethodGet {
			if err := p.markDebug(ctx, db, current.ID, user.Login); err != nil {
				panelError(w, "Не удалось проверить доступность Debug", 503)
				return
			}
			if len(p.Lines) > 0 {
				p.Now = p.Lines[len(p.Lines)-1].At
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			renderChecked(w, "sandbox.html", p)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32768)
		if r.ParseForm() != nil {
			panelError(w, "Не удалось прочитать форму тестового диалога", 400)
			return
		}
		conflict := "Тестовый диалог уже изменён. Обновите страницу."
		if r.PostForm.Get("revision") != p.Revision {
			panelError(w, conflict, 409)
			return
		}
		if !p.apply(r.PostForm, zone) {
			panelError(w, "Проверьте действие, автора, дату и текст реплики (до 4000 байт)", 400)
			return
		}
		var archive *botTurn
		if action := r.PostForm.Get("action"); action == "run" || action == "refresh" {
			trace := botID()
			if out, ok := w.(*statusWriter); ok {
				out.trace = trace
			}
			model, err := credentials.botModel(ctx, current.ID)
			if err != nil {
				panelError(w, "Проверьте настройки языковой модели организации", 503)
				return
			}
			debug, err := botDebugEnabled(ctx, db, current.ID)
			if err != nil {
				panelError(w, "Не удалось загрузить настройки диагностики", 503)
				return
			}
			turn, err := p.generate(ctx, current.ID, credentials.booking(current.ID), model, trace, debug)
			if err != nil {
				panelError(w, "Не удалось определить время тестовой реплики", 400)
				return
			}
			sandboxLog(db, current.ID, turn)
			if ctx.Err() != nil {
				panelError(w, "Запуск тестового диалога прерван", 408)
				return
			}
			if debug {
				archive = &turn
			}
			p.Lines = append(p.Lines, sandboxLine{ID: botID(), Role: "bot", Text: turn.Reply, At: turn.ReferenceAt.Format(sandboxTime), Turn: &turn})
		}
		data, err := json.Marshal(p.Lines)
		if err != nil {
			panelError(w, "Не удалось подготовить тестовый диалог к сохранению", 500)
			return
		}
		// Clearing also rotates the revision, so an outstanding run can never
		// recreate the old conversation, including across tabs and app restarts.
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			panelError(w, "Не удалось начать сохранение тестового диалога", 503)
			return
		}
		defer tx.Rollback()
		var revision string
		err = tx.QueryRowContext(ctx, `INSERT INTO sandbox_dialogs(tenant_id,login,revision,lines)
   VALUES($1,$2,$3,$4) ON CONFLICT(tenant_id,login) DO UPDATE SET
   revision=excluded.revision,lines=excluded.lines WHERE sandbox_dialogs.revision=$5 RETURNING revision`,
			current.ID, user.Login, botID(), data, p.Revision).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			panelError(w, conflict, 409)
			return
		}
		if err != nil {
			panelError(w, "Не удалось сохранить тестовый диалог", 503)
			return
		}
		if err = p.syncDebug(ctx, tx, current.ID, user.Login, archive); err != nil {
			panelError(w, "Не удалось сохранить Debug тестового диалога", 503, err)
			return
		}
		if err = tx.Commit(); err != nil {
			panelError(w, "Не удалось завершить сохранение тестового диалога", 503)
			return
		}
		if archive != nil && p.judge != nil {
			p.judge.sandbox = true
			p.judge.run(*archive, true)
		}
		http.Redirect(w, r, "/sandbox", http.StatusSeeOther)
	}
}

// Store sandbox checks inside the expiring trace, outside production quality
// statistics. A late check cannot recreate a deleted trace.
const sandboxJudgeSQL = `UPDATE bot_debug_traces SET turn=jsonb_set(turn,'{SandboxChecks}',
 COALESCE(turn->'SandboxChecks','[]'::jsonb) || jsonb_build_array(jsonb_build_object(
 'ordinal',$3::int,'stage',$4::text,'verdict',$5::text,'detail',$6::text,'requests',$8::text[],
 'usage',jsonb_build_object('InputTokens',$9::bigint,'OutputTokens',$10::bigint,'Cost',$11::numeric,
 'DurationMS',$12::bigint,'Incomplete',$13::boolean))))
 WHERE tenant_id=$1 AND trace_id=$2 AND source='test_panel' AND conversation_id='sandbox'
 AND expires_at>now() AND $7::timestamptz>now()`

func (p *sandboxPage) markDebug(ctx context.Context, db *sql.DB, tenantID int64, login string) error {
	byTrace := map[string]int{}
	for i, l := range p.Lines {
		if l.Turn != nil {
			byTrace[l.Turn.TraceID] = i
		}
	}
	if len(byTrace) == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT trace_id FROM bot_debug_traces JOIN tenant_debug_settings USING(tenant_id)
 WHERE tenant_id=$1 AND login=$2 AND enabled AND source='test_panel' AND conversation_id='sandbox' AND expires_at>now()`, tenantID, login)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var trace string
		if err := rows.Scan(&trace); err != nil {
			return err
		}
		if i, ok := byTrace[trace]; ok {
			p.Lines[i].Debug = true
		}
	}
	return rows.Err()
}

func (p *sandboxPage) syncDebug(ctx context.Context, tx *sql.Tx, tenantID int64, login string, turn *botTurn) error {
	keep := []string{}
	for _, line := range p.Lines {
		if line.Turn != nil {
			keep = append(keep, line.Turn.TraceID)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bot_debug_traces WHERE tenant_id=$1 AND login=$2 AND source='test_panel'
 AND conversation_id='sandbox' AND NOT (trace_id=ANY($3::text[]))`, tenantID, login, keep); err != nil {
		return err
	}
	if turn == nil {
		return nil
	}
	return insertBotDebugTrace(ctx, tx, tenantID, "test_panel", login, "sandbox", 0, *turn)
}
