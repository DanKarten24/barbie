package main

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
	if w.Code != 204 {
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
