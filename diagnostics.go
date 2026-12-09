package main

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"strings"
)

type diagnosticsContextKey struct{}

func diagnosticsEnabled(ctx context.Context, db *sql.DB) bool {
	var enabled bool
	if err := db.QueryRowContext(ctx, `SELECT detailed FROM diagnostics_config WHERE id=true`).Scan(&enabled); err == nil {
		return enabled
	} else if err != sql.ErrNoRows {
		recordAlert(db, 0, "Диагностика", "Не удалось прочитать режим диагностики")
	}
	return os.Getenv("DETAILED_DIAGNOSTICS") == "1"
}

func canManageDiagnostics(user account) bool {
	login := strings.TrimSpace(os.Getenv("SYSTEM_ADMIN_LOGIN"))
	return user.Role == "admin" && login != "" && strings.EqualFold(login, user.Login)
}

func showDiagnostics(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		if !canManageDiagnostics(user) {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 1024)
			if err := r.ParseForm(); err != nil {
				panelError(w, "Некорректная форма", http.StatusBadRequest)
				return
			}
			value := r.PostForm.Get("detailed")
			if value != "1" && value != "0" {
				panelError(w, "Выберите режим диагностики", http.StatusBadRequest)
				return
			}
			_, err := db.ExecContext(ctx, `
				WITH changed AS (
					INSERT INTO diagnostics_config(id,detailed) VALUES (true,$1)
					ON CONFLICT (id) DO UPDATE SET detailed=EXCLUDED.detailed
					WHERE diagnostics_config.detailed IS DISTINCT FROM EXCLUDED.detailed
					RETURNING detailed
				)
				INSERT INTO diagnostics_changes(tenant_id,login,detailed)
				SELECT $2,$3,detailed FROM changed
			`, value == "1", current.ID, user.Login)
			if err != nil {
				panelError(w, "Настройка диагностики недоступна", http.StatusServiceUnavailable)
				return
			}
			http.Redirect(w, r, "/diagnostics", http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		renderChecked(w, "diagnostics.html", diagnosticsEnabled(ctx, db))
	}
}
