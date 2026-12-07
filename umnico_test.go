package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUmnicoMessaging(t *testing.T) {
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		if got := r.Header.Get("Authorization"); got != "Bearer fixture-token" {
			t.Errorf("unexpected authorization header")
		}
		if r.Method == http.MethodPost {
			var body struct {
				Message          struct{ Text string }
				Source, CustomID string
				UserID           uint64
			}
			err := json.NewDecoder(r.Body).Decode(&body)
			if err != nil || body.Message.Text != "Hello" || body.Source != "255" ||
				body.UserID != 15 || body.CustomID != "message-7" {
				t.Errorf("unexpected request body: %+v (%v)", body, err)
			}
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer server.Close()

	var provider messaging = umnicoMessaging{client: server.Client(), baseURL: server.URL + "/v1.3", token: "fixture-token"}
	ctx := context.Background()
	if err := provider.checkConnection(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.sendText(ctx, textMessage{
		ConversationID: "90", ChannelID: "255", SenderID: "15", ClientMessageID: "message-7", Text: "Hello",
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GET /v1.3/integrations", "POST /v1.3/messaging/90/send"} {
		select {
		case got := <-requests:
			if got != want {
				t.Errorf("request = %q, want %q", got, want)
			}
		default:
			t.Fatalf("missing request %q", want)
		}
	}
}

func TestUmnicoDoesNotIncludeErrorBodyOrRetrySend(t *testing.T) {
	requests := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests <- struct{}{}
		http.Error(w, "provider response with sensitive content", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	provider := umnicoMessaging{client: server.Client(), baseURL: server.URL, token: "fixture-token"}
	ctx := context.Background()
	err := provider.sendText(ctx, textMessage{ConversationID: "90", ChannelID: "255", SenderID: "15", Text: "Hello"})
	if err == nil || !strings.Contains(err.Error(), "503") || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := provider.sendText(ctx, textMessage{ConversationID: "../90", ChannelID: "255", SenderID: "15", Text: "Hello"}); err == nil {
		t.Fatal("invalid lead ID accepted")
	}
	if len(requests) != 1 {
		t.Fatalf("expected one request, got %d", len(requests))
	}
}
