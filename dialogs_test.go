package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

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
					"datetime":"2026-12-07T10:01:02.345Z","sender":{"login":"alice"},"message":{"text":"Hello"}}]}`)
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
