package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Shared conversation history is separate from every authenticated user's sandbox.
const draftLogin = ""

type draftJobKey struct{}
type draftJob struct {
	Org         tenant
	Key         dialogKey
	Zone, Token string
	Message     int64
}

// Called only in the live ingestion transaction, never by a list scan or a history import.
func scheduleIncomingDraft(ctx context.Context, tx *sql.Tx, org int64, key dialogKey, message int64) error {
	limits := activeSpecBundle.modelLimits
	_, err := tx.ExecContext(ctx, `
		UPDATE dialog_profiles p SET draft_message=m.id, draft_token='', draft_trace='', draft_attempts=0,
			draft_status=CASE WHEN p.handoff_trace='' AND NOT m.outgoing AND btrim(m.body)<>'' AND t.dialog_bot_enabled
				AND coalesce(p.hints_override,t.dialog_hints) AND m.sent_at>=t.draft_started_at
				AND m.sent_at>=now()-make_interval(hours=>$7) AND m.sent_at<=now()+interval '5 minutes'
				AND p.resolved_message_id IS DISTINCT FROM m.id THEN 'queued' ELSE '' END,
			draft_due=clock_timestamp()+make_interval(mins=>coalesce(t.draft_delay_minutes,$6)),
			draft_expires=m.sent_at+make_interval(hours=>$7)
		FROM tenants t, messages m
		WHERE p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
			AND t.id=p.tenant_id AND m.id=$5 AND p.draft_message IS DISTINCT FROM m.id
			AND m.id=(SELECT id FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3
				AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1)`,
		org, key.Provider, key.AccountID, key.ConversationID, message, limits.DraftDelay, limits.DraftFreshHours)
	return err
}

func requestDraft(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, org tenant, user account) {
		w.Header().Set("Cache-Control", "no-store")
		if user.Role != "admin" && user.Role != "operator" {
			panelError(w, "Нет доступа к чату", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Не удалось прочитать действие с черновиком", 400, err)
			return
		}
		message, err := strconv.ParseInt(r.PostForm.Get("message"), 10, 64)
		action := r.PostForm.Get("action")
		if err == nil && message > 0 && (action == "take" || action == "finish") {
			var saved int64
			err = db.QueryRowContext(r.Context(), `UPDATE dialog_profiles p SET
				handoff_taken=($7='take'),handoff_trace=CASE WHEN $7='take' THEN handoff_trace ELSE '' END,
				resolved_message_id=CASE WHEN $7='finish' THEN $5 ELSE resolved_message_id END,
				draft_status=CASE WHEN $7='finish' THEN '' ELSE draft_status END,
				draft_token=CASE WHEN $7='finish' THEN '' ELSE draft_token END,
				draft_trace=CASE WHEN $7='finish' THEN '' ELSE draft_trace END
				WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
				AND handoff_trace<>'' AND handoff_trace=$6
				AND $5=(SELECT id FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3
					AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1)
				RETURNING tenant_id`, org.ID, r.PathValue("provider"), r.PathValue("account"),
				r.PathValue("conversation"), message, r.PostForm.Get("token"), action).Scan(&saved)
			if errors.Is(err, sql.ErrNoRows) {
				w.Header().Set("X-Chat-Changed", "1")
			} else if err != nil {
				panelError(w, "Не удалось изменить состояние передачи оператору", 503, err)
				return
			}
			w.WriteHeader(204)
			return
		}
		if err != nil || message <= 0 || (action != "start" && action != "retry" && action != "reject") {
			panelError(w, "Некорректное действие с черновиком", 400)
			return
		}
		var status string
		err = db.QueryRowContext(r.Context(), `UPDATE dialog_profiles p SET
			draft_status=CASE WHEN $6='reject' THEN 'rejected' ELSE 'queued' END,
			draft_message=$5,draft_due=clock_timestamp(), draft_attempts=0,
			draft_expires=now()+make_interval(hours=>$8),draft_token='',draft_trace=''
			FROM tenants t WHERE t.id=p.tenant_id AND t.dialog_bot_enabled AND coalesce(p.hints_override,t.dialog_hints)
			AND p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
			AND p.resolved_message_id IS DISTINCT FROM $5
			AND p.handoff_trace='' AND $5=(SELECT CASE WHEN NOT outgoing AND btrim(body)<>'' THEN id END FROM messages
				WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1)
			AND (($6='start' AND (p.draft_message IS DISTINCT FROM $5 OR p.draft_status IN ('','queued')))
				OR (p.draft_message=$5 AND p.draft_token=$7 AND
					(($6='retry' AND p.draft_status IN ('failed','ready','silent','rejected')) OR ($6='reject' AND p.draft_status='ready'))))
			RETURNING draft_status`, org.ID, r.PathValue("provider"), r.PathValue("account"), r.PathValue("conversation"), message, action, r.PostForm.Get("token"), activeSpecBundle.modelLimits.DraftFreshHours).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			w.Header().Set("X-Chat-Changed", "1")
		} else if err != nil {
			panelError(w, "Не удалось изменить задание бота", 503, err)
			return
		}
		w.WriteHeader(204)
	}
}

func claimDraft(ctx context.Context, db *sql.DB) (*draftJob, error) {
	var status string
	job := &draftJob{Token: botID()}
	err := db.QueryRowContext(ctx, `
		WITH candidate AS (
			SELECT p.tenant_id,p.provider,p.account_id,p.conversation_id
			FROM dialog_profiles p
			WHERE handoff_trace='' AND draft_status IN ('queued','running') AND draft_due<=now()
			AND (draft_lease IS NULL OR draft_lease<now())
			ORDER BY draft_due,draft_message LIMIT 1 FOR UPDATE OF p SKIP LOCKED
		)
		UPDATE dialog_profiles p SET draft_status=CASE
			WHEN NOT t.dialog_bot_enabled OR NOT coalesce(p.hints_override,t.dialog_hints)
				OR p.resolved_message_id=p.draft_message
				OR p.draft_message IS DISTINCT FROM (SELECT id FROM messages WHERE tenant_id=p.tenant_id
					AND provider=p.provider AND account_id=p.account_id AND conversation_id=p.conversation_id
					ORDER BY sent_at DESC,id DESC LIMIT 1) THEN ''
			WHEN p.draft_expires<=now() OR p.draft_attempts >= $2 THEN 'failed'
			ELSE 'running' END, draft_token=$1, draft_lease=now()+interval '30 seconds',draft_attempts=draft_attempts+1
		FROM candidate c, tenants t WHERE t.id=c.tenant_id AND
			(p.tenant_id,p.provider,p.account_id,p.conversation_id)=(c.tenant_id,c.provider,c.account_id,c.conversation_id)
		RETURNING t.id,t.name,t.timezone,p.provider,p.account_id,p.conversation_id,p.draft_message,p.draft_status`,
		job.Token, activeSpecBundle.modelLimits.DraftClaims).Scan(&job.Org.ID, &job.Org.Name, &job.Zone, &job.Key.Provider, &job.Key.AccountID, &job.Key.ConversationID, &job.Message, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if status != "running" {
		if status == "failed" {
			writeTraceAlert(db, job.Org.ID, "Очередь бота", "Истёк срок обработки или исчерпаны попытки восстановления", caller(0), job.Token)
		}
		return nil, nil
	}
	return job, nil
}

func (j *draftJob) publish(ctx context.Context, tx *sql.Tx, turn botTurn) error {
	status := "ready"
	switch {
	case turn.State.Handoff != nil:
		status = "handoff"
	case turn.DraftFailed:
		status = "failed"
	case turn.NoReply():
		status = "silent"
	case len(turn.Messages()) == 0:
		status = "failed"
	}
	lock := fmt.Sprintf("%d/%s/%s/%s", j.Org.ID, j.Key.Provider, j.Key.AccountID, j.Key.ConversationID)
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lock); err != nil {
		return err
	}
	var saved int64
	// A handoff survives later messages without changing the configured mode.
	err := tx.QueryRowContext(ctx, `UPDATE dialog_profiles p SET draft_status=$7,draft_trace=$6,draft_lease=NULL,
		handoff_trace=CASE WHEN $7='handoff' THEN $6 ELSE '' END
		FROM tenants t WHERE t.id=p.tenant_id AND t.dialog_bot_enabled AND coalesce(p.hints_override,t.dialog_hints)
			AND p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
			AND p.handoff_trace='' AND p.draft_message=$5 AND p.draft_token=$6 AND p.draft_status='running'
			AND p.resolved_message_id IS DISTINCT FROM $5
			AND $5=(SELECT CASE WHEN NOT outgoing THEN id END FROM messages WHERE tenant_id=$1 AND provider=$2
				AND account_id=$3 AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1)
			RETURNING draft_message`, j.Org.ID, j.Key.Provider, j.Key.AccountID, j.Key.ConversationID, j.Message, j.Token, status).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return errBotConflict
	}
	return err
}

// The heartbeat doubles as cancellation when a newer webhook replaces this job.
func (j *draftJob) monitor(ctx context.Context, db *sql.DB, cancel context.CancelFunc) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			var id int64
			err := db.QueryRowContext(ctx, `UPDATE dialog_profiles SET draft_lease=now()+interval '30 seconds'
				WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
				AND draft_token=$5 AND draft_status='running' RETURNING draft_message`,
				j.Org.ID, j.Key.Provider, j.Key.AccountID, j.Key.ConversationID, j.Token).Scan(&id)
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
					writeTraceAlert(db, j.Org.ID, "Очередь бота", "Продление задания · "+safeCause(err), caller(0), j.Token)
				}
				cancel()
				return
			}
		}
	}
}

func runDraftWorker(ctx context.Context, db *sql.DB, credentials credentialStore) {
	for ctx.Err() == nil {
		job, err := claimDraft(ctx, db)
		if err != nil && ctx.Err() == nil {
			recordAlert(db, 0, "Очередь бота", "Получение задания · "+safeCause(err))
		}
		if job != nil {
			job.run(ctx, db, credentials)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (j *draftJob) run(parent context.Context, db *sql.DB, credentials credentialStore) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(activeSpecBundle.modelLimits.DraftJobSeconds)*time.Second)
	defer cancel()
	var page dialogPreviewPage
	reported := false
	defer func() {
		if recover() != nil {
			page.Error = "Внутренняя ошибка фоновой обработки"
			reported = false
		}
		if parent.Err() != nil {
			return
		} // The next instance reclaims expired leases.
		if page.Error != "" && !reported {
			writeTraceAlert(db, j.Org.ID, "Черновик", page.Error, caller(0), j.Token)
		}
		// If publish succeeded it already atomically closed the lease.
		_, err := db.ExecContext(parent, `UPDATE dialog_profiles SET draft_lease=NULL,
			draft_status=CASE WHEN draft_token=$5 THEN 'failed' ELSE draft_status END
			WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
			AND (draft_status='running' AND draft_token=$5 OR draft_token='' AND draft_lease IS NOT NULL)`,
			j.Org.ID, j.Key.Provider, j.Key.AccountID, j.Key.ConversationID, j.Token)
		if err != nil && parent.Err() == nil {
			writeTraceAlert(db, j.Org.ID, "Очередь бота", "Завершение задания · "+safeCause(err), caller(0), j.Token)
		}
	}()
	loc, err := parseTimezone(j.Zone)
	if err != nil {
		page.Error = "Недоступен часовой пояс организации"
		return
	}
	ctx = context.WithValue(ctx, requestZones{}, requestZones{loc, loc})
	ctx = context.WithValue(ctx, draftJobKey{}, j)
	ctx = context.WithValue(ctx, diagnosticsContextKey{}, diagnosticsEnabled(ctx, db))
	go j.monitor(ctx, db, cancel)
	processPreview(ctx, db, credentials, j.Org, account{Role: "admin", Login: draftLogin}, j.Key, j.Token, &page, &reported)
}

type draftView struct {
	Handoff, Taken, StaleReply bool
	dialogPreviewPage
	Message       int64
	Status, Token string
	Seconds       int
	Warn          bool
	WarnAfter     int
}

func readDraft(w http.ResponseWriter, r *http.Request, db *sql.DB, org tenant, user account, key dialogKey) {
	w.Header().Set("Cache-Control", "no-store")
	var view draftView
	var raw, payloads []byte
	var inactive string
	err := db.QueryRowContext(r.Context(), `SELECT m.id,p.draft_status,coalesce(nullif(p.handoff_trace,''),p.draft_token),
		p.handoff_trace<>'',p.handoff_taken,p.handoff_trace<>'' AND
		    (p.draft_trace<>p.handoff_trace OR p.draft_message IS DISTINCT FROM m.id OR m.outgoing OR NOT t.dialog_bot_enabled),
		greatest(0,ceil(extract(epoch from (p.draft_due-clock_timestamp())))::int),
		CASE WHEN p.handoff_trace<>'' THEN ''
		     WHEN NOT t.dialog_bot_enabled THEN 'disabled'
		     WHEN m.outgoing THEN 'answered'
		     WHEN p.resolved_message_id=m.id THEN 'resolved'
		     WHEN btrim(m.body)='' THEN 'no_text'
		     WHEN p.draft_status<>'' AND p.draft_message IS DISTINCT FROM m.id THEN 'idle'
		     WHEN NOT coalesce(p.hints_override,t.dialog_hints) AND p.draft_status<>'handoff' THEN 'manual'
		     ELSE '' END,
		b.turn,coalesce(b.created_at < now()-make_interval(mins=>$5),false),
		greatest(0,ceil(extract(epoch from (b.created_at+make_interval(mins=>$5)-now())))::int),
		CASE WHEN $6 THEN d.payloads END
	FROM dialog_profiles p JOIN tenants t ON t.id=p.tenant_id
	JOIN LATERAL (SELECT id,outgoing,body FROM messages WHERE tenant_id=$1 AND provider=$2
		AND account_id=$3 AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1) m ON true
	LEFT JOIN pilot_turns b ON b.tenant_id=p.tenant_id AND b.login=$7 AND b.conversation_id=$8 AND b.request_id=coalesce(nullif(p.handoff_trace,''),p.draft_trace)
	LEFT JOIN bot_debug_traces d ON d.tenant_id=p.tenant_id AND d.trace_id=b.request_id AND d.expires_at>now()
	WHERE p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4`,
		org.ID, key.Provider, key.AccountID, key.ConversationID, activeSpecBundle.modelLimits.DraftWarnMinutes, user.Role == "admin", draftLogin, draftConversationID(key)).
		Scan(&view.Message, &view.Status, &view.Token, &view.Handoff, &view.Taken, &view.StaleReply, &view.Seconds, &inactive, &raw, &view.Warn, &view.WarnAfter, &payloads)
	if errors.Is(err, sql.ErrNoRows) {
		inactive, err = "idle", nil
	}
	if view.Handoff {
		view.Status = "handoff"
		if view.Taken {
			view.Status = "taken"
		}
	}
	if err == nil && inactive != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		renderChecked(w, "live-draft", draftView{Status: inactive})
		return
	}
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &view.Turn)
		if view.StaleReply {
			view.Turn.Replies, view.Turn.Reply = nil, ""
		}
	}
	if err == nil && user.Role == "admin" && view.Turn.TraceID != "" {
		view.Debug, err = botDebugEnabled(r.Context(), db, org.ID)
		if err == nil && view.Debug && len(payloads) > 0 {
			err = json.Unmarshal(payloads, &view.Turn.Payloads)
		}
	}
	if err != nil {
		panelError(w, "Не удалось загрузить черновик", 503, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	renderChecked(w, "live-draft", view)
}
