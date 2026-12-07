package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type textMessage struct {
	ConversationID  string
	ChannelID       string
	SenderID        string
	ClientMessageID string
	Text            string
}

type messaging interface {
	checkConnection(ctx context.Context) error
	sendText(ctx context.Context, message textMessage) error
}

type messagingFactory func(ctx context.Context, tenantID int64) (messaging, error)

type messagingProviders map[string]messagingFactory

func (providers messagingProviders) forTenant(ctx context.Context, db *sql.DB, tenantID int64) (messaging, error) {
	var provider string
	err := db.QueryRowContext(ctx,
		"SELECT provider FROM messaging_connections WHERE tenant_id = $1", tenantID).Scan(&provider)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("messaging is not configured for this organization")
	}
	if err != nil {
		return nil, err
	}
	factory, ok := providers[provider]
	if !ok {
		return nil, fmt.Errorf("unsupported messaging provider %q", provider)
	}
	return factory(ctx, tenantID)
}

func checkTenantMessaging(ctx context.Context, db *sql.DB, slug string) error {
	var tenantID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM tenants WHERE slug = $1", slug).Scan(&tenantID); err != nil {
		return fmt.Errorf("resolve organization: %w", err)
	}
	credentials, err := openCredentialStore(db, credentialKeyPath)
	if err != nil {
		return err
	}
	providers := messagingProviders{"umnico": umnicoFactory(credentials)}
	provider, err := providers.forTenant(ctx, db, tenantID)
	if err != nil {
		return err
	}
	return provider.checkConnection(ctx)
}
