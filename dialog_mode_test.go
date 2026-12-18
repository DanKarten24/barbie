package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInlineDraft(t *testing.T) {
	// A handoff can still expose Debug to an admin when manual mode disables replay.
	for _, admin := range []bool{false, true} {
		var b bytes.Buffer
		page := panelPage{Admin: admin, SelectedDialog: &dialogSummary{Mode: dialogMode{Enabled: true}}}
		if err := panelTemplates.ExecuteTemplate(&b, "panel.html", page); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "/assets/trace.js") != admin || strings.Contains(b.String(), "data-replay") {
			t.Fatal("manual chat must support admin debug without enabling replay")
		}
	}
	turn := botTurn{TraceID: "test", Replies: []replyPart{{"first", "Первая часть"}, {"second", "Вторая часть"}}}
	for _, debug := range []bool{false, true} {
		var b bytes.Buffer
		view := draftView{dialogPreviewPage: dialogPreviewPage{Turn: turn, Debug: debug}, Status: "ready", Message: 1, Token: "token"}
		if err := panelTemplates.ExecuteTemplate(&b, "live-draft", view); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if strings.Count(html, "chat-bubble bot-example") != 2 || strings.Count(html, "class=\"ai-send\"") != 1 ||
			strings.Contains(html, "draft-warn") || strings.Contains(html, "Ответ подготовлен") || !strings.Contains(html, "data-command=\"retry\"") ||
			strings.Contains(html, "data-debug-content") != debug || strings.Contains(html, "<script>") {
			t.Fatal("incorrect live draft fragment")
		}
		b.Reset()
		view.Through = 1
		if err := panelTemplates.ExecuteTemplate(&b, "dialog-preview", view.dialogPreviewPage); err != nil ||
			strings.Contains(b.String(), "ai-send") || !strings.Contains(b.String(), "data-return") {
			t.Fatal("historical replay must be read only", err)
		}
	}
}

func TestDialogModePanel(t *testing.T) {
	for _, test := range []struct {
		mode dialogMode
		want string
		show bool
	}{
		{dialogMode{Enabled: true, DefaultHints: true}, "inherit-hints", true},
		{dialogMode{Enabled: true}, "inherit-manual", false},
		{dialogMode{true, false, sql.NullBool{Valid: true, Bool: true}}, "hints", true},
		{dialogMode{true, true, sql.NullBool{Valid: true}}, "manual", false},
		{dialogMode{false, true, sql.NullBool{Valid: true, Bool: true}}, "off", false},
	} {
		d := dialogSummary{Source: channelBadge("max"), Name: "Тест", Mode: test.mode, Phone: "+70000000000"}
		var b bytes.Buffer
		if err := panelTemplates.ExecuteTemplate(&b, "panel.html", panelPage{SelectedDialog: &d, Dialogs: []dialogSummary{d}}); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if strings.Contains(html, "<iframe") || strings.Contains(html, "chat-preview-dock") ||
			strings.Count(html, `id="chat-draft"`) != 1 || strings.Index(html, `id="chat-draft"`) < strings.Index(html, `class="chat-history"`) ||
			strings.Index(html, `id="chat-draft"`) > strings.Index(html, `class="manual-composer"`) {
			t.Fatal("draft must follow the history above the manual composer")
		}
		if strings.Count(html, `class="copy-phone" data-phone=`) != 2 || !strings.Contains(html, "<h1>Чаты</h1>") || strings.Count(html, "/assets/icons/max.svg") != 3 {
			t.Fatal("missing chat heading or phone controls")
		}
		if strings.Contains(html, "<small class=\"mode-hints\">Полуавто</small>") != (test.mode.Override.Valid && test.show) ||
			strings.Contains(html, "<small>Оператор</small>") != (test.mode.Override.Valid && !test.show) {
			t.Fatalf("unexpected list badge for %s", test.want)
		}
		if test.mode.Enabled {
			for _, label := range []string{">Общий ·", ">Авто</option>", ">Авто+</option>", ">Полуавто</option>", ">Оператор</option>"} {
				_, rest, found := strings.Cut(html, label)
				if !found {
					t.Fatalf("missing or misplaced mode %s", label)
				}
				html = rest
			}
		}
		if test.mode.Hints() != test.show || !strings.Contains(b.String(), "data-state=\""+test.want+"\"") || !strings.Contains(b.String(), "client-card") {
			t.Fatal(test.want)
		}
	}
}

func testDialogControls(t *testing.T, db *sql.DB, id int64, key dialogKey) {
	t.Helper()
	ctx := t.Context()
	var other int64
	if err := db.QueryRow("INSERT INTO tenants(slug,name) VALUES ('other','Other') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}
	var failed visitCard
	failed.upcomingFailure(db, id, "test-upcoming", bookingError(BookingTimeout))
	var logged bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1
		AND trace='test-upcoming' AND detail LIKE '%timeout%' AND NOT important)`, id).Scan(&logged); err != nil || !logged || !failed.UpcomingFailed {
		t.Fatal("missing tenant-scoped appointment error", err)
	}
	// The authenticated root has no selected dialog, even when the inbox is populated.
	for _, org := range []int64{id, other} {
		for _, role := range []string{"admin", "operator"} {
			page := httptest.NewRecorder()
			showDialogs(db, credentialStore{})(page, httptest.NewRequest("GET", "/", nil), tenant{ID: org}, account{Role: role})
			html := page.Body.String()
			if page.Code != http.StatusOK || !strings.Contains(html, "Выберите чат") ||
				strings.Contains(html, "chat-example") || strings.Contains(html, "alice") != (org == id) {
				t.Fatalf("unexpected inbox for %s, status %d", role, page.Code)
			}
		}
	}
	if _, err := db.Exec("UPDATE dialog_profiles SET phone='79000000000' WHERE tenant_id=$1", id); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"ALICE", "Да", "8 (900) 000-00-00"} {
		rows, _, _, _, err := searchDialogs(ctx, db, id, key, 0, dialogPageSize, query)
		if err != nil || len(rows) != 1 || !rows[0].Mode.Hints() {
			t.Fatalf("search %s: %v", query, err)
		}
		rows, _, _, _, err = searchDialogs(ctx, db, other, key, 0, dialogPageSize, query)
		if err != nil || len(rows) != 0 {
			t.Fatal("tenant isolation", err)
		}
	}
	testSavedChatNames(t, db, id, other, key)
	post := func(org int64, global bool, role, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/dialogs/umnico/12/34/mode", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Pattern = "POST /settings/dialog-mode"
		if !global {
			r.Pattern = "POST /dialogs/{provider}/{account}/{conversation}/mode"
			r.SetPathValue("provider", key.Provider)
			r.SetPathValue("account", key.AccountID)
			r.SetPathValue("conversation", key.ConversationID)
		}
		w := httptest.NewRecorder()
		watchTenant(db, org, w, r, func(out http.ResponseWriter) {
			saveDialogMode(db)(out, r, tenant{ID: org}, account{Role: role})
		})
		if w.Code != want {
			t.Fatalf("mode status %d, want %d", w.Code, want)
		}
	}
	post(other, false, "operator", "mode=manual", 409)
	post(id, true, "operator", "mode=manual", 403)
	post(id, false, "operator", "mode=auto", 400)
	post(id, false, "operator", "mode=hints", 303)
	post(id, true, "admin", "mode=hints", 303)
	post(id, false, "operator", "mode=hints", 409)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/?preview=1", nil)
	r.SetPathValue("provider", key.Provider)
	r.SetPathValue("account", key.AccountID)
	r.SetPathValue("conversation", key.ConversationID)
	showDialogs(db, credentialStore{})(w, r, tenant{ID: id}, account{Role: "admin"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Бот выключен в настройках организации") ||
		strings.Contains(w.Body.String(), "data-command") || strings.Contains(w.Body.String(), "bot-example") {
		t.Fatal("global switch failed")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_alerts WHERE tenant_id=$1", other).Scan(&count); err != nil || count != 1 {
		t.Fatal("error not logged in isolated tenant", err)
	}
	post(id, true, "admin", "mode=hints&enabled=1", 303)
	post(id, false, "operator", "mode=inherit", 303)
	if _, err := db.Exec("UPDATE dialog_profiles SET phone='',umnico_phone='',umnico_customer_id='' WHERE tenant_id=$1", id); err != nil {
		t.Fatal(err)
	}
	testAddChatPhone(t, db, id, other, key)
	testChatQueue(t, db, id, other)
}

func testChatQueue(t *testing.T, db *sql.DB, other, org int64) {
	t.Helper()
	ctx := t.Context()
	key := dialogKey{"umnico", "71", "72"}
	start := time.Now().Add(time.Second)
	add := func(n int, outgoing bool) {
		t.Helper()
		if err := saveIncomingMessage(ctx, db, org, key.Provider, incomingMessage{
			AccountID: key.AccountID, ConversationID: key.ConversationID, ChannelID: "73",
			MessageID: fmt.Sprint(n), SentAt: start.Add(time.Duration(n)*time.Second),
			Text: "question", Outgoing: outgoing,
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(filter string, unread, waiting, size int) int64 {
		t.Helper()
		q := chatQueue{Filter: filter}
		rows, selected, _, more, err := queuedDialogs(ctx, db, org, key, 0, dialogPageSize, "question", &q)
		if err != nil || selected == nil || more || len(rows) != size || q.Total != 1 || q.Unread != unread || q.Waiting != waiting {
			t.Fatalf("queue %+v rows=%d selected=%v error=%v", q, len(rows), selected != nil, err)
		}
		return selected.HeadID
	}
	post := func(tenantID int64, role, action string, id int64, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/dialogs/umnico/71/72/queue", strings.NewReader(fmt.Sprintf("action=%s&message=%d", action, id)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Pattern = "POST /dialogs/{provider}/{account}/{conversation}/queue"
		r.SetPathValue("provider", key.Provider)
		r.SetPathValue("account", key.AccountID)
		r.SetPathValue("conversation", key.ConversationID)
		w := httptest.NewRecorder()
		watchTenant(db, tenantID, w, r, func(out http.ResponseWriter) {
			updateChatQueue(db)(out, r, tenant{ID: tenantID}, account{Role: role})
		})
		if w.Code != status {
			t.Fatalf("queue status %d, want %d", w.Code, status)
		}
	}
	if _,err:=db.Exec("UPDATE tenants SET dialog_hints=false WHERE id=$1",org);err!=nil {t.Fatal(err)}
	add(-3600, false)
	check("waiting", 0, 0, 0)
	add(1, false)
	first := check("unread", 1, 1, 1)
	for _, role := range []string{"admin", "operator"} {
		req := httptest.NewRequest("GET", "/?list&queue=unread", nil)
		w := httptest.NewRecorder()
		showDialogs(db, credentialStore{})(w, req, tenant{ID: org}, account{Role: role})
		html := w.Body.String()
		if w.Code != 200 || !strings.Contains(html, `data-unread="1"`) || !strings.Contains(html, `class="queue-dot"`) ||
			!strings.Contains(html, `/dialogs/umnico/71/72?queue=unread`) || strings.Contains(html, "sandbox-entry") {
			t.Fatalf("shared unread list for %s: %s", role, html)
		}
	}
	post(other, "admin", "resolve", first, 204)
	post(org, "operator", "unknown", first, 400)
	var logged bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1 AND detail LIKE '%Некорректное действие с чатом%' AND NOT important)", org).Scan(&logged); err != nil || !logged {
		t.Fatal("queue error missing from logs", err)
	}
	check("waiting", 1, 1, 1)
	post(org, "operator", "read", first, 204)
	check("unread", 0, 1, 0)
	check("waiting", 0, 1, 1)
	post(org, "admin", "resolve", first, 204)
	add(1, false)
	check("waiting", 0, 0, 0)
	add(3, false)
	add(2, true)
	post(org, "operator", "resolve", first, 204)
	check("waiting", 1, 1, 1)
	add(4, true)
	check("", 0, 0, 1)
	add(5, false)
	check("unread", 1, 1, 1)
	testLiveDrafts(t,db,org,key,add)
	if _, err := db.Exec("DELETE FROM messages WHERE tenant_id=$1", org); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM dialog_profiles WHERE tenant_id=$1", org); err != nil {
		t.Fatal(err)
	}
}

func TestManualChatPhone(t *testing.T) {
	for input, want := range map[string]string{
		"+7 900 000-00-00": "79000000000", "8 (900) 000-00-00": "79000000000", "9000000000": "79000000000",
		"+4915112345678": "4915112345678", "++79000000000": "", "18.12.2026": "", "123": "", "": "",
		"телефон 79000000000": "", "79000000000 79000000001": "",
	} {
		if got := manualChatPhone(input); got != want {
			t.Fatal("manual phone validation mismatch")
		}
	}
}

func testAddChatPhone(t *testing.T, db *sql.DB, tenantID, other int64, key dialogKey) {
	t.Helper()
	ctx := t.Context()
	post := func(id int64, value string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/dialogs/umnico/12/34/phone", strings.NewReader("phone="+value))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetPathValue("provider", key.Provider)
		r.SetPathValue("account", key.AccountID)
		r.SetPathValue("conversation", key.ConversationID)
		w := httptest.NewRecorder()
		watchTenant(db, id, w, r, func(out http.ResponseWriter) {
			addChatPhone(db)(out, r, tenant{ID: id}, account{Login: "test", Role: "operator"})
		})
		if w.Code != want || want == 200 && w.Body.String() != "+79000000000" {
			t.Fatalf("add phone returned %d, want %d", w.Code, want)
		}
	}
	post(tenantID, "12", 400)
	post(other, "89000000000", 409)
	post(tenantID, "89000000000", 200)
	post(tenantID, "79000000000", 200)
	post(tenantID, "79000000001", 409)
	_, active, _, _, err := searchDialogs(ctx, db, tenantID, key, 0, dialogPageSize, "89000000000")
	if err != nil || active == nil || !active.ManualPhone || active.Phone != "+79000000000" {
		t.Fatal("manual phone missing from chat search", err)
	}
	var saved bool
	if err := db.QueryRow("SELECT phone='' AND umnico_phone='' AND manual_phone_by='test' AND manual_phone_at IS NOT NULL FROM dialog_profiles WHERE tenant_id=$1", tenantID).Scan(&saved); err != nil || !saved {
		t.Fatal("manual phone mixed with provider identity", err)
	}
}
