package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
)

func registerUmnicoWebhook(ctx context.Context, db *sql.DB, slug, domain string) error {
	if !validDomain(domain) || domain == "localhost" {
		return errors.New("a public BASE_DOMAIN is required")
	}
	var current tenant
	err := db.QueryRowContext(ctx, `
		SELECT t.id, t.slug FROM tenants t JOIN messaging_connections m ON m.tenant_id = t.id
		WHERE t.slug = $1 AND m.provider = 'umnico'
	`, slug).Scan(&current.ID, &current.Slug)
	if err != nil {
		return fmt.Errorf("resolve Umnico connection: %w", err)
	}
	credentials, err := openCredentialStore(db, credentialKeyPath)
	if err != nil {
		return err
	}
	token, err := credentials.load(ctx, current.ID, umnicoToken)
	if err != nil {
		return fmt.Errorf("load Umnico token: %w", err)
	}
	api := umnicoMessaging{client: providerHTTPClient(), baseURL: umnicoBaseURL, token: token}
	var identity struct {
		Account struct{ ID int64 }
	}
	if err := api.requestWithResponse(ctx, http.MethodGet, "/account/me", nil, &identity); err != nil {
		return fmt.Errorf("get Umnico account: %w", err)
	}
	if identity.Account.ID <= 0 {
		return errors.New("Umnico did not return an account ID")
	}
	accountID := strconv.FormatInt(identity.Account.ID, 10)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO messaging_webhooks (tenant_id, provider, account_id) VALUES ($1, 'umnico', $2)
		ON CONFLICT (tenant_id, provider) DO NOTHING
	`, current.ID, accountID); err != nil {
		return fmt.Errorf("associate the Umnico account: %w", err)
	}
	var linkedID string
	if err := db.QueryRowContext(ctx,
		"SELECT account_id FROM messaging_webhooks WHERE tenant_id = $1 AND provider = 'umnico'",
		current.ID).Scan(&linkedID); err != nil {
		return err
	}
	if linkedID != accountID {
		return errors.New("a different Umnico account is already linked to this organization")
	}

	endpoint := "https://" + current.Slug + "." + domain + "/webhooks/umnico/" +
		webhookToken(credentials.webhookKey, current.ID, "umnico", accountID)
	var hooks []struct {
		URL    string
		Status int
	}
	if err := api.requestWithResponse(ctx, http.MethodGet, "/webhooks", nil, &hooks); err != nil {
		return fmt.Errorf("read registered Umnico webhooks: %w", err)
	}
	for _, hook := range hooks {
		if hook.URL == endpoint {
			if hook.Status == 1 {
				return nil
			}
			return errors.New("the Barbie webhook already exists in Umnico but is disabled")
		}
	}
	body, err := json.Marshal(map[string]string{"url": endpoint, "name": "Barbie incoming messages"})
	if err != nil {
		return err
	}
	return api.request(ctx, http.MethodPost, "/webhooks", body)
}
