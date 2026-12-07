package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const umnicoBaseURL = "https://api.umnico.com/v1.3"

type umnicoMessaging struct {
	client  *http.Client
	baseURL string
	token   string
}

func umnicoFactory(credentials credentialStore) messagingFactory {
	client := providerHTTPClient()
	return func(ctx context.Context, tenantID int64) (messaging, error) {
		token, err := credentials.load(ctx, tenantID, umnicoToken)
		if err != nil {
			return nil, fmt.Errorf("load Umnico token: %w", err)
		}
		return umnicoMessaging{client: client, baseURL: umnicoBaseURL, token: token}, nil
	}
}

func (u umnicoMessaging) checkConnection(ctx context.Context) error {
	return u.request(ctx, http.MethodGet, "/integrations", nil)
}

func (u umnicoMessaging) sendText(ctx context.Context, message textMessage) error {
	lead, leadErr := strconv.ParseUint(message.ConversationID, 10, 64)
	user, userErr := strconv.ParseUint(message.SenderID, 10, 64)
	if leadErr != nil || userErr != nil || lead == 0 || user == 0 ||
		strings.TrimSpace(message.ChannelID) == "" || strings.TrimSpace(message.Text) == "" {
		return errors.New("Umnico requires a lead ID, source, user ID and nonempty message text")
	}

	body := struct {
		Message struct {
			Text string `json:"text"`
		} `json:"message"`
		Source   string `json:"source"`
		UserID   uint64 `json:"userId"`
		CustomID string `json:"customId,omitempty"`
	}{Source: message.ChannelID, UserID: user, CustomID: message.ClientMessageID}
	body.Message.Text = message.Text

	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return u.request(ctx, http.MethodPost, fmt.Sprintf("/messaging/%d/send", lead), data)
}

func (u umnicoMessaging) request(ctx context.Context, method, path string, body []byte) error {
	return u.requestWithResponse(ctx, method, path, body, nil)
}

func (u umnicoMessaging) requestWithResponse(ctx context.Context, method, path string, body []byte, output any) error {
	req, err := http.NewRequestWithContext(ctx, method, u.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+u.token)
	req.Header.Set("Accept", "application/json")
	if len(body) != 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	response, err := u.client.Do(req)
	if err != nil {
		return fmt.Errorf("Umnico request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return providerStatusError(response.StatusCode)
	}
	if output != nil {
		return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(output)
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10)); err != nil {
		return fmt.Errorf("read Umnico response: %w", err)
	}
	return nil
}
