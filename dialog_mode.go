package main

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
)

type dialogMode struct {
	Enabled, DefaultHints bool
	Override              sql.NullBool
}

func (m dialogMode) Hints() bool {
	return m.Enabled && (m.Override.Valid && m.Override.Bool || !m.Override.Valid && m.DefaultHints)
}

func (m dialogMode) State() string {
	if !m.Enabled {
		return "off"
	}
	if m.Override.Valid {
		if m.Override.Bool {
			return "hints"
		}
		return "manual"
	}
	if m.DefaultHints {
		return "inherit-hints"
	}
	return "inherit-manual"
}

func dbMode(ctx context.Context, db *sql.DB, tenantID int64, key dialogKey, mode *dialogMode) error {
	return db.QueryRowContext(ctx, `SELECT t.dialog_bot_enabled,t.dialog_hints,p.hints_override
		FROM tenants t LEFT JOIN dialog_profiles p ON p.tenant_id=t.id AND p.provider=$2
		AND p.account_id=$3 AND p.conversation_id=$4 WHERE t.id=$1`,
		tenantID, key.Provider, key.AccountID, key.ConversationID).Scan(&mode.Enabled, &mode.DefaultHints, &mode.Override)
}

func saveDialogMode(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		key := dialogKey{r.PathValue("provider"), r.PathValue("account"), r.PathValue("conversation")}
		global := key.ConversationID == ""
		if user.Role != "admin" && (global || user.Role != "operator") {
			panelError(w, "Нет доступа к режиму", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Не удалось прочитать режим", http.StatusBadRequest, err)
			return
		}
		value := r.PostForm.Get("mode")
		if value != "manual" && value != "hints" && (global || value != "inherit") {
			panelError(w, "Недоступный режим чата", http.StatusBadRequest)
			return
		}
		var err error
		target := "/settings?saved=1#dialog-mode"
		if global {
			delay := r.PostForm.Get("delay")
			switch delay {
			case "", "0", "1", "2", "5", "10":
			default:
				panelError(w, "Недоступный интервал бота", http.StatusBadRequest)
				return
			}
			_, err = db.ExecContext(r.Context(), "UPDATE tenants SET dialog_bot_enabled=$2,dialog_hints=$3,draft_delay_minutes=coalesce(nullif($4,'')::int,draft_delay_minutes) WHERE id=$1",
				current.ID, r.PostForm.Get("enabled") == "1", value == "hints", delay)
		} else {
			target = strings.TrimSuffix(r.URL.EscapedPath(), "/mode")
			override := sql.NullBool{Valid: value != "inherit", Bool: value == "hints"}
			var result sql.Result
			result, err = db.ExecContext(r.Context(), `UPDATE dialog_profiles p SET hints_override=$5,
				draft_status=CASE WHEN NOT coalesce(p.hints_override,t.dialog_hints) AND coalesce($5,t.dialog_hints)
					AND p.handoff_trace='' AND p.draft_status='' AND p.draft_expires>now() AND p.resolved_message_id IS DISTINCT FROM p.draft_message
					AND p.draft_message=(SELECT CASE WHEN NOT outgoing AND btrim(body)<>'' AND sent_at>=t.draft_started_at THEN id END
						FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
						ORDER BY sent_at DESC,id DESC LIMIT 1) THEN 'queued' ELSE draft_status END
				FROM tenants t WHERE p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
				AND t.id=p.tenant_id AND t.dialog_bot_enabled`, current.ID, key.Provider, key.AccountID, key.ConversationID, override)
			if err == nil {
				var n int64
				n, err = result.RowsAffected()
				if err == nil && n == 0 {
					panelError(w, "Чат недоступен или бот выключен", http.StatusConflict)
					return
				}
			}
		}
		if err != nil {
			panelError(w, "Не удалось сохранить режим чатов", http.StatusServiceUnavailable, err)
			return
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}
