package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func provisionAccount(ctx context.Context, db *sql.DB, args []string) error {
	if len(args) != 4 {
		return errors.New("usage: barbie account TENANT TENANT_NAME LOGIN admin|operator (password on stdin)")
	}
	slug, name, login, role := args[0], strings.TrimSpace(args[1]), strings.ToLower(strings.TrimSpace(args[2])), args[3]
	if !dnsLabel.MatchString(slug) || name == "" || login == "" || len(login) > 254 || (role != "admin" && role != "operator") {
		return errors.New("invalid tenant, login or role")
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 75))
	if err != nil {
		return err
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if len(password) < 12 || len(password) > 72 {
		return errors.New("password must be between 12 and 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err != nil {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tenants (slug, name) VALUES ($1, $2) ON CONFLICT (slug) DO NOTHING
	`, slug, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (email, display_name, password_hash) VALUES ($1, $1, $2)
		ON CONFLICT (email) DO UPDATE SET password_hash = EXCLUDED.password_hash WHERE users.password_hash IS NULL
	`, login, string(hash)); err != nil {
		return err
	}
	var existingHash string
	if err := tx.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE email = $1", login).Scan(&existingHash); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(existingHash), []byte(password)) != nil {
		return errors.New("login exists with a different password")
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO memberships (tenant_id, user_id, role)
		SELECT t.id, u.id, $3 FROM tenants t CROSS JOIN users u WHERE t.slug = $1 AND u.email = $2
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET role = EXCLUDED.role
	`, slug, login, role); err != nil {
		return err
	}
	return tx.Commit()
}
