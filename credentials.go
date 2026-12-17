package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

const credentialKeyPath = "/run/secrets/integration_encryption_key"

type credentialName string

const (
	umnicoToken     credentialName = "umnico_token"
	yclientsPartner credentialName = "yclients_partner_token"
)

type credentialStore struct {
	catalog    *ycCache
	db         *sql.DB
	key        cipher.AEAD
	webhookKey []byte
}

func openCredentialStore(db *sql.DB, path string) (credentialStore, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return credentialStore{}, fmt.Errorf("read integration encryption secret: %w", err)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return credentialStore{}, errors.New("integration encryption secret must be a 32-byte key encoded as 64 hex characters")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return credentialStore{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return credentialStore{}, err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("barbie/inbound-webhooks/v1"))
	return credentialStore{db: db, key: aead, webhookKey: mac.Sum(nil), catalog: &ycCache{}}, nil
}

func credentialContext(tenantID int64, name credentialName) []byte {
	return []byte(fmt.Sprintf("barbie/integrations/v1/%d/%s", tenantID, name))
}

// load returns a decrypted credential for server-side provider clients.
func (s credentialStore) load(ctx context.Context, tenantID int64, name credentialName) (string, error) {
	var encrypted []byte
	err := s.db.QueryRowContext(ctx,
		"SELECT ciphertext FROM integration_credentials WHERE tenant_id = $1 AND name = $2",
		tenantID, name).Scan(&encrypted)
	if err != nil {
		return "", err
	}
	raw, err := s.key.Open(nil, nil, encrypted, credentialContext(tenantID, name))
	return string(raw), err
}

func (s credentialStore) save(ctx context.Context, tenantID int64, updates []credentialUpdate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, update := range updates {
		if err := s.writeCredential(ctx, tx, tenantID, update); err != nil {
			return err
		}
		if update.name == umnicoToken {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO messaging_connections (tenant_id, provider) VALUES ($1, 'umnico')
				ON CONFLICT (tenant_id) DO NOTHING
			`, tenantID); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, update := range updates {
		if update.name == yclientsUser || update.name == yclientsPartner {
			s.catalog.invalidate(tenantID)
			break
		}
	}
	return nil
}

func (s credentialStore) writeCredential(ctx context.Context, tx *sql.Tx, tenantID int64, update credentialUpdate) error {
	encrypted := s.key.Seal(nil, nil, []byte(update.value), credentialContext(tenantID, update.name))
	_, err := tx.ExecContext(ctx, `
		INSERT INTO integration_credentials (tenant_id, name, ciphertext) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id, name) DO UPDATE SET ciphertext = EXCLUDED.ciphertext
	`, tenantID, update.name, encrypted)
	return err
}

type credentialUpdate struct {
	name  credentialName
	value string
}

func (s credentialStore) configured(ctx context.Context, tenantID int64) (map[credentialName]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name FROM integration_credentials WHERE tenant_id = $1", tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[credentialName]bool)
	for rows.Next() {
		var name credentialName
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		result[name] = true
	}
	return result, rows.Err()
}
