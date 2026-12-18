package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type incomingMessage struct {
	AccountID, ConversationID, ChannelID string
	MessageID, WebhookID                 string
	Sender, Text                         string
	HasAttachments, Outgoing             bool
	Files                                []chatFile
	SentAt                               time.Time
}

type incomingDecoder func(io.Reader) (incomingMessage, bool, error)

func webhookToken(key []byte, tenantID int64, provider, accountID string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%d/%s/%s", tenantID, provider, accountID)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func incomingWebhook(db *sql.DB, domain string, key []byte, decoders map[string]incomingDecoder) http.HandlerFunc {
	return withTenant(db, domain, func(w http.ResponseWriter, r *http.Request, current tenant) {
		provider := r.PathValue("provider")
		decode, exists := decoders[provider]
		secret := r.PathValue("secret")
		if !exists || len(secret) != 43 {
			http.NotFound(w, r)
			return
		}

		var accountID string
		err := db.QueryRowContext(r.Context(),
			"SELECT account_id FROM messaging_webhooks WHERE tenant_id = $1 AND provider = $2",
			current.ID, provider).Scan(&accountID)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			panelError(w, "webhook unavailable", http.StatusServiceUnavailable, err)
			return
		}
		if !hmac.Equal([]byte(secret), []byte(webhookToken(key, current.ID, provider, accountID))) {
			http.NotFound(w, r)
			return
		}

		event, incoming, err := decode(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			var shape *json.UnmarshalTypeError
			if errors.As(err, &shape) {
				log.Printf("Umnico webhook rejected: invalid JSON type in field %q (expected %s)", shape.Field, shape.Type)
			} else {
				log.Printf("Umnico webhook rejected: payload validation failed (%T)", err)
			}
			panelError(w, "invalid webhook payload", http.StatusBadRequest, err)
			return
		}
		if !incoming {
			w.WriteHeader(http.StatusOK)
			return
		}
		if accountID != event.AccountID {
			panelError(w, "invalid webhook account", http.StatusForbidden)
			return
		}
		if err := saveIncomingMessage(r.Context(), db, current.ID, provider, event); err != nil {
			panelError(w, "webhook unavailable", http.StatusServiceUnavailable, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func saveIncomingMessage(ctx context.Context, db *sql.DB, tenantID int64, provider string, event incomingMessage) error {
	when := event.SentAt
	if when.IsZero() {
		when = time.Now()
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize ID allocation and commit within a dialog so polling can advance by ID.
	lockKey := fmt.Sprintf("%d/%s/%s/%s", tenantID, provider, event.AccountID, event.ConversationID)
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lockKey); err != nil {
		return err
	}
	var insertedID int64
	err = tx.QueryRowContext(ctx, `
		WITH inserted AS (
		INSERT INTO messages (
			tenant_id, provider, account_id, conversation_id, channel_id, message_id,
			webhook_id, sender, body, has_attachments, sent_at, outgoing, files
		) SELECT $1, $2, $3, $4, $5, NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10, $11, $12, $13
		WHERE NOT EXISTS (
			SELECT 1 FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
			AND webhook_id IS NULL AND message_id=$6 AND body=$9 AND has_attachments=$10 AND sent_at=$11 AND outgoing=$12
		)
		ON CONFLICT DO NOTHING
		RETURNING tenant_id, provider, account_id, conversation_id, id
		), profile AS (
			INSERT INTO dialog_profiles (tenant_id, provider, account_id, conversation_id)
			SELECT tenant_id, provider, account_id, conversation_id FROM inserted
			ON CONFLICT DO NOTHING
		)
		-- History sync can win the race with a live event. Reuse that exact
		-- message without advancing a pending timer on repeated delivery.
		SELECT coalesce((SELECT id FROM inserted),(SELECT id FROM messages
			WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
			AND webhook_id IS NULL AND message_id=$6 AND body=$9 AND has_attachments=$10 AND sent_at=$11 AND outgoing=$12
			ORDER BY id DESC LIMIT 1),0)
	`, tenantID, provider, event.AccountID, event.ConversationID, event.ChannelID, event.MessageID,
		event.WebhookID, strings.ReplaceAll(event.Sender, "\x00", ""), strings.ReplaceAll(event.Text, "\x00", ""),
		event.HasAttachments, when, event.Outgoing, event.Files).Scan(&insertedID)
	if err == nil && insertedID != 0 {
		err = scheduleIncomingDraft(ctx, tx, tenantID, dialogKey{provider,event.AccountID,event.ConversationID}, insertedID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

type umnicoPayload struct {
	Incoming *bool

	ID       json.RawMessage `json:"messageId"`
	SA       json.RawMessage `json:"sa"`
	DateTime json.RawMessage `json:"datetime"`
	Source   struct {
		ID json.RawMessage `json:"id"`
	} `json:"source"`
	Sender struct {
		Login string `json:"login"`
	} `json:"sender"`
	Message struct {
		Text        string            `json:"text"`
		Attachments []json.RawMessage `json:"attachments"`
	} `json:"message"`
}

func decodeUmnicoIncoming(body io.Reader) (incomingMessage, bool, error) {
	var event struct {
		Type      string        `json:"type"`
		AccountID json.Number   `json:"accountId"`
		LeadID    json.Number   `json:"leadId"`
		WebhookID string        `json:"webhookId"`
		Message   umnicoPayload `json:"message"`
	}
	dec := json.NewDecoder(body)
	var payload json.RawMessage
	if err := dec.Decode(&payload); err != nil {
		return incomingMessage{}, false, err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return incomingMessage{}, false, errors.New("expected a single webhook event")
	}
	var header struct{ Type string }
	if err := json.Unmarshal(payload, &header); err != nil || header.Type == "" {
		return incomingMessage{}, false, errors.New("missing webhook event type")
	}
	if header.Type != "message.incoming" && header.Type != "message.outgoing" {
		return incomingMessage{}, false, nil
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return incomingMessage{}, false, err
	}

	accountID, accountErr := event.AccountID.Int64()
	leadID, leadErr := event.LeadID.Int64()
	id := umnicoID(event.Message.ID)
	if accountErr != nil || leadErr != nil || accountID <= 0 || leadID <= 0 ||
		(id == "" && event.WebhookID == "") || len(event.WebhookID) > 160 || strings.ContainsRune(event.WebhookID, 0) {
		log.Printf("Umnico identifiers: account=%t lead=%t message_id=%t webhook_id=%t",
			accountErr == nil && accountID > 0, leadErr == nil && leadID > 0, id != "", event.WebhookID != "")
		return incomingMessage{}, false, errors.New("missing or invalid Umnico identifiers")
	}
	channelID := event.Message.channelID()
	msg := incomingMessage{
		AccountID: fmt.Sprint(accountID), ConversationID: fmt.Sprint(leadID), ChannelID: channelID,
		MessageID: id, WebhookID: event.WebhookID, Sender: event.Message.Sender.Login,
		Files: chatFiles(event.Message.Message.Attachments),
		Text: event.Message.Message.Text, HasAttachments: len(event.Message.Message.Attachments) > 0,
	}
	msg.Outgoing = header.Type == "message.outgoing"
	msg.SentAt = umnicoMessageTime(event.Message.DateTime)
	return msg, true, nil
}

func (m umnicoPayload) channelID() string {
	channelID := umnicoID(m.Source.ID)
	if channelID == "" {
		channelID = umnicoID(m.SA)
		var integration struct{ ID json.RawMessage }
		if channelID == "" && json.Unmarshal(m.SA, &integration) == nil {
			channelID = umnicoID(integration.ID)
		}
	}
	return channelID
}
func umnicoID(raw json.RawMessage) string {
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		var number json.Number
		if err := json.Unmarshal(raw, &number); err != nil {
			return ""
		}
		id = number.String()
	}
	if len(id) > 256 || strings.ContainsRune(id, 0) {
		return ""
	}
	return id
}

func umnicoMessageTime(raw json.RawMessage) time.Time {
	value := umnicoID(raw)
	if timestamp, err := strconv.ParseInt(value, 10, 64); err == nil {
		switch {
		case timestamp >= 1_000_000_000_000 && timestamp < 100_000_000_000_000:
			return time.UnixMilli(timestamp)
		case timestamp >= 1_000_000_000 && timestamp < 100_000_000_000:
			return time.Unix(timestamp, 0)
		}
	}
	when, _ := time.Parse(time.RFC3339Nano, value)
	return when
}
