package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func testLiveDrafts(t *testing.T, db *sql.DB, org int64, key dialogKey, add func(int, bool)) {
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q, org); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE tenants SET dialog_hints=true WHERE id=$1")
	status := func(want string) int64 {
		t.Helper()
		var s string
		var id int64
		if err := db.QueryRow("SELECT draft_status,coalesce(draft_message,0) FROM dialog_profiles WHERE tenant_id=$1 AND conversation_id='72'", org).Scan(&s, &id); err != nil || s != want {
			t.Fatalf("status %s want %s err %v", s, want, err)
		}
		return id
	}
	post := func(action string, id int64, token string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/draft", strings.NewReader(fmt.Sprintf("action=%s&message=%d&token=%s", action, id, token)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetPathValue("provider", key.Provider)
		r.SetPathValue("account", key.AccountID)
		r.SetPathValue("conversation", key.ConversationID)
		w := httptest.NewRecorder()
		requestDraft(db)(w, r, tenant{ID: org}, account{Role: "operator"})
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	claim := func() *draftJob {
		t.Helper()
		job, err := claimDraft(ctx, db)
		if err != nil || job == nil || job.Org.ID != org {
			t.Fatal("claim", job, err)
		}
		return job
	}
	save := func(j *draftJob, version int64, intent string) error {
		turn := botTurn{TraceID: j.Token, Intent: intent, State: botState{Version: version + 1}}
		if intent == "handoff" {
			turn.State.Handoff = &botHandoff{Reason: "operator"}
		}
		if intent != "no_reply" {
			turn.Replies = []replyPart{{"first", "Первый блок"}, {"second", "Второй блок"}}
		}
		return saveBotTurn(context.WithValue(ctx, draftJobKey{}, j), db, org, draftLogin, draftConversationID(key), "yclients", version, turn)
	}
	status("")
	add(6, false)
	first := status("queued")
	add(7, false)
	latest := status("queued")
	if latest == first {
		t.Fatal("new head ignored")
	}
	var delayed bool
	if err := db.QueryRow("SELECT draft_due>now()+interval '110 seconds' FROM dialog_profiles WHERE tenant_id=$1 AND conversation_id='72'", org).Scan(&delayed); err != nil || !delayed {
		t.Fatal("delay", err)
	}
	post("start", first, "")
	if j, err := claimDraft(ctx, db); err != nil || j != nil {
		t.Fatal("stale click", err)
	}
	post("start", latest, "")
	j := claim()
	if duplicate, err := claimDraft(ctx, db); err != nil || duplicate != nil {
		t.Fatal("duplicate claim", err)
	}
	add(8, false)
	if err := save(j, 0, "answer"); err != errBotConflict {
		t.Fatal("published outdated result", err)
	}
	exec("UPDATE dialog_profiles SET draft_lease=now()-interval '1 second' WHERE tenant_id=$1")
	latest = status("queued")
	post("start", latest, "")
	j = claim()
	if err := save(j, 0, "answer"); err != nil {
		t.Fatal(err)
	}
	status("ready")
	for _, role := range []string{"admin", "operator"} {
		w := httptest.NewRecorder()
		readDraft(w, httptest.NewRequest("GET", "/?preview", nil), db, tenant{ID: org}, account{Role: role}, key)
		if w.Code != 200 || strings.Count(w.Body.String(), "chat-bubble bot-example") != 2 {
			t.Fatalf("shared draft %d %s", w.Code, w.Body.String())
		}
	}
	post("reject", latest, j.Token)
	status("rejected")
	checkPanel := func(label string, retry bool) {
		t.Helper()
		w := httptest.NewRecorder()
		readDraft(w, httptest.NewRequest("GET", "/?preview", nil), db, tenant{ID: org}, account{Role: "operator"}, key)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, label) || strings.Contains(body, "bot-example") ||
			strings.Contains(body, `data-command="retry"`) != retry {
			t.Fatal("wrong draft panel", w.Code, label)
		}
	}
	checkPanel("Черновик отклонён", true)
	post("retry", latest, "")
	j = claim()
	if err := save(j, 1, "no_reply"); err != nil {
		t.Fatal(err)
	}
	status("silent")
	q := chatQueue{Filter: "bot"}
	rows, _, _, _, err := queuedDialogs(ctx, db, org, key, 0, 50, "", &q)
	if err != nil || q.Bot != 1 || q.Waiting != 0 || len(rows) != 1 || rows[0].Unread {
		t.Fatal("no reply", q, err)
	}
	add(9, true)
	status("")
	checkPanel("Ждём ответа клиента", false)
	add(10, false)
	status("queued")
	exec("UPDATE tenants SET dialog_bot_enabled=false WHERE id=$1")
	status("")
	exec("UPDATE tenants SET dialog_bot_enabled=true WHERE id=$1")
	status("")
	exec("UPDATE tenants SET draft_delay_minutes=0 WHERE id=$1")
	add(11, false)
	j = claim()
	exec("UPDATE dialog_profiles SET draft_lease=now()-interval '1 second' WHERE tenant_id=$1")
	recovered := claim()
	if j.Token == recovered.Token || save(j, 2, "answer") != errBotConflict {
		t.Fatal("expired lease could publish")
	}
	if err := save(recovered, 2, "handoff"); err != nil {
		t.Fatal(err)
	}
	status("handoff")
	var mode dialogMode
	if err := dbMode(ctx, db, org, key, &mode); err != nil || mode.State() != "inherit-hints" {
		t.Fatal("handoff changed inherited mode", mode.State(), err)
	}
	add(12, false)
	status("queued")
	exec("UPDATE dialog_profiles SET hints_override=true WHERE tenant_id=$1")
	add(13, false)
	j = claim()
	if err := save(j, 3, "handoff"); err != nil {
		t.Fatal(err)
	}
	status("handoff")
	if err := dbMode(ctx, db, org, key, &mode); err != nil || mode.State() != "hints" {
		t.Fatal("handoff changed explicit mode", mode.State(), err)
	}
	add(14, true)
	checkPanel("Ждём ответа клиента", false)
	add(15, false)
	status("queued")
	exec("UPDATE dialog_profiles SET hints_override=false WHERE tenant_id=$1")
	add(16, false)
	status("")
	checkPanel("В этом чате отвечает оператор", false)
	exec("UPDATE dialog_profiles SET hints_override=true WHERE tenant_id=$1")
	add(17, false)
	j = claim()
	j.run(ctx, db, credentialStore{db:db})
	status("failed")
	var logged bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1 AND trace=$2 AND component='Черновик' AND detail LIKE '%модели%')",org,j.Token).Scan(&logged);err!=nil || !logged {
		t.Fatal("worker error missing without debug",err)
	}
	post("retry", j.Message, j.Token)
	status("queued")
	exec("UPDATE dialog_profiles SET resolved_message_id=draft_message WHERE tenant_id=$1")
	status("")
	checkPanel("Вопрос закрыт", false)
}
