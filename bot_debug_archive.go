package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

func botDebugDay(now time.Time) time.Time {
	local := now.In(dialogTimeZone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, dialogTimeZone)
}

func botDebugExpiry(now time.Time) time.Time {
	return botDebugDay(now).AddDate(0, 0, 1)
}

func storeBotDebugTrace(ctx context.Context, db *sql.DB, enabled bool, tenantID int64, source, login, conversationID string, through int64, turn botTurn) {
	if !enabled || turn.TraceID == "" {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := insertBotDebugTrace(saveCtx, db, tenantID, source, login, conversationID, through, turn); err != nil {
		writeTraceAlert(db, tenantID, "Debug", "Не удалось сохранить трассу · "+safeCause(err), caller(0), turn.TraceID)
	}
}

func insertBotDebugTrace(ctx context.Context, db *sql.DB, tenantID int64, source, login, conversationID string, through int64, turn botTurn) error {
	raw, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	raw, err = redactDebugJSON(raw, "")
	if err != nil {
		return err
	}
	payloads := turn.Payloads
	if payloads == nil {
		payloads = []botPayload{}
	}
	payloadJSON, err := json.Marshal(payloads)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO bot_debug_traces
		    (tenant_id, trace_id, source, login, conversation_id, through_message_id, turn, payloads, expires_at)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9
		WHERE $9::timestamptz > clock_timestamp()
		  AND EXISTS (SELECT 1 FROM tenant_debug_settings WHERE tenant_id=$1 AND enabled)
		ON CONFLICT (tenant_id, trace_id) DO NOTHING
	`, tenantID, turn.TraceID, source, login, conversationID, through, raw, payloadJSON, botDebugExpiry(turn.CreatedAt))
	return err
}

func redactDebugJSON(raw []byte, token string) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(redactDebugValue(value, token))
}

var debugKeyNormalizer = strings.NewReplacer("_", "", "-", "", " ", "")

func redactDebugValue(value any, token string) any {
	switch v := value.(type) {
	case map[string]any:
		for key, field := range v {
			switch strings.ToLower(debugKeyNormalizer.Replace(key)) {
			case "apikey", "authorization", "accesstoken", "password", "secret", "usertoken", "refreshtoken", "clientsecret", "cookie", "setcookie":
				v[key] = "[redacted]"
			default:
				v[key] = redactDebugValue(field, token)
			}
		}
	case []any:
		for i, field := range v {
			v[i] = redactDebugValue(field, token)
		}
	case string:
		if text := strings.TrimSpace(v); strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
			if json.Valid([]byte(text)) {
				if raw, err := redactDebugJSON([]byte(text), token); err == nil {
					return string(raw)
				}
			}
		}
		return redactDebugText(v, token)
	}
	return value
}

func cleanupBotDebug(ctx context.Context, db *sql.DB, cutoff time.Time) bool {
	ok := true
	for _, query := range []string{
		"DELETE FROM bot_debug_traces WHERE expires_at <= $1",
		"UPDATE judge_results SET detail='', requests='{}' WHERE expires_at <= $1 AND (detail<>'' OR cardinality(requests)>0)",
		"DELETE FROM pilot_turn_debug WHERE expires_at <= $1",
	} {
		queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := db.ExecContext(queryCtx, query, cutoff)
		cancel()
		if err != nil && ctx.Err() == nil {
			ok = false
			recordAlert(db, 0, "Debug", "Не удалось удалить просроченные данные · "+safeCause(err))
		}
	}
	return ok
}

func runBotDebugCleanup(ctx context.Context, db *sql.DB) {
	for ctx.Err() == nil {
		now := time.Now()
		next := botDebugExpiry(now)
		if !cleanupBotDebug(ctx, db, botDebugDay(now)) {
			retry := time.Now().Add(time.Minute)
			if retry.Before(next) {
				next = retry
			}
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
