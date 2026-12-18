package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func testManualOutbox(t *testing.T, db *sql.DB, org int64) {
	ctx := t.Context()
	const login = "operator@test.example"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH u AS (INSERT INTO users(email,display_name) VALUES($1,'test') RETURNING id)
 INSERT INTO memberships(tenant_id,user_id,role) SELECT $2,id,'operator' FROM u`, login, org)
	if err := saveIncomingMessage(ctx, db, org, "umnico", incomingMessage{ConversationID: "815", ChannelID: "95", MessageID: "test", AccountID: "12", Text: "test"}); err != nil {
		t.Fatal(err)
	}
	var head int64
	if err := db.QueryRow("SELECT id FROM messages WHERE tenant_id=$1 AND conversation_id='815'", org).Scan(&head); err != nil {
		t.Fatal(err)
	}
	call := func(action, id, user string, tenantID int64, want int) manualStatus {
		t.Helper()
		var b bytes.Buffer
		writer := multipart.NewWriter(&b)
		writer.WriteField("body", "test body")
		writer.WriteField("head", fmt.Sprint(head))
		part, err := writer.CreateFormFile("media", "file.pdf")
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte("%PDF-1.6 test"))
		writer.Close()
		r := httptest.NewRequest("POST", "/outbox?id="+id+"&action="+action, &b)
		r.Pattern = "POST /dialogs/umnico/{account}/{conversation}/outbox"
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.SetPathValue("account", "12")
		r.SetPathValue("conversation", "815")
		w := httptest.NewRecorder()
		watchTenant(db, tenantID, w, r, func(out http.ResponseWriter) {
			manualOutbox(db)(out, r, tenant{ID: tenantID}, account{Login: user, Role: "operator"})
		})
		if w.Code != want {
			t.Fatalf("outbox %d %s", w.Code, w.Body.String())
		}
		var state manualStatus
		if w.Code == 200 {
			if err = json.Unmarshal(w.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
		}
		return state
	}
	id := botID()
	st := call("send", id, login, org, 200)
	if st.Status != "pending" || st.Remaining < 9000 || st.Remaining > 10000 {
		t.Fatal(st)
	}
	call("send", id, login, org, 200)
	call("cancel", id, "other", org, 404)
	call("cancel", id, login, org+1, 404)
	call("send", botID(), login, org, 409)
	var logged bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1 AND detail LIKE '%в очереди%' AND NOT important)", org).Scan(&logged); err != nil || !logged {
		t.Fatal("missing error without debug", err)
	}
	take := func(want bool) *manualItem {
		t.Helper()
		item, err := takeManual(ctx, db)
		if err != nil || (item != nil) != want {
			t.Fatal("claim", err)
		}
		return item
	}
	take(false)
	st = call("cancel", id, login, org, 200)
	if st.Status != "cancelled" || st.Body != "test body" || st.Filename != "file.pdf" || string(st.Media) != "%PDF-1.6 test" {
		t.Fatal("undo")
	}
	exec("UPDATE manual_outbox SET due_at=now()-interval '1 second'")
	take(false)
	incoming := func(messageID string) {
		t.Helper()
		if err := saveIncomingMessage(ctx, db, org, "umnico", incomingMessage{ConversationID: "815", ChannelID: "95", MessageID: messageID, AccountID: "12", Text: "follow-up"}); err != nil {
			t.Fatal(err)
		}
	}
	incoming("before-click")
	id = botID()
	call("send", id, login, org, 200)
	incoming("during-delay")
	exec("UPDATE manual_outbox SET due_at=now()-interval '1 second'")
	if call("cancel", id, login, org, 200).Status != "pending" {
		t.Fatal("late cancellation")
	}
	item := take(true)
	take(false)
	var sends atomic.Int32
	var shared atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/account/me":
			if shared.Load() {
				fmt.Fprint(w, `{"account":{"id":12}}`)
				return
			}
			fmt.Fprint(w, `{"account":{"id":12},"user":{"id":83}}`)
		case "/managers":
			fmt.Fprint(w, `[{"id":83,"confirmed":true},{"id":84,"confirmed":true},{"id":85}]`)
		case "/messaging/815/sources":
			fmt.Fprint(w, `[{"id":"95","realId":55}]`)
		case "/messaging/upload":
			if r.FormValue("source") != "55" {
				t.Error("wrong upload source")
			}
			f, h, err := r.FormFile("media")
			if err != nil || h.Header.Get("Content-Type") != "application/pdf" {
				t.Error("bad attachment")
				return
			}
			f.Close()
			fmt.Fprint(w, `{"type":"doc","media":{"id":123}}`)
		case "/messaging/815/send":
			var got struct {
				UserID           int
				Source, CustomID string
				Message          struct {
					Text       string
					Attachment struct{ Type string }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Source != "55" || got.UserID != 83 || got.CustomID != id || got.Message.Text != "test body" || got.Message.Attachment.Type != "doc" {
				t.Error("wrong message")
			}
			if sends.Add(1) == 2 {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprint(w, `[{"messageId":89}]`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	api := umnicoMessaging{baseURL: server.URL, client: server.Client()}
	if state, err := deliverManual(ctx, db, item, api); err != nil || state != "accepted" || sends.Load() != 1 {
		t.Fatal(state, err)
	}
	exec("UPDATE manual_outbox SET status='accepted' WHERE request_id=$1", id)
	if err := db.QueryRow("SELECT max(id) FROM messages WHERE tenant_id=$1 AND conversation_id='815'", org).Scan(&head); err != nil {
		t.Fatal(err)
	}
	id = botID()
	exec("UPDATE manual_outbox SET created_at=now()-interval '5 minutes'")
	call("send", id, login, org, 200)
	exec("UPDATE manual_outbox SET due_at=now()-interval '1 second'")
	item = take(true)
	shared.Store(true)
	if state, err := deliverManual(ctx, db, item, api); state != "failed" || err == nil || !strings.Contains(manualReason(err), "Выберите отправителя") || sends.Load() != 1 {
		t.Fatal("ambiguous sender", state, err)
	}
	exec("UPDATE messaging_webhooks SET sender_id=83 WHERE tenant_id=$1 AND provider='umnico'", org)
	if state, _ := deliverManual(ctx, db, item, api); state != "changed" {
		t.Fatal("sender changed")
	}
	item.Sender = 83
	item.Draft = botID()
	if state, _ := deliverManual(ctx, db, item, api); state != "changed" {
		t.Fatal("withdrawn draft")
	}
	incoming("after-draft")
	item.Source = "other"
	if state, _ := deliverManual(ctx, db, item, api); state != "changed" {
		t.Fatal("channel changed")
	}
	item.Source = "95"
	if state, err := deliverManual(ctx, db, item, api); err == nil || state != "unknown" || sends.Load() != 2 {
		t.Fatal("empty result was retried or treated as success", state, err)
	}
	exec("UPDATE dialog_profiles SET umnico_customer_id='changed' WHERE tenant_id=$1 AND conversation_id='815'", org)
	if state, err := deliverManual(ctx, db, item, api); err != nil || state != "changed" || sends.Load() != 2 {
		t.Fatal("recipient changed", err)
	}
	finishManual(ctx, db, item, "failed", manualFailure("Выберите отправителя в настройках Umnico"))
	if err := db.QueryRow("SELECT count(*)=1 AND bool_and(tenant_id=$1 AND detail LIKE '%Выберите отправителя%' AND NOT important) FROM app_alerts WHERE trace=$2", org, item.ID).Scan(&logged); err != nil || !logged {
		t.Fatal("sender failure log", err)
	}
	if st := call("cancel", item.ID, login, org, 200); st.Status != "failed" || !strings.Contains(st.Failure, "Выберите отправителя") {
		t.Fatal("missing failure reason")
	}
	take(false)
}
func TestManualFormRejectsMarkup(t *testing.T) {
	var b bytes.Buffer
	wr := multipart.NewWriter(&b)
	p, _ := wr.CreateFormFile("media", "photo.png")
	fmt.Fprint(p, "<html>invalid</html>")
	wr.Close()
	r := httptest.NewRequest("POST", "/", strings.NewReader(b.String()))
	r.Header.Set("Content-Type", wr.FormDataContentType())
	if new(manualItem).parse(r) == nil {
		t.Fatal("unexpected file accepted")
	}
}
