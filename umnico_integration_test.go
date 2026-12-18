package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestHistorySourceProofScope(t *testing.T) {
	key := []byte("test signing key")
	dialog := dialogKey{"umnico", "12", "34"}
	proof := historySourceProof(key, 1, dialog, "token", "9")
	for _, other := range []string{
		historySourceProof(key, 2, dialog, "token", "9"),
		historySourceProof(key, 1, dialogKey{"umnico", "13", "34"}, "token", "9"),
		historySourceProof(key, 1, dialogKey{"umnico", "12", "35"}, "token", "9"),
		historySourceProof(key, 1, dialog, "rotated token", "9"),
		historySourceProof(key, 1, dialog, "token", "10"),
	} {
		if proof == other {
			t.Fatal("proof is reusable outside its original scope")
		}
	}
}

func TestUmnicoWebhookAndHistoryPostgres(t *testing.T) {
	dsn := os.Getenv("BARBIE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("BARBIE_TEST_POSTGRES is required for the PostgreSQL integration test")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin := stdlib.OpenDB(*config)
	defer admin.Close()
	schema := pgx.Identifier{fmt.Sprintf("barbie_test_%d", time.Now().UnixNano())}.Sanitize()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var tenantID int64
	if err := db.QueryRowContext(ctx, "INSERT INTO tenants (slug, name) VALUES ('audit', 'Audit') RETURNING id").Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO messaging_webhooks VALUES ($1, 'umnico', '12')", tenantID); err != nil {
		t.Fatal(err)
	}

	key := []byte("audit key")
	newMux := func() *http.ServeMux {
		mux := http.NewServeMux()
		mux.Handle("POST /webhooks/{provider}/{secret}", incomingWebhook(db, "example.test", key,
			map[string]incomingDecoder{"umnico": decodeUmnicoIncoming}))
		return mux
	}
	deliver := func(mux *http.ServeMux, secret, id, deliveryID string, timestamp int64) int {
		body := fmt.Sprintf(`{"type":"message.incoming","accountId":12,"leadId":34,
			"webhookId":%q,"message":{"messageId":%q,"sa":9,"datetime":%d,
			"sender":{"login":"alice"},"message":{"text":"Да"}}}`, deliveryID, id, timestamp)
		req := httptest.NewRequest(http.MethodPost, "https://audit.example.test/webhooks/umnico/"+secret, strings.NewReader(body))
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res.Code
	}
	secret := webhookToken(key, tenantID, "umnico", "12")
	first := newMux()
	const stamp = 1760000000000
	if status := deliver(first, strings.Repeat("x", 43), "initial", "initial-delivery", stamp); status != http.StatusNotFound {
		t.Fatalf("invalid secret returned %d", status)
	}
	if status := deliver(first, secret, "initial", "initial-delivery", stamp); status != http.StatusOK {
		t.Fatalf("initial webhook returned %d", status)
	}
	dialog := dialogKey{"umnico", "12", "34"}
	list, _, _, _, err := loadDialogs(ctx, db, tenantID, dialog, 0, dialogPageSize)
	if err != nil || len(list) != 1 || !list[0].Selected {
		t.Fatalf("new dialog list = %+v, %v", list, err)
	}
	latest, err := loadDialogMessages(ctx, db, tenantID, dialog, 0, 0)
	if err != nil || len(latest) != 1 || latest[0].Sender != "alice" {
		t.Fatalf("initial history = %+v, %v", latest, err)
	}

	testDialogControls(t, db, tenantID, dialog)
	restarted := newMux()
	statuses := make(chan int, 25)
	for i := range 23 {
		go func() {
			statuses <- deliver(restarted, secret, fmt.Sprint(i), fmt.Sprintf("delivery-%d", i), stamp-int64(i+1))
		}()
	}
	go func() { statuses <- deliver(restarted, secret, "initial", "initial-delivery", stamp) }()
	go func() { statuses <- deliver(restarted, secret, "initial", "another-delivery", stamp) }()
	for range 25 {
		if status := <-statuses; status != http.StatusOK {
			t.Fatalf("webhook returned %d", status)
		}
	}
	var after, before int64
	if _, err := fmt.Sscan(latest[0].Local, &after); err != nil {
		t.Fatal(err)
	}
	delta, err := loadDialogMessages(ctx, db, tenantID, dialog, 0, after)
	if err != nil || len(delta) != 20 {
		t.Fatalf("first delta has %d messages, %v", len(delta), err)
	}
	if _, err := fmt.Sscan(delta[19].Local, &after); err != nil {
		t.Fatal(err)
	}
	delta, err = loadDialogMessages(ctx, db, tenantID, dialog, 0, after)
	if err != nil || len(delta) != 3 {
		t.Fatalf("second delta has %d messages, %v", len(delta), err)
	}
	latest, err = loadDialogMessages(ctx, db, tenantID, dialog, 0, 0)
	if err != nil || len(latest) != 20 || latest[19].ID != "initial" {
		t.Fatalf("latest history = %+v, %v", latest, err)
	}
	if _, err := fmt.Sscan(latest[0].Local, &before); err != nil {
		t.Fatal(err)
	}
	older, err := loadDialogMessages(ctx, db, tenantID, dialog, before, 0)
	if err != nil || len(older) != 4 || older[0].ID != "22" {
		t.Fatalf("older page = %+v, %v", older, err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO messages (tenant_id, provider, account_id, conversation_id, channel_id, message_id, sender, body, has_attachments, sent_at)
		SELECT $1, 'umnico', '12', n::text, '9', 'first', 'alice', 'hello', false, now()
		FROM generate_series(100, 213) AS n
	`, tenantID); err != nil {
		t.Fatal(err)
	}

	list, selected, cursor, more, err := loadDialogs(ctx, db, tenantID, dialog, 0, dialogPageSize)
	// A direct link loads through the selected dialog so it can be scrolled into view.
	if err != nil || len(list) != 115 || selected == nil || !selected.Selected || !list[114].Selected || more {
		t.Fatalf("deep link has %d dialogs, more %t, %v", len(list), more, err)
	}
	list, _, cursor, more, err = loadDialogs(ctx, db, tenantID, dialogKey{}, 0, dialogPageSize)
	if err != nil || len(list) != 50 || cursor == 0 || !more {
		t.Fatalf("first page has %d dialogs, cursor %d, more %t, %v", len(list), cursor, more, err)
	}
	firstDialog := list[0].dialogKey
	if err := saveIncomingMessage(ctx, db, tenantID, "umnico", incomingMessage{
		AccountID: "12", ConversationID: "new", ChannelID: "9", MessageID: "1",
		SentAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	list, _, cursor, more, err = loadDialogs(ctx, db, tenantID, dialogKey{}, cursor, 0)
	if err != nil || len(list) != 51 || list[1].dialogKey != firstDialog || !more {
		t.Fatalf("refresh has %d dialogs, more %t, %v", len(list), more, err)
	}
	list, _, cursor, more, err = loadDialogs(ctx, db, tenantID, dialogKey{}, cursor, dialogPageSize)
	if err != nil || len(list) != 101 || !more {
		t.Fatalf("second page has %d dialogs, more %t, %v", len(list), more, err)
	}
	list, _, _, more, err = loadDialogs(ctx, db, tenantID, dialog, cursor, dialogPageSize)
	if err != nil || len(list) != 116 || !list[115].Selected || more {
		t.Fatalf("last page has %d dialogs, more %t, %v", len(list), more, err)
	}

	panel := showDialogs(db, credentialStore{})
	for _, view := range []struct {
		query, contains string
	}{
		{"", "alice"},
		{"?list", ""},
		{"?history=local", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "/dialogs/umnico/12/34"+view.query, nil)
		req.SetPathValue("provider", "umnico")
		req.SetPathValue("account", "12")
		req.SetPathValue("conversation", "34")
		response := httptest.NewRecorder()
		panel(response, req, tenant{ID: tenantID}, account{})
		if response.Code != http.StatusOK {
			t.Fatalf("panel %q returned %d", view.query, response.Code)
		}
		switch view.query {
		case "?history=local":
			var page historyPage
			if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Messages) != 20 || page.Next == "" {
				t.Fatalf("history endpoint: %+v, %v", page, err)
			}
		case "?list":
			if body := response.Body.String(); strings.Count(body, "class=\"dialog-link\"") != 116 || strings.Contains(body, "chat-history") || strings.Contains(body, "Загрузить старее") {
				t.Fatal("dialog list response did not include the selected conversation at the end")
			}
		default:
			if body := response.Body.String(); !strings.Contains(body, "<small>"+view.contains+"</small>") {
				t.Fatal("initial dialog UI is missing the sender")
			}
		}
	}

	var selectedID, replyID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM messages WHERE tenant_id=$1 AND message_id='initial'`, tenantID).Scan(&selectedID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
		INSERT INTO messages (tenant_id, provider, account_id, conversation_id, channel_id, message_id, sender, body, has_attachments, sent_at, outgoing)
		SELECT tenant_id, provider, account_id, conversation_id, channel_id, 'operator-reply', 'operator', 'Ответ оператора', false, sent_at, true
		FROM messages WHERE id=$1 RETURNING id
	`, selectedID).Scan(&replyID); err != nil {
		t.Fatal(err)
	}
	replay, err := queryDialogMessages(ctx, db, tenantID, dialog, 0, 0, selectedID)
	if err != nil || len(replay) != 24 || replay[0].ID != "22" || replay[23].ID != "initial" {
		t.Fatalf("replay must include the complete prefix up to the selected client message: %+v, %v", replay, err)
	}
	for _, test := range []struct {
		tenantID int64
		id       int64
	}{{tenantID + 1, selectedID}, {tenantID, replyID}} {
		rows, err := queryDialogMessages(ctx, db, test.tenantID, dialog, 0, 0, test.id)
		if err != nil || len(rows) != 0 {
			t.Fatalf("invalid replay boundary was accepted: %+v, %v", rows, err)
		}
	}
	testManualOutbox(t, db, tenantID)
	if err := saveIncomingMessage(ctx, db, tenantID, "umnico", incomingMessage{
		AccountID:"12", ConversationID:"801", ChannelID:"9", MessageID:"photo", HasAttachments:true,
		Files: []chatFile{{URL:"https://umnico.com/test", Name:"Фото", Photo:true}},
	}); err != nil {
		t.Fatal(err)
	}
	filesKey := dialogKey{"umnico","12","801"}
	photos, err := loadDialogMessages(ctx, db, tenantID, filesKey, 0, 0)
	if err != nil || len(photos) != 1 || len(photos[0].files) != 1 || !photos[0].files[0].Photo {
		t.Fatal("webhook attachment", err)
	}
	r := httptest.NewRequest("GET", "/?file=!", nil)
	r.Pattern = "GET /dialogs/{provider}/{account}/{conversation}"
	w := httptest.NewRecorder()
	watchTenant(db, tenantID, w, r, func(out http.ResponseWriter) {
		serveChatFile(out, r, db, credentialStore{}, tenantID, filesKey)
	})
	var fileLogged bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1 AND detail LIKE '%Ссылка недоступна%' AND NOT important)", tenantID).Scan(&fileLogged); err != nil || !fileLogged || w.Code != 404 {
		t.Fatal("attachment failure without debug", err)
	}
}
