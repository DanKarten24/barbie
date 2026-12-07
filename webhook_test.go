package main

import (
	"strings"
	"testing"
	"time"
)

func TestDecodeUmnicoIncoming(t *testing.T) {
	payload := `{
	  "type":"message.incoming","accountId":12,"leadId":34,"webhookId":"delivery-1",
	  "message":{
	    "messageId":"m-7","sa":{"id":9},"datetime":1760000000000,
	    "sender":{"login":"alice"},"message":{"text":"Hello","attachments":[{"type":"photo"}]}
	  }
	}`
	message, incoming, err := decodeUmnicoIncoming(strings.NewReader(payload))
	if err != nil || !incoming {
		t.Fatalf("incoming=%v, error=%v", incoming, err)
	}
	if message.AccountID != "12" || message.ConversationID != "34" || message.ChannelID != "9" ||
		message.MessageID != "m-7" || message.WebhookID != "delivery-1" ||
		message.Sender != "alice" || message.Text != "Hello" || !message.HasAttachments ||
		!message.SentAt.Equal(time.UnixMilli(1760000000000)) {
		t.Fatalf("unexpected message: %+v", message)
	}
}

func TestDecodeUmnicoSkipsOtherEventsAndRejectsMissingIDs(t *testing.T) {
	for _, payload := range []string{
		`{"type":"message.delivered"}`, `{"type":"lead.changed","message":42}`,
	} {
		if _, incoming, err := decodeUmnicoIncoming(strings.NewReader(payload)); err != nil || incoming {
			t.Fatalf("incoming=%v, error=%v", incoming, err)
		}
	}
	for _, payload := range []string{
		`{}`, `{"type":"message.incoming","accountId":12,"leadId":34}`, `{"type":"message.incoming"} {}`,
	} {
		if _, _, err := decodeUmnicoIncoming(strings.NewReader(payload)); err == nil {
			t.Fatalf("accepted malformed event: %s", payload)
		}
	}
}

func TestDecodeUmnicoIncomingWithStringDate(t *testing.T) {
	for _, timestamp := range []string{`"2026-12-04T14:48:38.000Z"`, `"1796395718000"`, `1796395718`} {
		payload := `{"type":"message.incoming","accountId":12,"leadId":34,
			"message":{"messageId":"m-7","datetime":` + timestamp + `,"message":{"text":"Hello"}}}`
		message, incoming, err := decodeUmnicoIncoming(strings.NewReader(payload))
		expected := time.Date(2026, 12, 4, 14, 48, 38, 0, time.UTC)
		if err != nil || !incoming || !message.SentAt.Equal(expected) {
			t.Fatalf("timestamp %s: received %v, incoming=%v, error=%v", timestamp, message.SentAt, incoming, err)
		}
	}
}

func TestOperatorReply(t *testing.T) {
	msg, ok, err := decodeUmnicoIncoming(strings.NewReader(`{"type":"message.outgoing","accountId":12,"leadId":34,"message":{"messageId":"7","message":{"text":"Ответ"}}}`))
	if err != nil || !ok || !msg.Outgoing || msg.Text != "Ответ" {
		t.Fatalf("reply: %+v, %v", msg, err)
	}
}
