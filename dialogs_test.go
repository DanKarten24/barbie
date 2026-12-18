package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type fileRoundTrip func(*http.Request) (*http.Response, error)

func (f fileRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatFiles(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"type":"photo","url":"https://i.oneme.ru/image?secret=private"}`),
		json.RawMessage(`{"type":"doc","media":{"name":"Счёт.pdf","url":"https://umnico.com/document"}}`),
		json.RawMessage(`{"type":"link","url":"https://umnico.com/site"}`),
		json.RawMessage(`{"type":"photo","url":"https://umnico.com.evil.example/a"}`),
		json.RawMessage(`{"type":"photo","url":"https://127.0.0.1/file"}`),
	}
	files := chatFiles(raw)
	if len(files) != 2 || !files[0].Photo || files[1].Name != "Счёт.pdf" || files[1].Photo {
		t.Fatal("incorrect attachment list")
	}
	block, _ := aes.NewCipher(make([]byte, 32))
	key, _ := cipher.NewGCMWithRandomNonce(block)
	store := credentialStore{key: key}
	dialog := dialogKey{"umnico","12","34"}
	rows := []dialogMessage{{files: files}}
	linkChatFiles(rows, store, 1, dialog)
	encoded, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "umnico.com") {
		t.Fatal("raw storage link exposed")
	}
	ticket := rows[0].Files[0].Ticket
	if g, ok := openChatFile(store, 1, dialog, ticket); !ok || g.URL != files[0].URL {
		t.Fatal("valid photo unavailable")
	}
	if _, ok := openChatFile(store, 2, dialog, ticket); ok {
		t.Fatal("cross tenant")
	}
	original := chatFileClient
	defer func() { chatFileClient = original }()
	chatFileClient = &http.Client{Transport: fileRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("sent credentials to storage")
		}
		return &http.Response{StatusCode:200, ContentLength:-1, Body:io.NopCloser(strings.NewReader("\xff\xd8\xffimage"))}, nil
	})}
	for _, tc := range []struct{ query, disposition, mime string }{
		{"", "inline", "image/jpeg"}, {"&download=1", "attachment", "application/octet-stream"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/?file="+ticket+tc.query, nil)
		r.Header.Set("Cookie", "session=test")
		serveChatFile(w, r, nil, store, 1, dialog)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), tc.disposition) || w.Header().Get("Content-Type") != tc.mime || w.Body.String() != "\xff\xd8\xffimage" {
			t.Fatal("wrong file response", w.Code)
		}
	}
	dialog.ConversationID = "35"
	if _, ok := openChatFile(store, 1, dialog, ticket); ok {
		t.Fatal("cross chat")
	}
}

func TestChatListTime(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 15, 0, 0, time.FixedZone("UTC+3", 3*3600))
	for _, tc := range []struct {
		age         time.Duration
		label, hint string
	}{
		{time.Minute, "00:14", "01.01.2027 00:14"},
		{16 * time.Minute, "Вчера", "31.12.2026 23:59"},
		{25 * time.Hour, "30.12 · 23:15", "30.12.2026 23:15"},
	} {
		label, hint := chatListTime(now.Add(-tc.age).UTC(), now)
		if label != tc.label || hint != tc.hint {
			t.Fatalf("got %q / %q", label, hint)
		}
	}
}

func TestUmnicoHistoryRequests(t *testing.T) {
	var requests []string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		requests = append(requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		switch r.URL.Path {
		case "/account/me":
			fmt.Fprint(w, `{"account":{"id":12}}`)
		case "/messaging/34/sources":
			fmt.Fprint(w, `[{"realId":9}]`)
		case "/messaging/34/history/9":
			if string(body) == "{}" {
				fmt.Fprint(w, `{"cursor":50,"messages":[{"messageId":"m-7","incoming":true,"sa":9,
					"datetime":"2026-12-07T10:01:02.345Z","sender":{"login":"alice"},"message":{"text":"Hello","attachments":[{"type":"photo","url":"https://umnico.com/media?secret=test"}]}}]}`)
			} else {
				fmt.Fprint(w, `{"cursor":0,"messages":[]}`)
			}
		default:
			t.Errorf("unexpected Umnico route: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer stub.Close()

	req, err := withRequestZones(httptest.NewRequest("GET", "/", nil), "Asia/Tomsk", "Europe/Moscow")
	if err != nil { t.Fatal(err) }
	ctx := req.Context()
	api := umnicoMessaging{client: stub.Client(), baseURL: stub.URL, token: "test"}
	dialog := dialogKey{"umnico", "12", "34"}
	key := []byte("signing key")
	discovery, err := api.readHistory(ctx, key, 1, dialog, "", "")
	if err != nil || len(discovery.Sources) != 1 {
		t.Fatalf("sources: %+v, %v", discovery, err)
	}
	source := discovery.Sources[0]
	if _, err := api.readHistory(ctx, key, 2, dialog, source, ""); err == nil {
		t.Fatal("accepted source issued for another tenant")
	}
	first, err := api.readHistory(ctx, key, 1, dialog, source, "")
	if err != nil || first.Next != "50" || len(first.Messages) != 1 {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	message := first.Messages[0]
	if len(message.files) != 1 || !message.files[0].Photo {
		t.Fatal("missing history photo")
	}
	if message.Sender != "alice" || message.Outgoing || message.Channel != "9" ||
		message.Timestamp != "2026-12-07T10:01:02.345Z" || message.Time != "13:01" || !strings.Contains(message.TimeHint, "17:01:02") {
		t.Fatalf("message: %+v", message)
	}
	last, err := api.readHistory(ctx, key, 1, dialog, source, first.Next)
	if err != nil || last.Next != "" {
		t.Fatalf("last page: %+v, %v", last, err)
	}
	want := []string{"GET /account/me", "GET /messaging/34/sources", "POST /messaging/34/history/9 {}", `POST /messaging/34/history/9 {"cursor":50}`}
	if !slices.Equal(requests, want) {
		t.Fatalf("requests = %q, want %q", requests, want)
	}
}

func TestLabelDialogSendersUsesStudioForReplies(t *testing.T) {
	messages := []dialogMessage{
		{Sender: "akosterev"},
		{Sender: "akosterev", Outgoing: true},
		{Outgoing: true},
	}
	labelDialogSenders(messages, "Barbie Studio")
	if messages[0].Sender != "akosterev" || messages[1].Sender != "Barbie Studio" || messages[2].Sender != "Barbie Studio" {
		t.Fatalf("unexpected sender labels: %+v", messages)
	}
}
